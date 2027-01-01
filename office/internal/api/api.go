// Package api serves the two sockets. They share nothing but helpers: the portal's handler
// is a separate table with no route that takes an engineer.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/store"
)

const maxBody = 1 << 20

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

func fail(w http.ResponseWriter, status int, code, message, field string) {
	answer(w, status, map[string]errorBody{"error": {code, message, field}})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		out := json.NewEncoder(w)
		out.SetEscapeHTML(false) // nothing puts this into a page as it is, and people read it on the command line
		_ = out.Encode(v)
	}
}

// route is a handler that returns what to answer. A nil answer is 204.
type route func(r *http.Request) (any, error)

// op is the answer of every long operation.
type op struct {
	Op string `json:"op"`
	ID string `json:"id,omitempty"` // the new engineer
}

func serve(log *slog.Logger, scrub func(string) string, routes map[string]route) http.Handler {
	mux := http.NewServeMux()
	for pattern, h := range routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			v, err := h(r)
			var e *engine.Error
			switch {
			case errors.As(err, &e):
				fail(w, e.Status, e.Code, e.Message, e.Field)
			case err != nil:
				log.Error("request failed", "route", pattern, "error", scrub(err.Error()))
				fail(w, http.StatusInternalServerError, "internal", "internal error; see the system log", "")
			case v == nil:
				answer(w, http.StatusNoContent, nil)
			default:
				status := http.StatusOK
				if _, ok := v.(op); ok {
					status = http.StatusAccepted
				}
				answer(w, status, v)
			}
		})
	}
	mux.HandleFunc("/", notFound)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// the mux would answer an unclean path with a redirect
		if r.Method == http.MethodConnect || r.URL.Path != path.Clean("/"+r.URL.Path) {
			notFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	fail(w, http.StatusNotFound, "not_found", "there is no such address", "")
}

func badRequest(field, message string) error {
	return &engine.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: message, Field: field}
}

// read decodes the body strictly: one JSON value and no field the route does not know. The
// decoder's own error is not passed on, because it can quote the body.
func read(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(v)
	if err == nil {
		if _, err = d.Token(); err == io.EOF {
			return nil
		}
	}
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		return badRequest("", "the request is too large")
	}
	return badRequest("", "the request is not the JSON this address expects")
}

type rulesBody struct {
	Rev   *int         `json:"rev"`
	Rules []rules.Rule `json:"rules"`
}

func (b rulesBody) check() error {
	if b.Rev == nil {
		return badRequest("rev", "rev is missing")
	}
	if b.Rules == nil {
		return badRequest("rules", "rules is missing")
	}
	return nil
}

type opView struct {
	ID       string       `json:"id"`
	Kind     string       `json:"kind"`
	Engineer string       `json:"engineer,omitempty"`
	State    string       `json:"state"`
	Steps    []store.Step `json:"steps"`
	Created  time.Time    `json:"created"`
	Ended    *time.Time   `json:"ended,omitempty"`
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}
