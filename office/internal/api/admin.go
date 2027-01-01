package api

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/engine"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// ActorHeader lets LuCI say which administrator acts, for the 90-day log. The admin socket
// is root's, so the value is believed.
const ActorHeader = "X-Office-Actor"

func actor(r *http.Request) string {
	if a := r.Header.Get(ActorHeader); engine.GoodName(a) {
		return a
	}
	return "root"
}

// engineerView has no field for a secret. The subscription link is never returned, and the Wi-Fi
// password by one route only, once.
type engineerView struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	State         string    `json:"state"`
	Slot          int       `json:"slot"`
	Instance      int       `json:"instance"`
	VLAN          int       `json:"vlan"`
	CIDR          string    `json:"cidr"`
	ExitIP        string    `json:"exit_ip"`
	SameExit      []string  `json:"same_exit"` // who else has this exit address; a warning
	Follow        bool      `json:"follow"`
	FollowMissing []string  `json:"follow_missing"`
	Bound         bool      `json:"bound"` // has signed in to the portal
	Fault         string    `json:"fault,omitempty"`
	Warning       string    `json:"warning,omitempty"`
	WiFiPassword  string    `json:"wifi_password"`     // none, pending, ready to be shown, or shown
	Devices       *int      `json:"devices,omitempty"` // connected now; absent when that is not known
	LastOp        string    `json:"last_op"`
	Created       time.Time `json:"created"`

	WiFiStep     *engine.WiFiStep `json:"wifi_step,omitempty"`      // what a person has to do in the Wi-Fi controller
	MayStillWork *[]string        `json:"may_still_work,omitempty"` // absent when that is not known, or all is meant to work
}

func view(ctx context.Context, e *engine.Engine, eng *store.Engineer) engineerView {
	missing := eng.FollowMissing
	if missing == nil {
		missing = []string{}
	}
	password := "ready"
	if eng.NoWiFi {
		password = "none"
	} else if eng.WiFiPending {
		password = "pending"
	} else if eng.WiFiShown {
		password = "shown"
	}
	var still *[]string
	if list, known := e.MayStillWork(eng); known {
		still = &list
	}
	return engineerView{eng.ID, eng.Name, eng.Email, e.Health(ctx, eng), eng.Alloc.Slot, eng.Alloc.Instance,
		eng.Alloc.VLAN, eng.Alloc.CIDR.String(), eng.ExitIP, e.SameExit(eng), eng.Follow, missing, eng.Subject != "",
		eng.Fault, eng.Warning, password, e.Devices(ctx, eng), eng.LastOp, eng.Created, e.ByHand(eng), still}
}

// Preflight is the answer of the check, which the daemon also prints on its own.
func Preflight(problems []config.Problem) any {
	if problems == nil {
		problems = []config.Problem{}
	}
	return map[string]any{"ok": len(problems) == 0, "problems": problems}
}

func viewOp(o *store.Op) opView {
	v := opView{o.ID, o.Kind, o.Engineer, o.State, o.Steps, o.Created, nil}
	if v.Steps == nil {
		v.Steps = []store.Step{}
	}
	if !o.Ended.IsZero() {
		v.Ended = &o.Ended
	}
	return v
}

func readLink(r *http.Request) (secret.Text, error) {
	var in struct {
		Subscription string `json:"subscription"`
	}
	err := read(r, &in)
	return secret.Text(in.Subscription), err
}

// Admin is the handler of admin.sock.
func Admin(e *engine.Engine) http.Handler {
	find := func(r *http.Request) (*store.Engineer, error) {
		if eng := e.Store.Get().Engineers[r.PathValue("id")]; eng != nil {
			return eng, nil
		}
		return nil, &engine.Error{Status: http.StatusNotFound, Code: "not_found", Message: "there is no such engineer"}
	}
	started := func(id string, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return op{Op: id}, nil
	}
	routes := map[string]route{
		"GET /v1/engineers": func(r *http.Request) (any, error) {
			all := e.Store.Get().Engineers
			list := make([]engineerView, 0, len(all))
			var mu sync.Mutex
			var wg sync.WaitGroup
			for _, eng := range all {
				wg.Add(1)
				go func() {
					defer wg.Done()
					v := view(r.Context(), e, eng)
					mu.Lock()
					list = append(list, v)
					mu.Unlock()
				}()
			}
			wg.Wait()
			sort.Slice(list, func(i, j int) bool { return list[i].Slot < list[j].Slot })
			return map[string]any{"engineers": list}, nil
		},
		"POST /v1/engineers": func(r *http.Request) (any, error) {
			var in struct {
				Name         string `json:"name"`
				Email        string `json:"email"`
				Subscription string `json:"subscription"`
				Follow       bool   `json:"follow"`
				WiFi         *bool  `json:"wifi"` // absent is true
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			id, o, err := e.Create(r.Context(), actor(r), engine.NewEngineer{
				Name: in.Name, Email: in.Email, Link: secret.Text(in.Subscription), Follow: in.Follow, NoWiFi: in.WiFi != nil && !*in.WiFi})
			if err != nil {
				return nil, err
			}
			return op{Op: o, ID: id}, nil
		},
		"GET /v1/engineers/{id}": func(r *http.Request) (any, error) {
			eng, err := find(r)
			if err != nil {
				return nil, err
			}
			return view(r.Context(), e, eng), nil
		},
		"POST /v1/engineers/{id}/retry": func(r *http.Request) (any, error) {
			return started(e.Retry(r.PathValue("id"), actor(r)))
		},
		"PUT /v1/engineers/{id}/follow": func(r *http.Request) (any, error) {
			var in struct {
				Follow *bool `json:"follow"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if in.Follow == nil {
				return nil, badRequest("follow", "follow is missing")
			}
			kind := "follow_off"
			if *in.Follow {
				kind = "follow_on"
			}
			return started(e.Begin(r.PathValue("id"), kind, actor(r), func(eng *store.Engineer) error {
				eng.Follow = *in.Follow
				return nil
			}))
		},
		"PUT /v1/engineers/{id}/subscription": func(r *http.Request) (any, error) {
			link, err := readLink(r)
			if err != nil {
				return nil, err
			}
			return started(e.ChangeSubscription(r.PathValue("id"), actor(r), link))
		},
		"POST /v1/engineers/{id}/wifi-password/show": func(r *http.Request) (any, error) {
			password, step, err := e.ShowWiFiPassword(r.PathValue("id"), actor(r))
			if err != nil {
				return nil, err
			}
			out := map[string]any{"password": password.Reveal()}
			if step != "" {
				out["step"] = step
			}
			return out, nil
		},
		"POST /v1/engineers/{id}/wifi-password/replace": func(r *http.Request) (any, error) {
			return started(e.ReplaceWiFiPassword(r.PathValue("id"), actor(r)))
		},
		"POST /v1/engineers/{id}/wifi-step/confirm": func(r *http.Request) (any, error) {
			var in struct {
				Step string `json:"step"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			id, err := e.ConfirmWiFi(r.PathValue("id"), actor(r), in.Step)
			if err != nil || id != "" {
				return started(id, err)
			}
			return map[string]any{}, nil // no operation waited for it
		},
		"GET /v1/engineers/{id}/delete-preview": func(r *http.Request) (any, error) {
			eng, err := find(r)
			if err != nil {
				return nil, err
			}
			personal, err := e.Store.LoadRules(eng.ID)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"name": eng.Name, "email": eng.Email, "slot": eng.Alloc.Slot, "instance": eng.Alloc.Instance,
				"vlan": eng.Alloc.VLAN, "cidr": eng.Alloc.CIDR.String(),
				"sessions": e.Sessions.Count(eng.ID), "personal_rules": len(personal.Rules),
				"removes": []string{"network", "instance", "profile", "subscription", "wifi_password", "personal_rules", "sessions"},
				"keeps":   []string{"sign_in_account", "company_rules", "office_access", "log_90_days"},
			}, nil
		},
		"DELETE /v1/engineers/{id}": func(r *http.Request) (any, error) {
			var in struct {
				ConfirmName string `json:"confirm_name"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			return started(e.Begin(r.PathValue("id"), "delete", actor(r), func(eng *store.Engineer) error {
				if in.ConfirmName != eng.Name {
					return &engine.Error{Status: http.StatusBadRequest, Code: "confirm_mismatch",
						Message: "the name does not match", Field: "confirm_name"}
				}
				return nil
			}))
		},
		"GET /v1/control": func(r *http.Request) (any, error) {
			state, p := e.ControlState(r.Context())
			return map[string]any{"state": state, "exit_ip": p.ExitIP, "fault": p.Fault}, nil
		},
		"PUT /v1/control/profile": func(r *http.Request) (any, error) {
			link, err := readLink(r)
			if err != nil {
				return nil, err
			}
			return started(e.SetControlProfile(r.Context(), actor(r), link))
		},
		"GET /v1/control/selections": func(r *http.Request) (any, error) {
			groups, err := e.ControlGroups(r.Context())
			return map[string]any{"groups": groups}, err
		},
		"PUT /v1/control/selections": func(r *http.Request) (any, error) {
			var in backend.Selection
			if err := read(r, &in); err != nil {
				return nil, err
			}
			return started(e.SelectControl(r.Context(), actor(r), in))
		},
		"GET /v1/company-rules": func(*http.Request) (any, error) { return e.Store.Get().Company, nil },
		"PUT /v1/company-rules": func(r *http.Request) (any, error) {
			var in rulesBody
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if err := in.check(); err != nil {
				return nil, err
			}
			return started(e.SetCompanyRules(actor(r), *in.Rev, in.Rules))
		},
		"POST /v1/reload-all": func(r *http.Request) (any, error) { return started(e.ReloadAll(actor(r))) },
		"GET /v1/office-access": func(*http.Request) (any, error) {
			return struct {
				store.OfficeAccess
				InForce bool `json:"in_force"`
			}{e.Store.Get().Access, e.AccessInForce()}, nil
		},
		"PUT /v1/office-access": func(r *http.Request) (any, error) {
			var in struct {
				Rev   *int                 `json:"rev"`
				Rules []backend.AccessRule `json:"rules"`
			}
			if err := read(r, &in); err != nil {
				return nil, err
			}
			if in.Rev == nil {
				return nil, badRequest("rev", "rev is missing")
			}
			if in.Rules == nil {
				return nil, badRequest("rules", "rules is missing")
			}
			return started(e.SetOfficeAccess(actor(r), store.OfficeAccess{Rev: *in.Rev, Rules: in.Rules}))
		},
		"GET /v1/preflight": func(r *http.Request) (any, error) {
			return Preflight(e.Preflight(r.Context())), nil
		},
		"GET /v1/ops": func(*http.Request) (any, error) {
			list := []opView{}
			for _, o := range e.Recent() {
				list = append(list, viewOp(o))
			}
			return map[string]any{"ops": list}, nil
		},
		"GET /v1/ops/{id}": func(r *http.Request) (any, error) {
			o := e.Store.Get().Ops[r.PathValue("id")]
			if o == nil {
				return nil, &engine.Error{Status: http.StatusNotFound, Code: "not_found", Message: "there is no such operation"}
			}
			return viewOp(o), nil
		},
		"GET /v1/log": func(*http.Request) (any, error) {
			entries, err := e.Log.List()
			if entries == nil {
				entries = []officelog.Entry{}
			}
			return map[string]any{"entries": entries}, err
		},
	}
	for _, kind := range []string{"stop", "start", "suspend", "resume", "reload"} {
		routes["POST /v1/engineers/{id}/"+kind] = func(r *http.Request) (any, error) {
			return started(e.Begin(r.PathValue("id"), kind, actor(r), nil))
		}
	}
	return serve(e.Logger, func(s string) string { return secret.Scrub(s, e.Store.Get().Secrets()...) }, routes)
}
