package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// Verifier checks an ID token; package idtoken has the real one.
type Verifier interface {
	Verify(ctx context.Context, token, nonce string) (idtoken.Claims, error)
}

// Portal is the handler of portal.sock. The caller is not trusted. No route here takes an
// engineer, a slot or an email: the person comes from a verified ID token at sign-in and
// from the session handle ("Authorization: Bearer <session>") afterwards.
func Portal(e *engine.Engine, v Verifier) http.Handler {
	scrub := func(s string) string { return secret.Scrub(s, e.Store.Get().Secrets()...) }
	// as runs a route for the engineer of the session
	as := func(h func(*http.Request, *store.Engineer) (any, error)) route {
		return func(r *http.Request) (any, error) {
			eng, err := e.FromSession(bearer(r))
			if err != nil {
				return nil, err
			}
			return h(r, eng)
		}
	}
	return serve(e.Logger, scrub, map[string]route{
		"POST /v1/session": func(r *http.Request) (any, error) {
			var in struct {
				Token string `json:"id_token"`
				Nonce string `json:"nonce"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if len(in.Token) > 16<<10 || len(in.Nonce) > 256 {
				return nil, badRequest("", "the sign-in is too large")
			}
			claims, err := v.Verify(r.Context(), in.Token, in.Nonce)
			if err != nil {
				e.Logger.Warn("sign-in refused", "reason", scrub(err.Error())) // idtoken quotes nothing of the token
				if errors.Is(err, idtoken.ErrTooMany) {
					return nil, &engine.Error{Status: http.StatusTooManyRequests, Code: "too_many_sign_ins",
						Message: "this account has signed in too often; try again in an hour"}
				}
				if errors.Is(err, idtoken.ErrUnavailable) {
					return nil, &engine.Error{Status: http.StatusServiceUnavailable, Code: "sign_in_unavailable",
						Message: "the sign-in service cannot be reached; your network keeps working"}
				}
				return nil, &engine.Error{Status: http.StatusUnauthorized, Code: "invalid_token",
					Message: "the sign-in could not be verified"}
			}
			handle, expires, err := e.SignIn(claims)
			if err != nil {
				return nil, err
			}
			return map[string]any{"session": handle, "expires": expires}, nil
		},
		"DELETE /v1/session": func(r *http.Request) (any, error) {
			e.Sessions.End(bearer(r))
			return nil, nil
		},
		"GET /v1/me": as(func(r *http.Request, eng *store.Engineer) (any, error) {
			personal, err := e.Store.LoadRules(eng.ID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"name": eng.Name, "exit_ip": eng.ExitIP, "state": e.Health(r.Context(), eng),
				"rules_rev": personal.Rev}, nil
		}),
		"GET /v1/me/rules": as(func(_ *http.Request, eng *store.Engineer) (any, error) {
			personal, err := e.Store.LoadRules(eng.ID)
			if err != nil {
				return nil, err
			}
			return rulesView(e, personal), nil
		}),
		"PUT /v1/me/rules": as(func(r *http.Request, eng *store.Engineer) (any, error) {
			var in rulesBody
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if err := in.check(); err != nil {
				return nil, err
			}
			personal, err := e.SetPersonal(eng.ID, *in.Rev, in.Rules, false)
			if err != nil {
				return nil, err
			}
			return rulesView(e, personal), nil
		}),
		"POST /v1/me/rules/undo": as(func(r *http.Request, eng *store.Engineer) (any, error) {
			var in struct {
				Rev *int `json:"rev"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if in.Rev == nil {
				return nil, badRequest("rev", "rev is missing")
			}
			personal, err := e.SetPersonal(eng.ID, *in.Rev, nil, true)
			if err != nil {
				return nil, err
			}
			return rulesView(e, personal), nil
		}),
		"GET /v1/me/check": as(func(r *http.Request, eng *store.Engineer) (any, error) {
			target, layer, rule, err := e.CheckHost(r.Context(), eng, r.URL.Query().Get("host"))
			if err != nil {
				return nil, err
			}
			out := map[string]any{"target": target, "layer": layer}
			if rule != nil {
				out["rule"] = rule
			}
			return out, nil
		}),
	})
}

func rulesView(e *engine.Engine, p store.Personal) map[string]any {
	return map[string]any{"company": e.Store.Get().Company.Rules, "personal": p.Rules, "rev": p.Rev, "history": p.History}
}
