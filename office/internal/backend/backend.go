// Package backend is the contract between oc-officed and the parts that change the router
// or a Wi-Fi controller. Later changes implement one interface each; until then the shipped
// daemon has none of them and refuses to set anyone up (Set.Missing).
//
// Rules for every implementation:
//
//   - Every call can be repeated. After a crash the daemon runs the step that was cut off
//     again, so "make it so" on something that is already so must succeed and disturb
//     nothing, and removing what is gone must succeed.
//   - Return nil only when the result was read back and is right.
//   - Every call must honour cancellation: when ctx ends, it returns soon, whatever it waits
//     for. Give ctx to each command, request and lock, and a deadline to each socket. Every call
//     has a time limit, and the daemon cancels it when something newer is wanted.
//   - The daemon makes one call of a method for an instance at a time, and starts no other while
//     one hangs. So a call that ignores ctx costs that engineer their network: a read counts as
//     unknown, after one that changes something nothing else is done for them, and while
//     Gate.Set hangs on closing nothing but stopping the core cuts them off. Gate.Set is counted
//     for each access on its own (see Gate).
//   - Calls that change something for one engineer come one after another. Those of Gate are the
//     exception: they come at any time and must not wait for any other call. Closing can come
//     while opening still runs.
//   - Never put a secret in an error. Return *Error for text an administrator should read;
//     any other error is shown as "internal error" and only logged, scrubbed.
//   - Touch only what belongs to the given allocation.
//   - Work without the daemon. It may crash or be upgraded at any time, and engineers keep
//     their internet meanwhile. What a part has set up stays in force as it is, and nothing
//     may open, or stay open, because the daemon is not there to close it (see Network).
//
// On its start the daemon takes over what it finds. An engineer stays open without any call
// that changes something when the boot is the same, Gate.State and Network.Inspect
// say so, Instances.Inspect gives the process and configuration recorded when the network was opened,
// and Rules.InForce confirms the stored rules. Everybody else is blocked and checked, but for
// one case: when a reload was cut off and only the configuration differs, the working profile is
// loaded again with the network open. So
// these must look at the router, not at what the part remembers, and give an error when in doubt.
package backend

import (
	"context"
	"errors"

	"github.com/txehq/OpenClash/office/internal/numbering"
	"github.com/txehq/OpenClash/office/internal/rules"
	"github.com/txehq/OpenClash/office/internal/secret"
)

// Error is a failure with text that is safe to show and to log.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

// Running is the core process of an instance.
type Running struct {
	// Process is empty when no core runs. Otherwise it names this one process and no other of
	// the same boot, such as the process id with its start time.
	Process string
	// Config is a fingerprint of the configuration this process has loaded: numbers, profile
	// and settings, without the rules of package rules and without proxy choices. It is empty
	// when that is not known for certain, such as after a Load that was cut off.
	Config string
}

// Version names one of the two profiles an instance can have on disk. A reload goes: Prepare the
// new one, Load it, check it, then Keep it, or Load the working one again. Until Load nothing
// changes for the engineer, and with Load the core keeps running and the gate stays open.
type Version string

const (
	// Working is the last profile that passed every check. Only Keep replaces it.
	Working Version = "working"
	// New is what Prepare has made last. Nothing uses it but a call that names it.
	New Version = "new"
)

// ErrRestart is the answer of Load when the running core cannot take the profile in place. Load has
// then changed nothing. The daemon closes the gate and calls Restart.
var ErrRestart = errors.New("the core has to restart for this")

// Instances controls OpenClash instances 10 and up. The numbers in the allocation are the
// daemon's decision: ports, mark, route table and fake-IP pool are written as given.
//
// A core that is started again without the daemon, by procd or by hand, must come up with the
// working profile and the rules last applied, or not at all. No instance starts by itself at boot.
type Instances interface {
	// Ensure creates the instance, stopped, or corrects its settings. Its configuration file is the
	// first thing it makes, with a sign that it is this feature's. It fails on an instance without
	// that sign, and Stop and Remove leave such a one alone: when Ensure has failed before, the
	// number may be somebody else's by now.
	Ensure(ctx context.Context, a numbering.Alloc) error
	// Start returns once the core answers on the working profile. A healthy core that has loaded
	// it keeps its process; one that has loaded another is restarted. The gate is closed.
	Start(ctx context.Context, a numbering.Alloc) error
	// Load puts a profile into the running core while the engineer's traffic passes. The process
	// stays the same, and so do the connections as far as the core allows. The company and
	// personal rules go in together with the profile, in one step: there is no moment without
	// them, and the rejected ranges (see Rules) hold all the time. Node choices stay where the
	// profile still has the group and the node.
	// New connections may fail for a moment; the daemon allows 10 seconds for it.
	// Return nil only when the core answers and has loaded exactly this. After an error the
	// daemon asks Inspect what is loaded. Return ErrRestart rather than restart anything.
	Load(ctx context.Context, a numbering.Alloc, v Version, s rules.Set) error
	// Restart starts the core again on a profile, whether it runs or not. The gate is closed.
	Restart(ctx context.Context, a numbering.Alloc, v Version) error
	Stop(ctx context.Context, a numbering.Alloc) error
	// Healthy is a quick check: nil when the core runs and answers.
	Healthy(ctx context.Context, a numbering.Alloc) error
	// Inspect says which core process runs and with what. It changes nothing.
	Inspect(ctx context.Context, a numbering.Alloc) (Running, error)
	// Remove stops the instance and erases its files, profile included.
	Remove(ctx context.Context, a numbering.Alloc) error
}

// Access is what an engineer's network may reach. A higher one allows more.
type Access int

const (
	// Blocked is nothing at all: suspended, being deleted, or not set up yet.
	Blocked Access = iota
	// PortalOnly is the portal, with the DHCP and DNS it needs, and no internet or office service:
	// stopped, starting, or something is wrong, and the person can see what.
	PortalOnly
	// Open adds the engineer's own instance and the office allow-list.
	Open
)

func (a Access) String() string { return [...]string{"blocked", "portal only", "open"}[a] }

// Gate says what an engineer's traffic may reach, and nothing else: one element in a set of the
// feature's firewall table, for example. It is the only thing that cuts a person off at once, so
// it is small, local and fast, and needs nothing of the other parts.
type Gate interface {
	// Set changes the access. Going down ends at once what is no longer allowed, open connections
	// too: to PortalOnly those to the internet and the office, to Blocked all. For a network that
	// does not exist, Blocked and PortalOnly succeed and change nothing.
	//
	// A call for another access can come while one for the same gate still runs or hangs, one of
	// each at most. It must not wait for that one, but for the gate's own lock, and nobody may hold
	// that lock while they wait for something: a suspend blocks also while the call of a stop hangs.
	//
	// current must be asked after every wait, under the same lock as the write: when it says
	// false, something newer was decided, and Set must change nothing and return ErrStale. current
	// is quick and never waits.
	Set(ctx context.Context, a numbering.Alloc, access Access, current func() bool) error
	// State looks at the router. It changes nothing. A network that does not exist is Blocked.
	State(ctx context.Context, a numbering.Alloc) (Access, error)
}

// ErrStale is the answer of Gate.Set when current says false.
var ErrStale = errors.New("something newer was decided for this gate")

// Network owns the engineer interfaces and the feature's own firewall table. What an
// instance's core sends itself leaves from the router, not from the engineer's interface:
// the filter must keep that away from private networks as well (see Rules).
//
// The access is a state of the kernel, not of a program. While the daemon is down:
//   - a blocked network stays blocked, and another one stays as limited as it was. No timer,
//     lease or helper process is needed to keep the filter in force;
//   - an open network leads only into its own instance and to the allow-list. When the core
//     dies or is replaced there is no internet, never another way out;
//   - a reload of firewall4, netifd or dnsmasq neither removes nor bypasses the filter. If the
//     table is removed all the same, the networks have no forwarding left;
//   - after a boot no engineer network exists or forwards anything until the daemon opens it.
type Network interface {
	// Ensure creates the VLAN interface, DHCP and filter. The gate of a new network is Blocked;
	// that of one that exists stays as it is.
	Ensure(ctx context.Context, a numbering.Alloc) error
	// Inspect reports whether interface, addresses and filter are complete and exactly as Ensure
	// leaves them for this allocation. It changes nothing.
	Inspect(ctx context.Context, a numbering.Alloc) (complete bool, err error)
	// Devices counts the devices that are connected now. It changes nothing and answers within two
	// seconds. An error means that the number is not known; never return 0 for that.
	Devices(ctx context.Context, a numbering.Alloc) (int, error)
	// Remove also removes what all networks share, such as the table, with the last of them.
	Remove(ctx context.Context, a numbering.Alloc) error
	// SetOfficeAccess replaces the allow-list for every engineer network, in one step.
	// Connections that the new list allows are not disturbed.
	SetOfficeAccess(ctx context.Context, list []AccessRule) error
}

// AccessRule is one office service engineers may reach.
type AccessRule struct {
	Address  string `json:"address"`
	Protocol string `json:"protocol"` // tcp or udp
	Port     int    `json:"port"`
}

// WiFiUser is one private Wi-Fi password and the VLAN it leads to. Entry is what its entry in the
// controller is called, which is permanent and belongs to this engineer only. Find it by that: when
// the passwords are entered by hand later, people look for the same name.
type WiFiUser struct {
	ID       string
	Name     string
	Entry    string
	VLAN     int
	Password secret.Text
}

// WiFi manages private passwords on the Wi-Fi controller.
type WiFi interface {
	// Ensure creates or corrects the entry, enabled. When it has another password, that one stops
	// working, and devices that are connected with it are disconnected: it was replaced because
	// someone else may know it.
	Ensure(ctx context.Context, u WiFiUser) error
	// Disable and Delete succeed when there is no entry.
	Disable(ctx context.Context, u WiFiUser) error
	Delete(ctx context.Context, u WiFiUser) error
}

// Profiles turns a subscription link into an instance's profile.
type Profiles interface {
	// Prepare fetches the link, takes proxies, groups and rules from it, has a core test the
	// result without running it, and stores it as New. It touches neither the running core nor
	// the working profile, and the gate may be open. After an error New must not be used.
	Prepare(ctx context.Context, a numbering.Alloc, link secret.Text) error
	// Keep makes New the working profile, in one step that a crash cannot cut in half. The daemon
	// calls it once the checks have passed, and for the first profile of an instance before the
	// first start. When it has been done already, it succeeds. After an error the old one is still
	// the working profile.
	Keep(ctx context.Context, a numbering.Alloc) error
	// ExitIP returns the address the internet sees for the running instance. It asks by name
	// through the core, so it fails when the core's DNS or its exit does not work.
	ExitIP(ctx context.Context, a numbering.Alloc) (string, error)
}

// Rules puts rules into a running instance.
//
// A personal rule may name any domain, and a domain can resolve to a private address. So
// package rules cannot keep a rule from sending an engineer to the office network or the
// router through their core. The implementation must: private, router, engineer and fake-IP
// destinations are rejected ahead of every company and personal rule, for names too, and
// Apply reads that back with the rest.
type Rules interface {
	// Apply replaces the company and personal rules, reads them back and checks DNS and
	// traffic. After an error the daemon applies the previous set again.
	Apply(ctx context.Context, a numbering.Alloc, s rules.Set) error
	// InForce reads the rules back and reports whether they are exactly these.
	InForce(ctx context.Context, a numbering.Alloc, s rules.Set) (bool, error)
	// ProfileTarget says where the profile's own rules send host: proxy, direct or reject.
	ProfileTarget(ctx context.Context, a numbering.Alloc, host string) (string, error)
}

// Group is a proxy group of an instance and its choice.
type Group struct {
	Name    string   `json:"name"`
	Now     string   `json:"now"`
	Options []string `json:"options"`
}

// Selection is one choice: this node in this group.
type Selection struct {
	Group string `json:"group"`
	Node  string `json:"node"`
}

// Follow reads and copies proxy choices.
//
// Choices survive a restart of the core and a boot, as far as the profile still has them: the
// control instance's are an administrator's, and nobody makes them again.
type Follow interface {
	Groups(ctx context.Context, a numbering.Alloc) ([]Group, error)
	Select(ctx context.Context, a numbering.Alloc, s Selection) error
	// Copy makes the choices of from in to, by group and node name. A group whose node to
	// does not have keeps its last choice and is returned in missing.
	Copy(ctx context.Context, from, to numbering.Alloc) (missing []string, err error)
}

// Set is every part. A nil part is not built yet. Without WiFi the passwords are entered by hand.
type Set struct {
	Instances Instances
	Gate      Gate
	Network   Network
	WiFi      WiFi
	Profiles  Profiles
	Rules     Rules
	Follow    Follow
}

// Missing names the parts this build does not have.
func (s Set) Missing() []string {
	var out []string
	for _, p := range []struct {
		name string
		nil  bool
	}{
		{"instance control", s.Instances == nil}, {"engineer networks", s.Network == nil || s.Gate == nil},
		{"profile import", s.Profiles == nil},
		{"rules", s.Rules == nil}, {"selection follow", s.Follow == nil},
	} {
		if p.nil {
			out = append(out, p.name)
		}
	}
	return out
}
