// Package idtoken checks the OpenID Connect ID token of a sign-in. The portal hands it
// over; nothing the portal says about it is believed.
package idtoken

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/txehq/OpenClash/office/internal/store"
)

// algorithms are the only signatures accepted, whatever the issuer announces. Shared-key
// and unsigned tokens can never pass.
var algorithms = []string{oidc.RS256, oidc.ES256}

// Claims is what the daemon uses of a verified token.
type Claims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
}

var (
	// ErrInvalid is a token that must not be accepted.
	ErrInvalid = errors.New("the ID token is not valid")
	// ErrTooMany means that this account has signed in too often within about an hour.
	ErrTooMany = errors.New("too many sign-ins")
	// ErrUnavailable means that nobody can sign in now: the issuer's keys
	// cannot be read, no issuer is set, or there is no room in the list of used tokens.
	ErrUnavailable = errors.New("the sign-in service cannot be reached")
)

// keysFor is how long the issuer's keys are trusted without reading its configuration
// again, so that a key it withdrew stops working.
const keysFor = time.Hour

type Verifier struct {
	issuer, clientID string
	client           *http.Client
	now              func() time.Time
	file             string // used is kept here, so that a restart does not forget it

	mu      sync.Mutex
	keys    oidc.KeySet
	fetched time.Time
	used    map[string]time.Time // person.token, as hashes, of the tokens already exchanged: their expiry
	broken  error                // file could not be read
}

// A used token stays in the list until it has expired, and keepUsed longer so that the list also
// says how often someone signed in of late. The replay protection needs no such margin for a router
// that starts with its clock behind: the list keeps, under forgotten, the latest expiry of all the
// tokens that left it, and no token that expires by then is accepted, whatever the clock says.
// That is the issuer's time, so a wrong clock here cannot move it past the tokens of today.
const (
	keepUsed  = time.Hour
	perPerson = 20       // accepted within keepUsed and a token's life; a real person needs one in 8 hours
	inAll     = 20 * 256 // about 400 KB; no one person and no few can fill it
	forgotten = "forgotten"
)

// New makes a verifier that remembers used tokens in file.
func New(issuer, clientID, file string, now func() time.Time) *Verifier {
	v := &Verifier{issuer: issuer, clientID: clientID, file: file, now: now,
		client: &http.Client{Timeout: 10 * time.Second}, used: map[string]time.Time{}}
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, &v.used)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		v.broken = err
	}
	return v
}

// keySet remembers whether verifying failed because the keys could not be fetched.
type keySet struct {
	oidc.KeySet
	failed *fetchFailure
}

// fetchFailure is set by the HTTP transport of one key set.
type fetchFailure struct {
	mu  sync.Mutex
	err error
}

func (f *fetchFailure) set(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }
func (f *fetchFailure) get() error    { f.mu.Lock(); defer f.mu.Unlock(); return f.err }

type watch struct {
	next   http.RoundTripper
	failed *fetchFailure
}

func (w watch) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := w.next.RoundTrip(r)
	switch {
	case err != nil:
		w.failed.set(err)
	case resp.StatusCode != http.StatusOK:
		w.failed.set(fmt.Errorf("the key address answered %d", resp.StatusCode))
	default:
		w.failed.set(nil)
	}
	return resp, err
}

func (v *Verifier) keySet() (oidc.KeySet, *fetchFailure, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys.(keySet); ok && v.now().Sub(v.fetched) < keysFor {
		return k, k.failed, nil
	}
	failed := &fetchFailure{}
	client := &http.Client{Timeout: v.client.Timeout, Transport: watch{http.DefaultTransport, failed}}
	// the key set keeps this context for later key fetches, so it is not a request's
	ctx := oidc.ClientContext(context.Background(), client)
	p, err := oidc.NewProvider(ctx, v.issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var meta struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := p.Claims(&meta); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	k := keySet{oidc.NewRemoteKeySet(ctx, meta.JWKS), failed}
	v.keys, v.fetched = k, v.now()
	return k, failed, nil
}

// reason says why the library refused a token. Its own text quotes the claims, which at this
// point are whatever a stranger wrote.
func reason(err error) string {
	var expired *oidc.TokenExpiredError
	if errors.As(err, &expired) {
		return "it has expired"
	}
	for _, r := range [][2]string{
		{"different provider", "the issuer is another one"},
		{"expected audience", "the audience is another one"},
		{"nbf", "it is not valid yet"},
		{"verify signature", "the signature is wrong"},
		{"algorithm", "the signing algorithm is not allowed"},
		{"malformed", "it is malformed"},
	} {
		if strings.Contains(err.Error(), r[0]) {
			return r[1]
		}
	}
	return "it could not be checked"
}

// Verify checks signature, algorithm, issuer, audience, expiry and nonce, and that the
// token has not been used before.
func (v *Verifier) Verify(ctx context.Context, raw, nonce string) (Claims, error) {
	invalid := func(format string, a ...any) (Claims, error) {
		return Claims{}, fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
	}
	if v.issuer == "" || v.clientID == "" {
		return Claims{}, fmt.Errorf("%w: issuer and client_id are not set", ErrUnavailable)
	}
	if v.broken != nil { // without the list a used token could pass again
		return Claims{}, fmt.Errorf("%w: the list of used tokens cannot be read: %v", ErrUnavailable, v.broken)
	}
	if nonce == "" {
		return invalid("no nonce was given")
	}
	keys, failed, err := v.keySet()
	if err != nil {
		return Claims{}, err
	}
	verifier := oidc.NewVerifier(v.issuer, keys, &oidc.Config{
		ClientID: v.clientID, SupportedSigningAlgs: algorithms, Now: v.now})
	failed.set(nil) // an earlier failure says nothing about this token
	tok, err := verifier.Verify(ctx, raw)
	if err != nil {
		if f := failed.get(); f != nil {
			return Claims{}, fmt.Errorf("%w: %v", ErrUnavailable, f)
		}
		return invalid("%s", reason(err))
	}
	if subtle.ConstantTimeCompare([]byte(tok.Nonce), []byte(nonce)) != 1 {
		return invalid("the nonce is not the one of this sign-in")
	}
	var c struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Party         string `json:"azp"`
	}
	if err := tok.Claims(&c); err != nil {
		return invalid("the claims cannot be read")
	}
	if tok.Subject == "" {
		return invalid("it has no subject")
	}
	if c.Party != "" && c.Party != v.clientID || c.Party == "" && len(tok.Audience) > 1 {
		return invalid("it was issued to another client")
	}
	// the nonce, not the text of the token: that can be re-encoded without breaking it
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:16])
	}
	person := hash(tok.Issuer+"\x00"+tok.Subject) + "."
	key := person + hash(tok.Issuer+"\x00"+tok.Subject+"\x00"+tok.Nonce)
	v.mu.Lock()
	defer v.mu.Unlock()
	theirs := 0
	for k, exp := range v.used {
		switch {
		case k == forgotten:
		case exp.Add(keepUsed).Before(v.now()):
			delete(v.used, k)
			if exp.After(v.used[forgotten]) {
				v.used[forgotten] = exp
			}
		case strings.HasPrefix(k, person):
			theirs++
		}
	}
	if _, ok := v.used[key]; ok {
		return invalid("it was used before")
	}
	if !tok.Expiry.After(v.used[forgotten]) {
		return invalid("it is older than a used one that is no longer in the list")
	}
	// refused before anything is written
	if theirs >= perPerson {
		return Claims{}, fmt.Errorf("%w: this account has signed in %d times within about an hour", ErrTooMany, theirs)
	}
	if len(v.used) >= inAll {
		return Claims{}, fmt.Errorf("%w: the list of used tokens is full", ErrUnavailable)
	}
	v.used[key] = tok.Expiry
	b, err := json.Marshal(v.used)
	if err == nil {
		err = store.WriteFile(v.file, b, func(string) {})
	}
	if err != nil {
		return Claims{}, fmt.Errorf("%w: the list of used tokens cannot be written: %v", ErrUnavailable, err)
	}
	return Claims{tok.Issuer, tok.Subject, c.Email, c.EmailVerified}, nil
}
