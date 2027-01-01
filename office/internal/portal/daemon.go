package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/txehq/OpenClash/office/internal/rules"
)

const (
	readFor  = 40 * time.Second // the daemon gives a look at the router 20 seconds
	applyFor = 3 * time.Minute  // and a change of the rules up to two minutes and some looks
	maxReply = 8 << 20          // 20 versions of 200 rules, and the company's
)

// daemon is portal.sock. It decides everything: whose session this is, what they may see and
// which rules are good. The portal sends it no name, number or address of an engineer.
type daemon struct{ client *http.Client }

func newDaemon(socket string) *daemon {
	return &daemon{&http.Client{Transport: &http.Transport{
		// the daemon takes 64
		MaxConnsPerHost: 48, MaxIdleConnsPerHost: 8, IdleConnTimeout: 20 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
		}}}}
}

// refusal is the daemon's answer when it says no.
type refusal struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field"`
}

func (r *refusal) Error() string { return r.Code + ": " + r.Message }

// code is the daemon's error code, or "" when it gave no answer.
func code(err error) string {
	var r *refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func (d *daemon) call(ctx context.Context, limit time.Duration, method, path, session string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://oc-office"+path, body)
	if err != nil {
		return err
	}
	if session != "" {
		req.Header.Set("Authorization", "Bearer "+session)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error refusal `json:"error"`
		}
		if json.Unmarshal(b, &e) != nil || e.Error.Code == "" {
			return fmt.Errorf("the daemon answered %d", resp.StatusCode)
		}
		e.Error.Status = resp.StatusCode
		return &e.Error
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

type me struct {
	Name   string `json:"name"`
	ExitIP string `json:"exit_ip"`
	State  string `json:"state"`
}

type version struct {
	Time  time.Time    `json:"time"` // when it was replaced
	Rules []rules.Rule `json:"rules"`
}

type ruleBook struct {
	Company  []rules.Rule `json:"company"`
	Personal []rules.Rule `json:"personal"`
	Rev      int          `json:"rev"`
	History  []version    `json:"history"` // oldest first
}

type checked struct {
	Target string      `json:"target"`
	Layer  string      `json:"layer"`
	Rule   *rules.Rule `json:"rule"`
}

func (d *daemon) signIn(ctx context.Context, token, nonce string) (session string, expires time.Time, err error) {
	var out struct {
		Session string    `json:"session"`
		Expires time.Time `json:"expires"`
	}
	err = d.call(ctx, readFor, "POST", "/v1/session", "", map[string]string{"id_token": token, "nonce": nonce}, &out)
	if err == nil && out.Session == "" {
		err = errors.New("the daemon gave no session")
	}
	return out.Session, out.Expires, err
}

func (d *daemon) signOut(ctx context.Context, session string) error {
	return d.call(ctx, readFor, "DELETE", "/v1/session", session, nil, nil)
}

// look reads the person and their rules.
func (d *daemon) look(ctx context.Context, session string) (m me, b ruleBook, err error) {
	if err = d.call(ctx, readFor, "GET", "/v1/me", session, nil, &m); err == nil {
		err = d.call(ctx, readFor, "GET", "/v1/me/rules", session, nil, &b)
	}
	return m, b, err
}

func (d *daemon) apply(ctx context.Context, session string, rev int, list []rules.Rule) (b ruleBook, err error) {
	if list == nil {
		list = []rules.Rule{}
	}
	err = d.call(ctx, applyFor, "PUT", "/v1/me/rules", session, map[string]any{"rev": rev, "rules": list}, &b)
	return b, err
}

func (d *daemon) undo(ctx context.Context, session string, rev int) (b ruleBook, err error) {
	err = d.call(ctx, applyFor, "POST", "/v1/me/rules/undo", session, map[string]int{"rev": rev}, &b)
	return b, err
}

func (d *daemon) check(ctx context.Context, session, host string) (c checked, err error) {
	err = d.call(ctx, readFor, "GET", "/v1/me/check?host="+url.QueryEscape(host), session, nil, &c)
	return c, err
}
