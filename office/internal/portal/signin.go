package portal

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The sign-in is the authorization code flow of OpenID Connect with PKCE, state and nonce, as a
// public client: there is no client secret on the router. The portal asks for an ID token, gives
// it to the daemon, which checks it, and forgets it. Access and refresh tokens are not even read.

const signInFor = 10 * time.Minute // to enter the password

// errRefused is a sign-in the service did not accept; any other error means it did not answer.
var errRefused = errors.New("the sign-in service refused the code")

type provider struct {
	issuer, clientID, redirect string
	client                     *http.Client
}

func newProvider(s Settings) *provider {
	return &provider{issuer: s.Issuer, clientID: s.ClientID, redirect: s.Origin + "/callback",
		client: &http.Client{Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
				TLSHandshakeTimeout: 5 * time.Second, MaxConnsPerHost: 16, IdleConnTimeout: 30 * time.Second}}}
}

type endpoints struct {
	Issuer string `json:"issuer"`
	Auth   string `json:"authorization_endpoint"`
	Token  string `json:"token_endpoint"`
}

func (p *provider) json(req *http.Request, out any) (status int, err error) {
	resp, err := p.client.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) { // its text holds the address, which is long; the reason is enough
			err = u.Err
		}
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("it answered %d", resp.StatusCode)
	}
	if json.Unmarshal(b, out) != nil {
		return resp.StatusCode, errors.New("its answer is not JSON")
	}
	return resp.StatusCode, nil
}

// find asks the issuer for its addresses, each time: that is also how the portal notices that
// the service is down before it sends a browser there.
func (p *provider) find(ctx context.Context) (e endpoints, err error) {
	if p.issuer == "" || p.clientID == "" {
		return e, errors.New("issuer and client_id are not set")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(p.issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return e, err
	}
	if _, err = p.json(req, &e); err != nil {
		return e, err
	}
	if e.Issuer != p.issuer {
		return e, errors.New("it calls itself by another issuer name than the one set here")
	}
	for _, a := range []string{e.Auth, e.Token} {
		u, err := url.Parse(a)
		// plain http only where the issuer itself has it, which is a test on the loopback address
		if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && strings.HasPrefix(p.issuer, "http://")) {
			return e, errors.New("it gives an address that is not https")
		}
	}
	return e, nil
}

// attempt is one sign-in under way. The browser keeps its one random secret in a cookie, and
// state, nonce and verifier are made from it, so the portal stores nothing for strangers.
type attempt string

func newAttempt() attempt {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails
	return attempt(base64.RawURLEncoding.EncodeToString(b))
}

func (a attempt) derive(what string) string {
	h := sha256.Sum256([]byte(what + "\x00" + string(a)))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func (a attempt) state() string    { return a.derive("state") }
func (a attempt) nonce() string    { return a.derive("nonce") }
func (a attempt) verifier() string { return a.derive("verifier") }

func (a attempt) owns(state string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a.state()), []byte(state)) == 1
}

func (p *provider) authURL(e endpoints, a attempt, again bool) string {
	u, _ := url.Parse(e.Auth) // find has parsed it
	q := u.Query()
	sum := sha256.Sum256([]byte(a.verifier()))
	for k, v := range map[string]string{"response_type": "code", "client_id": p.clientID, "redirect_uri": p.redirect,
		"scope": "openid email", "state": a.state(), "nonce": a.nonce(),
		"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256"} {
		q.Set(k, v)
	}
	if again { // ask who it is, even when the browser is signed in there
		q.Set("prompt", "login")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// exchange turns the code into an ID token.
func (p *provider) exchange(ctx context.Context, code string, a attempt) (string, error) {
	e, err := p.find(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {p.redirect},
		"client_id": {p.clientID}, "code_verifier": {a.verifier()}}
	req, err := http.NewRequestWithContext(ctx, "POST", e.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		IDToken string `json:"id_token"`
	}
	if status, err := p.json(req, &out); status >= 400 && status < 500 {
		return "", errRefused
	} else if err != nil {
		return "", err
	}
	if out.IDToken == "" {
		return "", errRefused
	}
	return out.IDToken, nil
}
