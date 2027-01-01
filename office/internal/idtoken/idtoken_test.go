package idtoken

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding.EncodeToString

// issuer is a small OpenID provider with one RSA and one EC key.
type issuer struct {
	*httptest.Server
	rsa  *rsa.PrivateKey
	ec   *ecdsa.PrivateKey
	down bool
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	i := &issuer{}
	var err error
	if i.rsa, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if i.ec, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if i.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": i.URL, "jwks_uri": i.URL + "/keys",
			"authorization_endpoint": i.URL + "/a", "token_endpoint": i.URL + "/t",
			// an issuer that announces everything must not widen what is accepted
			"id_token_signing_alg_values_supported": []string{"RS256", "ES256", "HS256", "RS512", "none"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		if i.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		pub, err := i.ec.PublicKey.ECDH()
		if err != nil {
			panic(err)
		}
		xy := pub.Bytes()[1:]
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{
			map[string]any{"kty": "RSA", "kid": "r", "use": "sig", "n": b64(i.rsa.N.Bytes()), "e": b64(big.NewInt(int64(i.rsa.E)).Bytes())},
			map[string]any{"kty": "EC", "kid": "e", "use": "sig", "crv": "P-256", "x": b64(xy[:32]), "y": b64(xy[32:])},
		}})
	})
	i.Server = httptest.NewServer(mux)
	t.Cleanup(i.Close)
	return i
}

func (i *issuer) sign(t *testing.T, alg string, claims map[string]any) string {
	t.Helper()
	kid := "r"
	if alg == "ES256" {
		kid = "e"
	}
	h, _ := json.Marshal(map[string]any{"alg": alg, "kid": kid, "typ": "JWT"})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(in))
	var sig []byte
	var err error
	switch alg {
	case "RS256":
		sig, err = rsa.SignPKCS1v15(rand.Reader, i.rsa, crypto.SHA256, sum[:])
	case "RS512":
		s := sha512.Sum512([]byte(in))
		sig, err = rsa.SignPKCS1v15(rand.Reader, i.rsa, crypto.SHA512, s[:])
	case "ES256":
		r, s, e := ecdsa.Sign(rand.Reader, i.ec, sum[:])
		if err = e; err == nil {
			sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
		}
	case "HS256": // the public key as the shared secret: the classic confusion
		m := hmac.New(sha256.New, i.rsa.N.Bytes())
		m.Write([]byte(in))
		sig = m.Sum(nil)
	case "none":
	}
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64(sig)
}

func TestVerify(t *testing.T) {
	now := time.Now()
	iss := newIssuer(t)
	other := newIssuer(t)
	claims := func(edit func(map[string]any)) map[string]any {
		c := map[string]any{"iss": iss.URL, "aud": "office", "sub": "s1", "nonce": "n1", "email": "alex@example.com",
			"email_verified": true, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
		if edit != nil {
			edit(c)
		}
		return c
	}
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	del := func(k string) func(map[string]any) { return func(c map[string]any) { delete(c, k) } }
	good := iss.sign(t, "RS256", claims(nil))
	parts := strings.Split(good, ".")
	forged, _ := json.Marshal(claims(set("sub", "s2")))

	for name, c := range map[string]struct {
		token, nonce, reason string
	}{
		"good RS256":                            {good, "n1", ""},
		"good ES256":                            {iss.sign(t, "ES256", claims(nil)), "n1", ""},
		"unverified email passes as unverified": {iss.sign(t, "RS256", claims(set("email_verified", false))), "n1", ""},

		"signed by another key":    {other.sign(t, "RS256", claims(nil)), "n1", "signature"},
		"claims changed":           {parts[0] + "." + b64(forged) + "." + parts[2], "n1", "signature"},
		"signature removed":        {parts[0] + "." + parts[1] + ".", "n1", ""},
		"wrong issuer":             {iss.sign(t, "RS256", claims(set("iss", other.URL))), "n1", "issuer"},
		"wrong audience":           {iss.sign(t, "RS256", claims(set("aud", "wiki"))), "n1", "audience"},
		"two audiences, no azp":    {iss.sign(t, "RS256", claims(set("aud", []string{"office", "wiki"}))), "n1", "another client"},
		"issued to another client": {iss.sign(t, "RS256", claims(set("azp", "wiki"))), "n1", "another client"},
		"expired":                  {iss.sign(t, "RS256", claims(set("exp", now.Add(-time.Second).Unix()))), "n1", "expired"},
		"no expiry":                {iss.sign(t, "RS256", claims(del("exp"))), "n1", "expired"},
		"not valid yet":            {iss.sign(t, "RS256", claims(set("nbf", now.Add(time.Hour).Unix()))), "n1", "not valid yet"},
		"wrong nonce":              {good, "n2", "nonce"},
		"no nonce in the token":    {iss.sign(t, "RS256", claims(del("nonce"))), "n1", "nonce"},
		"no nonce given":           {iss.sign(t, "RS256", claims(set("nonce", ""))), "", "nonce"},
		"no subject":               {iss.sign(t, "RS256", claims(del("sub"))), "n1", "subject"},
		"algorithm none":           {iss.sign(t, "none", claims(nil)), "n1", "alg"},
		"algorithm HS256":          {iss.sign(t, "HS256", claims(nil)), "n1", "alg"},
		"algorithm RS512":          {iss.sign(t, "RS512", claims(nil)), "n1", "alg"},
		"email_verified as text":   {iss.sign(t, "RS256", claims(set("email_verified", "true"))), "n1", "claims"},
		"not a token":              {"hello", "n1", "malformed"},
		"empty":                    {"", "n1", "malformed"},
	} {
		t.Run(name, func(t *testing.T) {
			v := New(iss.URL, "office", filepath.Join(t.TempDir(), "used.json"), func() time.Time { return now })
			got, err := v.Verify(context.Background(), c.token, c.nonce)
			if strings.HasPrefix(name, "good") || strings.HasPrefix(name, "unverified") {
				if err != nil || got.Subject != "s1" || got.Issuer != iss.URL || got.EmailVerified != strings.HasPrefix(name, "good") {
					t.Fatalf("%+v %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) || got != (Claims{}) {
				t.Fatalf("got %+v, %v; want a refusal", got, err)
			}
			if strings.Contains(err.Error(), other.URL) || strings.Contains(err.Error(), "wiki") {
				t.Errorf("the refusal quotes an unverified token: %v", err)
			}
			if !strings.Contains(err.Error(), c.reason) {
				t.Errorf("refused for another reason: %v; want %q", err, c.reason)
			}
		})
	}

	t.Run("a token works once", func(t *testing.T) {
		v := New(iss.URL, "office", filepath.Join(t.TempDir(), "used.json"), func() time.Time { return now })
		if _, err := v.Verify(context.Background(), good, "n1"); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Verify(context.Background(), good, "n1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("used twice: %v", err)
		}
	})
	t.Run("not again after a restart", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "used.json")
		clock := func() time.Time { return now }
		if _, err := New(iss.URL, "office", file, clock).Verify(context.Background(), good, "n1"); err != nil {
			t.Fatal(err)
		}
		if _, err := New(iss.URL, "office", file, clock).Verify(context.Background(), good, "n1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("a token used before the restart was accepted: %v", err)
		}
		if b, _ := os.ReadFile(file); strings.Contains(string(b), "n1") || strings.Contains(string(b), "s1") {
			t.Errorf("the file holds more than hashes: %s", b)
		}
		if err := os.WriteFile(file, []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(iss.URL, "office", file, clock).Verify(context.Background(), good, "n1"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("accepted without the list of used tokens: %v", err)
		}
	})
	t.Run("issuer down", func(t *testing.T) {
		clock := now
		v := New(iss.URL, "office", filepath.Join(t.TempDir(), "used.json"), func() time.Time { return clock })
		iss.down = true
		defer func() { iss.down = false }()
		if _, err := v.Verify(context.Background(), good, "n1"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("configuration unreachable: %v", err)
		}
		iss.down = false
		if _, err := v.Verify(context.Background(), good, "bad"); !errors.Is(err, ErrInvalid) {
			t.Errorf("does not recover: %v", err)
		}
	})
	t.Run("not configured", func(t *testing.T) {
		if _, err := New("", "", filepath.Join(t.TempDir(), "used.json"), time.Now).Verify(context.Background(), good, "n1"); !errors.Is(err, ErrUnavailable) {
			t.Error(err)
		}
	})
}

// signer makes good tokens with a nonce each, for a clock that the test moves.
type signer struct {
	t     *testing.T
	iss   *issuer
	file  string
	clock time.Time
	n     int
}

func newSigner(t *testing.T) *signer {
	return &signer{t: t, iss: newIssuer(t), file: filepath.Join(t.TempDir(), "used.json"), clock: time.Now()}
}

func (s *signer) verifier() *Verifier {
	return New(s.iss.URL, "office", s.file, func() time.Time { return s.clock })
}

func (s *signer) token(sub string) (raw, nonce string) {
	s.n++
	nonce = fmt.Sprint("nonce-", s.n)
	return s.iss.sign(s.t, "ES256", map[string]any{"iss": s.iss.URL, "aud": "office", "sub": sub, "nonce": nonce,
		"exp": s.clock.Add(5 * time.Minute).Unix()}), nonce
}

func (s *signer) signIn(v *Verifier, sub string) error {
	raw, nonce := s.token(sub)
	_, err := v.Verify(context.Background(), raw, nonce)
	return err
}

func (s *signer) size() int {
	b, err := os.ReadFile(s.file)
	if err != nil {
		s.t.Fatal(err)
	}
	return len(b)
}

// One person who signs in again and again cannot fill the router's storage or keep others out.
func TestOnePersonCannotFillTheList(t *testing.T) {
	s := newSigner(t)
	v := s.verifier()
	for i := range 20 {
		if err := s.signIn(v, "busy"); err != nil {
			t.Fatalf("sign-in %d: %v", i+1, err)
		}
	}
	full := s.size()
	for _, v := range []*Verifier{v, s.verifier()} { // also after a restart
		if err := s.signIn(v, "busy"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("sign-in 21: %v", err)
		}
	}
	if s.size() != full {
		t.Error("a refused sign-in was written")
	}
	if err := s.signIn(v, "other"); err != nil {
		t.Errorf("someone else: %v", err)
	}
	s.clock = s.clock.Add(time.Hour + 6*time.Minute)
	if err := s.signIn(v, "busy"); err != nil {
		t.Errorf("an hour later: %v", err)
	}
	for range 2 * 24 { // two days of trying all the time
		for range 21 {
			_ = s.signIn(v, "busy")
		}
		s.clock = s.clock.Add(time.Hour)
	}
	if n := s.size(); n > 4<<10 {
		t.Errorf("the list has grown to %d bytes", n)
	}
}

// Many accounts together cannot fill it either, and nothing still needed makes room.
func TestTheListHasAnEnd(t *testing.T) {
	s := newSigner(t)
	raw, nonce := s.token("first")
	v := s.verifier()
	if _, err := v.Verify(context.Background(), raw, nonce); err != nil {
		t.Fatal(err)
	}
	for i := len(v.used); i < 5120; i++ {
		v.used[fmt.Sprint("filler ", i)] = s.clock.Add(time.Minute)
	}
	if err := s.signIn(v, "one more"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a full list: %v", err)
	}
	if _, err := v.Verify(context.Background(), raw, nonce); !errors.Is(err, ErrInvalid) {
		t.Errorf("used twice: %v", err)
	}
}

// A used token leaves the list some time after it expired. Should the router then start with a
// clock that is far behind, the token looks fresh again, and must still be refused.
func TestUsedTokenStaysUsedWhenTheClockGoesBack(t *testing.T) {
	for _, later := range []time.Duration{2 * time.Hour, 8 * 24 * time.Hour} {
		s := newSigner(t)
		start := s.clock
		raw, nonce := s.token("alex")
		v := s.verifier()
		if _, err := v.Verify(context.Background(), raw, nonce); err != nil {
			t.Fatal(err)
		}
		s.clock = start.Add(later)
		if err := s.signIn(v, "blake"); err != nil {
			t.Fatal(err)
		}
		s.clock = start.Add(time.Second)
		for _, v := range []*Verifier{v, s.verifier()} {
			if _, err := v.Verify(context.Background(), raw, nonce); !errors.Is(err, ErrInvalid) {
				t.Errorf("accepted again after %v: %v", later, err)
			}
		}
		s.clock = start.Add(later + time.Minute)
		if err := s.signIn(s.verifier(), "alex"); err != nil {
			t.Errorf("a new token: %v", err)
		}
	}
}
