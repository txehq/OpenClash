// Package store keeps the office state in /etc/oc-office. oc-officed is its only writer: a
// lock file makes a second daemon fail. Every write goes to a temporary file, is synced,
// and is then renamed, so a crash leaves either the old or the new version.
//
// state.json holds the engineers, the operation journal and the shared rules in one file,
// so an engineer, their slot and the operation that sets them up appear together or not at
// all. Personal rules with their history are one file per engineer in rules/.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
)

// Engineer states. "unhealthy" is never stored: it is an online engineer with a fault.
const (
	SetupIncomplete = "setup_incomplete"
	Online          = "online"
	Stopped         = "stopped"
	Suspended       = "suspended"
	Deleting        = "deleting"
	Unhealthy       = "unhealthy"
)

// Engineer is the record of one person. ID is random and permanent; Alloc is replaceable.
type Engineer struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Email         string          `json:"email"`
	Issuer        string          `json:"issuer,omitempty"`
	Subject       string          `json:"subject,omitempty"`
	State         string          `json:"state"`
	Alloc         numbering.Alloc `json:"alloc"`
	Subscription  secret.Text     `json:"subscription"`
	Keeping       secret.Text     `json:"keeping,omitempty"` // the link of a checked profile that is becoming the working one
	WiFiPassword  secret.Text     `json:"wifi_password"`
	WiFiPending   bool            `json:"wifi_pending,omitempty"` // the controller does not have this password yet
	WiFiShown     bool            `json:"wifi_shown,omitempty"`   // an administrator has seen it
	NoWiFi        bool            `json:"no_wifi,omitempty"`      // only wired or tagged devices
	WiFiByHand    bool            `json:"wifi_by_hand,omitempty"` // a person enters the password in the controller
	WiFiEntry     string          `json:"wifi_entry,omitempty"`   // by hand: what the controller has, see EntryNone
	WiFiStep      int             `json:"wifi_step,omitempty"`    // by hand: counts what a person was asked to do
	Follow        bool            `json:"follow"`
	FollowMissing []string        `json:"follow_missing,omitempty"`
	ExitIP        string          `json:"exit_ip,omitempty"`
	Fault         string          `json:"fault,omitempty"`   // why an online engineer is unhealthy
	Warning       string          `json:"warning,omitempty"` // e.g. the last refresh failed
	LastOp        string          `json:"last_op,omitempty"`
	Opened        *Opened         `json:"opened,omitempty"`
	Created       time.Time       `json:"created"`
}

// What the controller has of an engineer whose password is entered by hand, as far as is known.
const (
	EntryNone  = ""      // nothing: nobody has seen the password, or its removal was confirmed
	EntryMaybe = "maybe" // perhaps this password: somebody has seen it
	EntryGood  = "good"  // this password: confirmed
	EntryOld   = "old"   // perhaps an earlier password
)

// Opened is what an engineer's network was opened on. A daemon that starts compares it with
// what it finds.
type Opened struct {
	Boot    string `json:"boot"`
	Process string `json:"process"`
	Config  string `json:"config"`
}

// Operation and step states.
const (
	Pending = "pending"
	Running = "running"
	Done    = "done"
	Failed  = "failed"
	Blocked = "blocked" // failed, and the person stays cut off until a retry succeeds
	// Waiting is neither running nor failed: the router's part is done, and a person has to do theirs.
	// Nothing runs meanwhile, and nobody else waits.
	Waiting = "waiting"
)

type Step struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// Op is a journal entry. An entry in state running is continued after a restart, from the
// first step that is not done.
type Op struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Engineer string    `json:"engineer,omitempty"`
	By       string    `json:"by"`
	State    string    `json:"state"`
	Steps    []Step    `json:"steps"`
	Attempt  int       `json:"attempt"`
	Created  time.Time `json:"created"`
	Ended    time.Time `json:"ended,omitzero"`

	Company   *CompanyRules      `json:"company,omitempty"`
	Access    *OfficeAccess      `json:"access,omitempty"`
	Selection *backend.Selection `json:"selection,omitempty"`
	Link      secret.Text        `json:"link,omitempty"` // a new subscription link, until it has passed its checks
}

// ControlProfile is what the control instance runs on. Subscription is empty until the first one
// has passed its checks.
type ControlProfile struct {
	Subscription secret.Text `json:"subscription,omitempty"`
	Keeping      secret.Text `json:"keeping,omitempty"` // as for an engineer
	ExitIP       string      `json:"exit_ip,omitempty"`
	Fault        string      `json:"fault,omitempty"`
}

type CompanyRules struct {
	Rev   int          `json:"rev"`
	Rules []rules.Rule `json:"rules"`
}

type OfficeAccess struct {
	Rev   int                  `json:"rev"`
	Rules []backend.AccessRule `json:"rules"`
}

// Personal is one engineer's rules. History holds the earlier versions, oldest first.
type Personal struct {
	Rev     int          `json:"rev"`
	Rules   []rules.Rule `json:"rules"`
	History []Version    `json:"history"`
}

type Version struct {
	Rev   int          `json:"rev"`
	Time  time.Time    `json:"time"` // when this version was replaced
	Rules []rules.Rule `json:"rules"`
}

const version = 1

type State struct {
	Version   int                  `json:"version"`
	Engineers map[string]*Engineer `json:"engineers"`
	Control   *numbering.Alloc     `json:"control,omitempty"`
	Profile   ControlProfile       `json:"control_profile,omitzero"`
	Ops       map[string]*Op       `json:"ops"`
	Company   CompanyRules         `json:"company"`
	Access    OfficeAccess         `json:"access"`
}

// Allocs is every number given out, the control instance included.
func (s *State) Allocs() []numbering.Alloc {
	var out []numbering.Alloc
	if s.Control != nil {
		out = append(out, *s.Control)
	}
	for _, e := range s.Engineers {
		out = append(out, e.Alloc)
	}
	return out
}

// Secrets is every stored secret, for secret.Scrub.
func (s *State) Secrets() []secret.Text {
	out := []secret.Text{s.Profile.Subscription, s.Profile.Keeping}
	for _, e := range s.Engineers {
		out = append(out, e.Subscription, e.Keeping, e.WiFiPassword)
	}
	for _, o := range s.Ops {
		out = append(out, o.Link)
	}
	return out
}

type Store struct {
	dir  string
	lock *os.File
	mu   sync.Mutex
	cur  *State

	// Hook is called around every durable write; the crash tests end the process in it.
	Hook func(point string)
}

// ErrLocked means that another daemon uses the directory.
var ErrLocked = errors.New("another oc-officed uses this state directory")

// Open locks and reads the directory, and makes it when it is missing. It refuses a state
// file it cannot read: an empty state would give out slots that are in use.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "rules"), 0o700); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(dir); err != nil {
		return nil, err
	} else if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if errors.Is(err, syscall.EROFS) { // the daemon must still read it, to block who must be blocked
		lock, err = os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|syscall.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, ErrLocked
	}
	s := &Store{dir: dir, lock: lock, Hook: func(string) {}}
	s.cur, err = s.read()
	if err != nil {
		lock.Close()
		return nil, err
	}
	for _, pattern := range []string{"*.tmp", "rules/*.tmp"} {
		left, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, f := range left {
			_ = os.Remove(f)
		}
	}
	return s, nil
}

// Read returns what is stored without touching anything: no lock, no directory. Files are replaced in
// one step, so this is also right while a daemon runs.
func Read(dir string) (*State, error) { return (&Store{dir: dir}).read() }

func (s *Store) Close() error { return s.lock.Close() }
func (s *Store) Dir() string  { return s.dir }

func (s *Store) read() (*State, error) {
	st := &State{Version: version}
	b, err := os.ReadFile(filepath.Join(s.dir, "state.json"))
	if err == nil {
		if err := json.Unmarshal(b, st); err != nil {
			// the JSON error can quote the file, which holds secrets
			return nil, errors.New("state.json is damaged: restore it from a backup; nothing was changed")
		}
		if st.Version != version {
			return nil, fmt.Errorf("state.json has version %d, this program reads version %d", st.Version, version)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if st.Engineers == nil {
		st.Engineers = map[string]*Engineer{}
	}
	if st.Ops == nil {
		st.Ops = map[string]*Op{}
	}
	if st.Company.Rules == nil {
		st.Company.Rules = []rules.Rule{}
	}
	if st.Access.Rules == nil {
		st.Access.Rules = []backend.AccessRule{}
	}
	return st, nil
}

// Get returns the current state. It is shared: the caller must not change it.
func (s *Store) Get() *State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// Update changes a copy of the state with fn and makes it durable. When fn or the write
// fails, nothing has changed.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(s.cur)
	if err != nil {
		return err
	}
	next := &State{}
	if err := json.Unmarshal(b, next); err != nil {
		return err
	}
	if next.Engineers == nil {
		next.Engineers = map[string]*Engineer{}
	}
	if next.Ops == nil {
		next.Ops = map[string]*Op{}
	}
	if err := fn(next); err != nil {
		return err
	}
	if err := s.write("state.json", next); err != nil {
		return err
	}
	s.cur = next
	return nil
}

func (s *Store) rulesFile(id string) string { return filepath.Join("rules", id+".json") }

// LoadRules reads an engineer's rules; without a file there are none yet.
func (s *Store) LoadRules(id string) (Personal, error) {
	p := Personal{}
	b, err := os.ReadFile(filepath.Join(s.dir, s.rulesFile(id)))
	if err == nil {
		err = json.Unmarshal(b, &p)
	} else if os.IsNotExist(err) {
		err = nil
	}
	if p.Rules == nil {
		p.Rules = []rules.Rule{}
	}
	if p.History == nil {
		p.History = []Version{}
	}
	return p, err
}

func (s *Store) SaveRules(id string, p Personal) error { return s.write(s.rulesFile(id), p) }

func (s *Store) DeleteRules(id string) error {
	s.Hook("before delete rules")
	err := os.Remove(filepath.Join(s.dir, s.rulesFile(id)))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	err = syncDir(filepath.Join(s.dir, "rules"))
	s.Hook("after delete rules")
	return err
}

func (s *Store) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFile(filepath.Join(s.dir, name), b, s.Hook)
}

// WriteFile replaces a file so that a crash leaves the old or the new content.
func WriteFile(path string, b []byte, hook func(string)) error {
	name := filepath.Base(path)
	hook("before write " + name)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	hook("before rename " + name)
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	err = syncDir(filepath.Dir(path))
	hook("after write " + name)
	return err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !strings.Contains(err.Error(), "invalid argument") {
		return err
	}
	return nil
}
