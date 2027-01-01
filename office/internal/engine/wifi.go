package engine

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/config"
	"github.com/txehq/OpenClash/office/internal/officelog"
	"github.com/txehq/OpenClash/office/internal/secret"
	"github.com/txehq/OpenClash/office/internal/store"
)

// A Wi-Fi password reaches the controller in one of two ways. Automatic: the worker calls
// backend.WiFi. By hand: a person enters it in Omada and confirms that.
//
// What a person has to do is not stored. It follows from the engineer's state and from WiFiEntry,
// which is what the controller has as far as the daemon knows. So it is there again after a restart,
// nothing runs while it waits, and only its own engineer is concerned. A password nobody was shown
// cannot be in the controller. One that was shown counts as being there until a person confirms that
// it was removed.

// What a person has to do.
const (
	addWiFi     = "add"
	changeWiFi  = "replace"
	removeWiFi  = "remove"
	noName      = "wifi_name is not set, so nobody can be told which Wi-Fi the password is for"
	wifiRemoved = "confirm_wifi_removed"
	wifiAdded   = "confirm_wifi_added"
)

func wifiTask(p *store.Engineer) string {
	switch {
	case !p.WiFiByHand:
		return ""
	case p.State == store.Suspended || p.State == store.Deleting:
		if p.WiFiEntry != store.EntryNone {
			return removeWiFi
		}
		return ""
	case p.NoWiFi || p.WiFiEntry == store.EntryGood || p.Alloc.Reserved: // the VLAN may still prove to be taken
		return ""
	case p.WiFiEntry == store.EntryOld:
		return changeWiFi
	}
	return addWiFi
}

// taskID names a task for its confirmation. Another password or a suspend in between makes another.
func taskID(p *store.Engineer, task string) string { return fmt.Sprintf("%d-%s", p.WiFiStep, task) }

// EntryName is what the password's entry is called in the controller, by hand and automatic. It is
// plain ASCII, and a later engineer with the same VLAN gets another.
func EntryName(p *store.Engineer) string {
	id := strings.TrimPrefix(p.ID, "eng_")
	return fmt.Sprintf("oc-%d-%s", p.Alloc.VLAN, id[:min(6, len(id))])
}

// WiFiStep is what a person has to do in Omada. The password is not in it.
type WiFiStep struct {
	ID       string   `json:"id"`
	Do       string   `json:"do"` // add, replace or remove
	WiFiName string   `json:"wifi_name"`
	VLAN     int      `json:"vlan"`
	Entry    string   `json:"entry"`
	Until    string   `json:"until"` // what is so until it is confirmed
	Todo     []string `json:"todo"`
	Confirm  string   `json:"confirm"`
}

// ByHand returns what a person has to do in Omada for p, or nil. The wording is that of Omada
// Controller 6.1 to 6.4 (docs/office-network.md).
func (e *Engine) ByHand(p *store.Engineer) *WiFiStep {
	task := wifiTask(p)
	if task == "" {
		return nil
	}
	s := &WiFiStep{ID: taskID(p, task), Do: task, WiFiName: e.Config.WiFiName, VLAN: p.Alloc.VLAN, Entry: EntryName(p), Until: untilDone(p, task)}
	wifi := fmt.Sprintf("the Wi-Fi %q", s.WiFiName)
	if s.WiFiName == "" {
		wifi = "the engineers' Wi-Fi"
	}
	s.Todo = []string{fmt.Sprintf("In Omada, open the site, then Network Config > Profile > PPSK, and the PPSK profile that %s uses.", wifi)}
	todo := func(format string, a ...any) { s.Todo = append(s.Todo, fmt.Sprintf(format, a...)) }
	// a device that is connected may stay so: Omada's documentation does not say
	reconnect := func() {
		todo("Under Clients, disconnect every device on VLAN %d, so that none stays connected with the old password.", s.VLAN)
	}
	switch task {
	case addWiFi:
		todo("Choose Add. If there is an entry %q already, edit that one instead.", s.Entry)
		todo("Name: %s. Passphrase: the password shown here. VLAN Assignment: %d. Bind no MAC address.", s.Entry, s.VLAN)
		todo("Save the profile.")
		s.Confirm = "I added it by hand in Omada"
	case changeWiFi:
		todo("Edit the entry %q. If there is none, choose Add.", s.Entry)
		todo("Name: %s. Passphrase: the new password shown here. VLAN Assignment: %d. Bind no MAC address.", s.Entry, s.VLAN)
		todo("Save the profile.")
		reconnect()
		s.Confirm = "I replaced it by hand in Omada"
	case removeWiFi:
		todo("Find the entry %q and delete it. Delete acts on every entry the search shows, so check that it shows this one only.", s.Entry)
		todo("Save the profile.")
		reconnect()
		s.Confirm = "I removed it by hand in Omada"
	}
	return s
}

// untilDone never says that a password is off or gone: only a person knows that.
func untilDone(p *store.Engineer, task string) string {
	switch {
	case task == addWiFi:
		return "the Wi-Fi password is not confirmed yet; the network does not wait for it"
	case task == changeWiFi:
		return "the old Wi-Fi password still works until the new one is confirmed"
	case p.State == store.Deleting:
		return fmt.Sprintf("internet and portal are blocked, but the password still works on the Wi-Fi until its entry is removed in Omada; slot %d and VLAN %d stay taken until then", p.Alloc.Slot, p.Alloc.VLAN)
	}
	return "internet and portal are blocked, but the password still works on the Wi-Fi until its entry is removed in Omada"
}

// stepEnd is how a step ends that has done its part on the router.
func stepEnd(p *store.Engineer, name, msg string) store.Step {
	task := ""
	switch name {
	case "create_wifi", "replace_wifi":
		// while a resume runs the state is still suspended, and the password is wanted all the same
		if p.WiFiByHand && !p.NoWiFi && p.WiFiEntry != store.EntryGood && !(name == "replace_wifi" && p.State == store.Suspended) {
			if task = addWiFi; p.WiFiEntry == store.EntryOld {
				task = changeWiFi
			}
		}
	case "disable_wifi", "delete_wifi":
		if p.WiFiByHand && p.WiFiEntry != store.EntryNone {
			task = removeWiFi
		}
	}
	if task == "" {
		return store.Step{Name: name, State: store.Done, Message: msg}
	}
	return store.Step{Name: name, State: store.Waiting, Message: untilDone(p, task)}
}

func waits(op *store.Op) bool {
	for _, st := range op.Steps {
		if st.State == store.Waiting {
			return true
		}
	}
	return false
}

// settleWaiting ends the steps of an engineer's operations that wait for a person, but for those of
// one operation. With a task it ends only those that wait for it.
func (e *Engine) settleWaiting(s *store.State, engineer, except, task, state, msg string) (ended []*store.Op) {
	for _, o := range s.Ops {
		if o.Engineer != engineer || o.ID == except || !waits(o) {
			continue
		}
		for i := range o.Steps {
			removes := o.Steps[i].Name == "disable_wifi" || o.Steps[i].Name == "delete_wifi"
			if o.Steps[i].State == store.Waiting && (task == "" || removes == (task == removeWiFi)) {
				o.Steps[i].State, o.Steps[i].Message = state, msg
			}
		}
		if o.State == store.Waiting && !waits(o) {
			o.State, o.Ended = store.Done, e.Now().UTC()
			ended = append(ended, o)
		}
	}
	return ended
}

// turnOver is called when an engineer's password is replaced, or must not work any more. Whoever
// still looks at the task before cannot confirm it.
func (e *Engine) turnOver(s *store.State, p *store.Engineer, op *store.Op) {
	if !p.WiFiByHand {
		return
	}
	if p.WiFiStep++; p.WiFiEntry == store.EntryGood { // from now on a person may have removed it
		p.WiFiEntry = store.EntryMaybe
	}
	p.WiFiPending = true
	e.settleWaiting(s, p.ID, op.ID, "", store.Failed, "nobody confirmed this before "+op.Kind+" took over")
}

// renew gives p another password.
func (e *Engine) renew(p *store.Engineer) error {
	if p.NoWiFi {
		if e.Config.WiFiByHand && e.Config.WiFiName == "" {
			return &Error{http.StatusConflict, "config", noName, "wifi_name"}
		}
		p.NoWiFi, p.WiFiByHand = false, e.Config.WiFiByHand
	}
	p.WiFiPassword, p.WiFiPending, p.WiFiShown = newPassword(), true, false
	if p.WiFiEntry != store.EntryNone {
		p.WiFiEntry = store.EntryOld
	}
	return nil
}

// ConfirmWiFi records that a person has done the step in Omada. It returns the operation that waited
// for it, if there is one.
func (e *Engine) ConfirmWiFi(engineer, by, step string) (op string, err error) {
	err = e.admit(func(s *store.State) error {
		p := s.Engineers[engineer]
		if p == nil {
			return refuse(http.StatusNotFound, "not_found", "there is no such engineer")
		}
		task := wifiTask(p)
		if task == "" || step != taskID(p, task) {
			return refuse(http.StatusConflict, "step_changed", "this step is no longer the one to do; look at the engineer again")
		}
		if p.WiFiEntry == store.EntryNone {
			return refuse(http.StatusConflict, "not_shown", "nobody has seen this password yet, so it cannot be in Omada")
		}
		action, done := wifiAdded, "confirmed by hand"
		if task == removeWiFi {
			action, p.WiFiEntry = wifiRemoved, store.EntryNone
		} else {
			p.WiFiEntry, p.WiFiPending, p.WiFiShown = store.EntryGood, false, true
		}
		for _, o := range e.settleWaiting(s, engineer, "", task, store.Done, done) {
			if op = o.ID; o.Kind == "delete" { // the slot is still to be released
				o.State, o.Ended = store.Running, time.Time{}
			}
		}
		if p.State == store.Deleting && !hasDelete(s, engineer) { // the package was to be removed
			o := e.newOp("delete", engineer, by, kinds["delete"].steps)
			op, p.LastOp = o.ID, o.ID
			e.addOp(s, o)
		}
		// before the state is written, so that no password counts as removed without an entry
		return e.Log.Append(officelog.Entry{Who: p.Name, WhoID: p.ID, By: by, Action: action, Result: store.Done, Key: p.ID + "/" + step})
	}, func() {
		if w := e.worker(engineer); w != nil {
			w.again(false)
		}
	})
	if err != nil {
		return "", err
	}
	return op, nil
}

func hasDelete(s *store.State, engineer string) bool {
	for _, o := range s.Ops {
		if o.Engineer == engineer && o.Kind == "delete" {
			return true
		}
	}
	return false
}

// ---- changing the way ----

// settled is the options with the way that can be used: without a part for the controller, only by hand.
func (o Options) settled() Options {
	if !o.Config.WiFiByHand && o.Backends.WiFi == nil {
		o.Config.WiFiByHand = true
		o.Problems = append(o.Problems[:len(o.Problems):len(o.Problems)], config.Problem{Code: "config", Field: "wifi_passwords",
			Message: "this version cannot give Wi-Fi passwords to the controller itself: set wifi_passwords to manual. Until then they are entered by hand, and nobody can be added"})
	}
	return o
}

// KeepByHand hands the password of p over to a person. What the controller has is known: it had this
// password, or a change was not finished. One that is suspended is still there, turned off at most.
func KeepByHand(p *store.Engineer) {
	p.WiFiByHand, p.WiFiStep = true, p.WiFiStep+1
	switch {
	case p.NoWiFi || p.Alloc.Reserved && p.WiFiPending:
		p.WiFiEntry = store.EntryNone
	case p.WiFiPending && p.State != store.SetupIncomplete:
		p.WiFiEntry = store.EntryOld
	case !p.WiFiPending && (p.State == store.Online || p.State == store.Stopped):
		p.WiFiEntry = store.EntryGood
	default:
		p.WiFiEntry, p.WiFiPending = store.EntryMaybe, true
	}
}

// handOver brings an engineer to the way that is set. To by hand always works. To automatic it waits
// until the controller surely has no password of theirs: an entry made by hand may be called anything,
// so the daemon could neither change nor remove it. A suspend, its confirmation and a resume get there.
func (w *worker) handOver(p *store.Engineer) (changed bool) {
	byHand := w.e.Config.WiFiByHand
	if byHand == p.WiFiByHand || p.NoWiFi || !byHand && (p.WiFiEntry != store.EntryNone || p.State == store.Deleting) {
		return false
	}
	did := false
	err := w.e.Store.Update(func(s *store.State) error {
		now := s.Engineers[w.id]
		if now == nil || now.WiFiByHand != p.WiFiByHand || !byHand && now.WiFiEntry != store.EntryNone {
			return nil
		}
		if did = true; byHand {
			KeepByHand(now)
			return nil
		}
		now.WiFiByHand, now.WiFiPending, now.WiFiShown = false, true, false
		w.e.settleWaiting(s, w.id, "", "", store.Done, "the router gives it to the controller now")
		return nil
	})
	if err != nil {
		w.e.Logger.Error("the state could not be written", "error", w.e.scrub(err.Error()))
		return false
	}
	if did && !byHand { // the controller has nothing of theirs
		w.setOff(wifiIsOff)
	}
	return did
}

// ---- the automatic way ----

func wifiUser(p *store.Engineer) backend.WiFiUser {
	return backend.WiFiUser{ID: p.ID, Name: p.Name, Entry: EntryName(p), VLAN: p.Alloc.VLAN, Password: p.WiFiPassword}
}

// callWiFi calls the controller for an engineer whose password it gets automatically.
func (w *worker) callWiFi(ctx context.Context, p *store.Engineer, call func(backend.WiFi, context.Context, backend.WiFiUser) error) error {
	switch {
	case p.WiFiByHand || p.NoWiFi:
		return nil
	case w.e.Config.WiFiByHand: // handOver could not write it yet
		return refuse(http.StatusInternalServerError, "failed", "Wi-Fi passwords are entered by hand now, and that could not be stored yet")
	}
	return do(w.e, ctx, func(ctx context.Context, u backend.WiFiUser) error { return call(w.e.Backends.WiFi, ctx, u) }, wifiUser(p))
}

// wifiOff is what the worker knows of a password that the router gave to the controller.
type wifiOff int

const (
	wifiOn      wifiOff = iota // it works, or may work
	wifiUnknown                // the daemon has started and not tried yet
	wifiIsOff                  // the controller has said so, and was not given it again
)

func (w *worker) setOff(now wifiOff) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.off = now
}

// endWiFi turns a password off or deletes it.
func (w *worker) endWiFi(ctx context.Context, p *store.Engineer, call func(backend.WiFi, context.Context, backend.WiFiUser) error) error {
	err := w.callWiFi(ctx, p, call)
	if err == nil {
		w.setOff(wifiIsOff)
	} else {
		w.setOff(wifiOn)
	}
	return err
}

// What may still work of someone who is meant to have no internet.
const (
	stillNetwork = "network"
	stillWiFi    = "wifi_password"
)

// MayStillWork lists what an engineer should not be able to use any more and perhaps can: it is not
// closed yet, or nobody has confirmed that it is. An empty list says that nothing works. It is false
// when that is not known yet, and for who is online without a fault. What is meant to work, such as
// the Wi-Fi password of someone who is stopped, is not in it.
func (e *Engine) MayStillWork(p *store.Engineer) ([]string, bool) {
	w := e.worker(p.ID)
	if w == nil || p.State == store.Online && p.Fault == "" {
		return nil, false
	}
	out := []string{}
	if !w.gate.closed(shutTo(p)) { // Start returns only after a try, so this is never unknown
		out = append(out, stillNetwork)
	}
	if p.NoWiFi || p.State != store.Suspended && p.State != store.Deleting {
		return out, true
	}
	w.mu.Lock()
	off := w.off
	w.mu.Unlock()
	switch {
	case p.WiFiByHand:
		if wifiTask(p) != removeWiFi {
			return out, true
		}
	case off == wifiIsOff:
		return out, true
	case off == wifiUnknown && len(out) == 0:
		return nil, false
	}
	return append(out, stillWiFi), true
}

// ensureWiFi gives the controller the stored password. Only then can it be shown. By hand it does
// nothing: the step waits for a person.
func (w *worker) ensureWiFi(ctx context.Context, p *store.Engineer) error {
	w.setOff(wifiOn) // whatever becomes of the call
	if err := w.callWiFi(ctx, p, backend.WiFi.Ensure); err != nil || p.WiFiByHand || !p.WiFiPending {
		return err
	}
	return w.change(func(now *store.Engineer) {
		if now.WiFiPassword == p.WiFiPassword && !now.WiFiByHand {
			now.WiFiPending = false
		}
	})
}

// ---- seeing a password ----

// ShowWiFiPassword returns the password. One that the router gave to the controller is shown once:
// that it was shown is written first, and when the answer gets lost, a new password has to be made.
// One that a person has to enter is shown as long as they have to, and step names what it is for.
func (e *Engine) ShowWiFiPassword(engineer, by string) (password secret.Text, step string, err error) {
	err = e.Store.Update(func(s *store.State) error {
		p := s.Engineers[engineer]
		if p == nil {
			return refuse(http.StatusNotFound, "not_found", "there is no such engineer")
		}
		switch task := wifiTask(p); {
		case p.State == store.Deleting:
			return refuse(http.StatusConflict, "wrong_state", "this cannot be done while the state is %s", p.State)
		case p.NoWiFi:
			return refuse(http.StatusConflict, "no_wifi", "this engineer has no Wi-Fi password")
		case task == addWiFi || task == changeWiFi:
			if step = taskID(p, task); p.WiFiEntry == store.EntryNone { // whoever sees it can enter it
				p.WiFiEntry = store.EntryMaybe
			}
		case p.WiFiPending:
			return refuse(http.StatusConflict, "password_pending", "the Wi-Fi controller does not have this password yet")
		case p.WiFiShown:
			return refuse(http.StatusConflict, "already_shown", "this password was shown before; replace it to see a new one")
		default:
			p.WiFiShown = true
		}
		password = p.WiFiPassword
		// before the state is written, so that no password is ever seen without an entry
		return e.Log.Append(officelog.Entry{Who: p.Name, WhoID: p.ID, By: by, Action: "show_wifi_password", Result: store.Done})
	})
	if err != nil {
		return "", "", err
	}
	return password, step, nil
}

// Erase drops what is stored about a deleted person, once their parts of the router are gone. The name
// stays until the slot is free, for the log and the page. So do the numbers, and what the router has
// under them from now on is somebody else's.
func Erase(p *store.Engineer) {
	p.Email, p.Issuer, p.Subject, p.Subscription, p.Keeping, p.WiFiPassword, p.ExitIP = "", "", "", "", "", "", ""
	p.Alloc.Reserved = true
}
