package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/idtoken"
	"github.com/txehq/OpenClash/office/internal/live"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// NewEngineer is what an administrator enters.
type NewEngineer struct {
	Name, Email string
	Link        secret.Text
	Follow      bool
}

var email = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_{|}~-]{1,64}@[a-z0-9-]+(\.[a-z0-9-]+)+$`)

func badField(field, format string, a ...any) error {
	e := refuse(http.StatusBadRequest, "bad_request", format, a...)
	e.Field = field
	return e
}

// GoodName accepts up to 64 printable characters.
func GoodName(s string) bool {
	if s == "" || len(s) > 256 || utf8.RuneCountInString(s) > 64 || s != strings.TrimSpace(s) || !utf8.ValidString(s) {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Create gives a person a slot and starts setting them up. The record, the slot and the
// journal entry are one write, so a crash cannot leave a slot without an operation.
func (e *Engine) Create(ctx context.Context, by string, in NewEngineer) (id, op string, err error) {
	in.Name, in.Email = strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Email))
	if !GoodName(in.Name) {
		return "", "", badField("name", "enter a name of up to 64 characters")
	}
	if len(in.Email) > 254 || !email.MatchString(in.Email) {
		return "", "", badField("email", "enter a work email address")
	}
	if err := goodLink(in.Link); err != nil {
		return "", "", err
	}
	if err := e.ready(); err != nil {
		return "", "", err
	}
	// Before the lock, because it may take long. Who gets a slot meanwhile is in the store, which
	// is read below. Who loses one may still be in here, and then this is refused once.
	take, err := e.slots(ctx)
	if err != nil {
		return "", "", err
	}
	eng := &store.Engineer{ID: newID("eng_"), Name: in.Name, Email: in.Email, State: store.SetupIncomplete,
		Subscription: in.Link, WiFiPassword: newPassword(), WiFiPending: true, Follow: in.Follow, Created: e.Now().UTC()}
	o := e.newOp("create", eng.ID, by, kinds["create"].steps)
	err = e.admit(func(s *store.State) error {
		for _, other := range s.Engineers {
			if other.Email == in.Email {
				return &Error{http.StatusConflict, "email_in_use", "another engineer has this email", "email"}
			}
		}
		if err := conflict(s, "create"); err != nil {
			return err
		}
		if s.Control == nil {
			a, err := take(s, true)
			if err != nil {
				return err
			}
			s.Control = &a
		}
		var err error
		if eng.Alloc, err = take(s, false); err != nil {
			return err
		}
		eng.LastOp = o.ID
		s.Engineers[eng.ID] = eng
		e.addOp(s, o)
		return nil
	}, func() { e.addWorker(eng).start() })
	return eng.ID, o.ID, err
}

// slots looks at the router and returns what gives out a slot, or the control instance.
func (e *Engine) slots(ctx context.Context) (take func(s *store.State, control bool) (numbering.Alloc, error), err error) {
	problem := func(p config.Problem) error { return &Error{http.StatusConflict, p.Code, p.Message, p.Field} }
	if len(e.Problems) > 0 {
		return nil, problem(e.Problems[0])
	}
	snap, err := e.snapshot(ctx)
	if err != nil {
		e.Logger.Error("the router's state cannot be read", "error", e.scrub(err.Error()))
		return nil, refuse(http.StatusServiceUnavailable, "live_read_failed", "the router's state cannot be read, so clashes cannot be ruled out")
	}
	return func(s *store.State, control bool) (numbering.Alloc, error) {
		a, problems := numbering.Next(e.Config, snap, s.Allocs(), control)
		if len(problems) > 0 {
			return a, problem(problems[0])
		}
		return a, nil
	}, nil
}

// claim is called before the first thing is made with an allocation. Its numbers were free when they
// were given out, which may be long ago, so the router is looked at again. What was not made is not
// ours: numbers that are only reserved are checked like new ones, and so are those of an instance that
// was to be made and is not there.
func (e *Engine) claim(ctx context.Context, a numbering.Alloc) error {
	snap, err := e.snapshot(ctx)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		e.Logger.Error("the router's state cannot be read", "error", e.scrub(err.Error()))
		return refuse(http.StatusServiceUnavailable, "live_read_failed", "the router's state cannot be read, so clashes cannot be ruled out")
	}
	if !a.Reserved && slices.ContainsFunc(snap.Instances, func(i live.Instance) bool { return i.Number == a.Instance }) {
		return nil
	}
	if p := numbering.Recheck(e.Config, snap, a, e.Store.Get().Allocs()); len(p) > 0 {
		return &Error{http.StatusConflict, p[0].Code, p[0].Message, p[0].Field}
	}
	if !a.Reserved {
		return nil
	}
	// written first: after a crash in the next step, what is there is ours
	return e.Store.Update(func(s *store.State) error {
		if s.Control != nil && s.Control.Slot == a.Slot {
			s.Control.Reserved = false
		}
		for _, p := range s.Engineers {
			if p.Alloc.Slot == a.Slot {
				p.Alloc.Reserved = false
			}
		}
		return nil
	})
}

// goodLink never quotes the link, not even a broken one.
func goodLink(link secret.Text) error {
	u, err := url.Parse(link.Reveal())
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || len(link) > 4096 {
		return badField("subscription", "enter the subscription link, starting with https://")
	}
	return nil
}

// ChangeSubscription gives an engineer another link. It replaces the stored one only once its profile
// has passed every check; until then, and after a failure, the last working profile stays. Who is
// stopped or suspended stays so: the profile is tried behind the closed gate. Who was never set up
// has no working profile, so their set-up is tried again with the new link.
func (e *Engine) ChangeSubscription(engineer, by string, link secret.Text) (string, error) {
	if err := goodLink(link); err != nil {
		return "", err
	}
	s := e.Store.Get()
	kind := changeLink
	if p := s.Engineers[engineer]; p != nil {
		switch p.State {
		case store.Stopped, store.Suspended:
			kind = changeLinkWhileStopped
		case store.SetupIncomplete:
			if last := s.Ops[p.LastOp]; last != nil {
				return e.rerun(engineer, by, last, func(p *store.Engineer) { p.Subscription = link })
			}
		}
	}
	return e.begin(engineer, kind, by, link, nil)
}

// ReplaceWiFiPassword makes a new password. The old one is gone at once, because this is for one that
// someone else knows.
func (e *Engine) ReplaceWiFiPassword(engineer, by string) (string, error) {
	return e.Begin(engineer, replaceWiFi, by, func(p *store.Engineer) error {
		p.WiFiPassword, p.WiFiPending, p.WiFiShown = newPassword(), true, false
		return nil
	})
}

// ShowWiFiPassword returns the password once. That it was shown is written first: when the answer
// gets lost, a new password has to be made.
func (e *Engine) ShowWiFiPassword(engineer, by string) (secret.Text, error) {
	var p store.Engineer
	err := e.Store.Update(func(s *store.State) error {
		now := s.Engineers[engineer]
		switch {
		case now == nil:
			return refuse(http.StatusNotFound, "not_found", "there is no such engineer")
		case now.State == store.Deleting:
			return refuse(http.StatusConflict, "wrong_state", "this cannot be done while the state is %s", now.State)
		case now.WiFiPending:
			return refuse(http.StatusConflict, "password_pending", "the Wi-Fi controller does not have this password yet")
		case now.WiFiShown:
			return refuse(http.StatusConflict, "already_shown", "this password was shown before; replace it to see a new one")
		}
		now.WiFiShown = true
		p = *now
		// before the state is written, so that no password is ever seen without an entry
		return e.Log.Append(officelog.Entry{Who: p.Name, WhoID: p.ID, By: by, Action: "show_wifi_password", Result: store.Done})
	})
	if err != nil {
		return "", err
	}
	return p.WiFiPassword, nil
}

// newPassword is a Wi-Fi password without letters that look alike.
func newPassword() secret.Text {
	const letters = "abcdefghjkmnpqrstuvwxyz23456789." // 32, so a byte maps evenly
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = letters[b[i]&31]
	}
	return secret.Text(b)
}

// Health is the state to show: an online engineer with a fault or a closed gate, or whose core
// does not answer, is unhealthy.
func (e *Engine) Health(ctx context.Context, eng *store.Engineer) string {
	if eng.State != store.Online {
		return eng.State
	}
	if eng.Fault != "" || e.Backends.Instances == nil {
		return store.Unhealthy
	}
	if w := e.worker(eng.ID); w != nil {
		if _, shut := w.gate.now(); shut {
			return store.Unhealthy
		}
	}
	if err := e.healthy(ctx, 3*time.Second, eng); err != nil {
		return store.Unhealthy
	}
	return store.Online
}

// Devices is how many devices are connected to an engineer's network, or nil when that is not known.
func (e *Engine) Devices(ctx context.Context, p *store.Engineer) *int {
	if e.Backends.Network == nil || p.State != store.Online && p.State != store.Stopped {
		return nil
	}
	n, err := look(e, ctx, 2*time.Second, "Devices", p.Alloc.Instance, e.Backends.Network.Devices, p.Alloc)
	if err != nil {
		return nil
	}
	return &n
}

// SameExit names everyone else online with this engineer's exit address, which should be their own.
// It is for administrators only.
func (e *Engine) SameExit(p *store.Engineer) []string {
	names := []string{}
	for _, o := range e.Store.Get().Engineers {
		if o.ID != p.ID && p.ExitIP != "" && o.ExitIP == p.ExitIP && o.State == store.Online && p.State == store.Online {
			names = append(names, o.Name)
		}
	}
	slices.Sort(names)
	return names
}

func (e *Engine) healthy(ctx context.Context, limit time.Duration, p *store.Engineer) error {
	_, err := look(e, ctx, limit, "Healthy", p.Alloc.Instance, func(ctx context.Context, a numbering.Alloc) (any, error) {
		return nil, e.Backends.Instances.Healthy(ctx, a)
	}, p.Alloc)
	return err
}

func noControl() error {
	return refuse(http.StatusConflict, "instance_down", "the control instance is not set up")
}

// ControlGroups reads the control instance's groups and choices.
func (e *Engine) ControlGroups(ctx context.Context) ([]backend.Group, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	control := e.Store.Get().Control
	if control == nil {
		return nil, noControl()
	}
	groups, err := look(e, ctx, readLimit, "Groups", control.Instance, e.Backends.Follow.Groups, *control)
	if err != nil {
		return nil, refuse(http.StatusConflict, "instance_down", "the control instance cannot be read: %s", e.explain(err))
	}
	return groups, nil
}

// SelectControl makes a choice on the control instance and copies it to everyone who follows.
func (e *Engine) SelectControl(ctx context.Context, by string, sel backend.Selection) (string, error) {
	groups, err := e.ControlGroups(ctx)
	if err != nil {
		return "", err
	}
	err = badField("group", "the control instance has no such group")
	for _, g := range groups {
		if g.Name == sel.Group {
			err = badField("node", "this group has no such node")
			for _, n := range g.Options {
				if n == sel.Node {
					err = nil
				}
			}
		}
	}
	if err != nil {
		return "", err
	}
	return e.BeginShared(controlSelect, by, func(s *store.State, op *store.Op) error {
		op.Selection = &sel
		op.Steps = []store.Step{{Name: "select", State: store.Pending}}
		perEngineer(s, op, "follow", func(eng *store.Engineer) bool { return online(eng) && eng.Follow })
		return nil
	})
}

// forbidden is what a rule's range may not cover.
func (e *Engine) forbidden(personal bool) ([]rules.Network, error) {
	out := []rules.Network{{Prefix: e.Config.CIDRBase, What: "the engineer networks"}}
	for _, p := range e.Config.FakeIPPools {
		out = append(out, rules.Network{Prefix: p, What: "a fake-IP pool"})
	}
	for _, a := range e.Store.Get().Allocs() {
		out = append(out, rules.Network{Prefix: a.FakeIP, What: "a fake-IP pool"})
		if a.CIDR.IsValid() {
			out = append(out, rules.Network{Prefix: a.CIDR, What: "an engineer network"})
		}
	}
	addrs, err := look(e, e.ctx, readLimit, "RouterAddrs", 0, func(context.Context, struct{}) ([]netip.Addr, error) { return e.Live.RouterAddrs() }, struct{}{})
	if err != nil {
		e.Logger.Error("the router's addresses cannot be read", "error", e.scrub(err.Error()))
		return nil, refuse(http.StatusServiceUnavailable, "live_read_failed", "the router's addresses cannot be read")
	}
	for _, a := range addrs {
		out = append(out, rules.Network{Prefix: netip.PrefixFrom(a, 32), What: "an address of the router"})
	}
	if personal {
		out = append(out, rules.Private()...)
	}
	return out, nil
}

func ruleError(err error) error {
	var r *rules.Error
	if errors.As(err, &r) {
		return &Error{http.StatusUnprocessableEntity, r.Code, r.Message, r.Field}
	}
	return err
}

const maxAccess = 50

// checkAccess validates the office allow-list. The router itself can't be on it: that
// would open LuCI and SSH to every engineer.
func (e *Engine) checkAccess(in []backend.AccessRule) ([]backend.AccessRule, error) {
	if len(in) > maxAccess {
		return nil, badField("rules", "there can be at most %d entries", maxAccess)
	}
	forbidden, err := e.forbidden(false)
	if err != nil {
		return nil, err
	}
	out := make([]backend.AccessRule, 0, len(in))
	seen := map[backend.AccessRule]bool{}
	for i, r := range in {
		field := func(name string) string { return "rules[" + strconv.Itoa(i) + "]." + name }
		a, err := netip.ParseAddr(strings.TrimSpace(r.Address))
		if err != nil || !a.Is4() || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
			return nil, badField(field("address"), "enter one IPv4 address")
		}
		for _, n := range forbidden {
			if n.Prefix.Contains(a) {
				return nil, badField(field("address"), "%s is in or is %s", a, n.What)
			}
		}
		if r.Protocol != "tcp" && r.Protocol != "udp" {
			return nil, badField(field("protocol"), "the protocol must be tcp or udp")
		}
		if r.Port < 1 || r.Port > 65535 {
			return nil, badField(field("port"), "the port must be from 1 to 65535")
		}
		r.Address = a.String()
		if seen[r] {
			return nil, badField(field("address"), "this entry is there twice")
		}
		seen[r] = true
		out = append(out, r)
	}
	return out, nil
}

// SignIn exchanges verified claims for a session. The first time, a verified email that
// matches an engineer nobody has claimed binds them to the issuer and subject; after that
// only these count.
func (e *Engine) SignIn(c idtoken.Claims) (handle string, expires time.Time, err error) {
	e.admission.Lock() // a suspend that is being accepted must not miss this session
	defer e.admission.Unlock()
	var found *store.Engineer
	match := func(s *store.State) *store.Engineer {
		for _, eng := range s.Engineers {
			if eng.Subject != "" && eng.Issuer == c.Issuer && eng.Subject == c.Subject {
				return eng
			}
		}
		return nil
	}
	found = match(e.Store.Get())
	// the form is checked before the case is folded: folding turns some other letters into ASCII
	mail := c.Email
	if strings.IndexFunc(mail, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		mail = ""
	}
	mail = strings.ToLower(mail)
	if found == nil && c.EmailVerified && email.MatchString(mail) {
		err = e.Store.Update(func(s *store.State) error {
			for _, eng := range s.Engineers {
				if eng.Subject == "" && eng.State != store.Deleting && eng.Email == mail {
					eng.Issuer, eng.Subject = c.Issuer, c.Subject
					return nil
				}
			}
			return noProfile()
		})
		if err != nil {
			return "", time.Time{}, err
		}
		found = match(e.Store.Get())
		e.record(officelog.Entry{Who: found.Name, WhoID: found.ID, By: found.Name, Action: "bind_account", Result: store.Done})
	}
	if found == nil {
		return "", time.Time{}, noProfile()
	}
	if err := portalState(found); err != nil {
		return "", time.Time{}, err
	}
	handle, expires = e.Sessions.New(found.ID)
	return handle, expires, nil
}

func noProfile() error {
	return refuse(http.StatusForbidden, "no_profile", "there is no network profile for this account")
}

func portalState(eng *store.Engineer) error {
	switch eng.State {
	case store.Suspended:
		return refuse(http.StatusForbidden, "suspended", "your network access is suspended")
	case store.Deleting:
		return noProfile()
	}
	return nil
}

// FromSession finds the engineer of a session handle. It is the only way a portal call
// gets an engineer.
func (e *Engine) FromSession(handle string) (*store.Engineer, error) {
	id, ok := e.Sessions.Get(handle)
	eng := e.Store.Get().Engineers[id]
	if !ok || eng == nil {
		return nil, refuse(http.StatusUnauthorized, "session_expired", "sign in again")
	}
	return eng, portalState(eng)
}

// SetPersonal applies an engineer's rules at once and stores them when they work. With
// undo it goes back to the version before instead.
func (e *Engine) SetPersonal(engineer string, rev int, in []rules.Rule, undo bool) (store.Personal, error) {
	var none store.Personal
	if err := e.ready(); err != nil {
		return none, err
	}
	forbidden, err := e.forbidden(true)
	if err != nil {
		return none, err
	}
	if len(running(e.Store.Get(), engineer)) > 0 {
		return none, refuse(http.StatusConflict, "busy", "another change is running; try again when it has finished")
	}
	// The worker does it, and not under the request's context: a browser that goes away must not
	// cut an apply in half.
	out := none
	_, r := e.ask(engineer, e.StepTimeout+readLimit, &job{do: func(ctx context.Context, w *worker, p *store.Engineer) (_ string, err error) {
		next, err := w.personal(ctx, p, rev, in, undo, forbidden)
		if context.Cause(ctx) == nil && err == nil {
			out = next
		}
		return "", err
	}})
	switch {
	case r.msg != "": // deleted meanwhile
		return none, noProfile()
	case errors.Is(r.err, errNewer):
		return none, refuse(http.StatusConflict, "busy", "another change is running; try again when it has finished")
	case errors.Is(r.err, errShutdown):
		return none, errClosing
	case errors.Is(r.err, context.DeadlineExceeded):
		return none, refuse(http.StatusInternalServerError, "instance_down", "the rules took too long; your network is blocked until it is checked")
	case r.err != nil:
		return none, r.err
	}
	return out, nil
}

// personal is SetPersonal in the worker's hands.
func (w *worker) personal(ctx context.Context, eng *store.Engineer, rev int, in []rules.Rule, undo bool, forbidden []rules.Network) (store.Personal, error) {
	var none store.Personal
	e := w.e
	if err := portalState(eng); err != nil {
		return none, err
	}
	if e.Health(ctx, eng) != store.Online {
		return none, refuse(http.StatusConflict, "instance_down", "your network is not running, so rules cannot be changed")
	}
	s := e.Store.Get()
	if err := conflict(s, "reload"); err != nil { // company rules are being changed
		return none, err
	}
	old, err := e.Store.LoadRules(eng.ID)
	if err != nil {
		return none, err
	}
	if rev != old.Rev {
		return none, stale()
	}
	next := store.Personal{Rev: old.Rev + 1}
	action := "rules"
	if undo {
		if len(old.History) == 0 {
			return none, refuse(http.StatusConflict, "nothing_to_undo", "there is no earlier version")
		}
		action = "rules_undo"
		last := len(old.History) - 1
		in, next.History = old.History[last].Rules, old.History[:last]
	} else {
		next.History = append(append([]store.Version{}, old.History...), store.Version{Rev: old.Rev, Time: e.Now().UTC(), Rules: old.Rules})
		if n := len(next.History); n > keepVersions {
			next.History = next.History[n-keepVersions:]
		}
	}
	if next.Rules, err = rules.Validate(in, rules.MaxPersonal, 24, forbidden); err != nil {
		return none, ruleError(err)
	}
	apply := func(personal []rules.Rule) error {
		return e.applyRules(ctx, eng, s.Company.Rules, personal)
	}
	entry := officelog.Entry{Who: eng.Name, WhoID: eng.ID, By: eng.Name, Action: action, Result: store.Done}
	if err = apply(next.Rules); err == nil {
		e.Hook("rules applied")
		if err = e.Store.SaveRules(eng.ID, next); err == nil {
			e.record(entry)
			return next, nil
		}
	}
	if context.Cause(ctx) != nil { // whatever comes next applies the stored rules
		return none, context.Cause(ctx)
	}
	why := e.explain(err, "step", "rules", "engineer", eng.ID)
	entry.Result = store.Failed
	e.record(entry)
	if err := apply(old.Rules); err != nil {
		if context.Cause(ctx) != nil {
			return none, context.Cause(ctx)
		}
		_ = w.fault(ctx, notRestored, err)
		return none, refuse(http.StatusInternalServerError, "instance_down", "the rules did not work and the last working ones could not be restored; your network is blocked")
	}
	return none, refuse(http.StatusBadGateway, "apply_failed_restored", "the rules did not work and the last working ones are back: %s", why)
}

// CheckHost says which rule decides where host goes.
func (e *Engine) CheckHost(ctx context.Context, eng *store.Engineer, host string) (target, layer string, rule *rules.Rule, err error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if a, err := netip.ParseAddr(host); !(err == nil && a.Is4()) && !rules.ValidDomain(host) {
		return "", "", nil, badField("host", "enter a domain name or an IPv4 address")
	}
	if e.Health(ctx, eng) != store.Online {
		return "", "", nil, refuse(http.StatusConflict, "instance_down", "your network is not running")
	}
	personal, err := e.Store.LoadRules(eng.ID)
	if err != nil {
		return "", "", nil, err
	}
	if layer, rule := ruleSet(e.Store.Get().Company.Rules, personal.Rules).Match(host); rule != nil {
		return rule.Target, layer, rule, nil
	}
	target, err = look(e, ctx, readLimit, "ProfileTarget", eng.Alloc.Instance, func(ctx context.Context, host string) (string, error) {
		return e.Backends.Rules.ProfileTarget(ctx, eng.Alloc, host)
	}, host)
	if err != nil {
		return "", "", nil, refuse(http.StatusConflict, "instance_down", "your network did not answer: %s", e.explain(err))
	}
	return target, "profile", nil, nil
}
