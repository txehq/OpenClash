//go:build linux

package router

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/uci"
)

// fw4 drops what no zone accepts, and nothing in another table can change that. So three rules in
// its own table accept what table oc_office has passed, which they know by its mark. They are
// files as well, so that every reload of fw4 makes them again in the same step as the rest. The
// running fw4 is changed rule by rule and never reloaded: that would take the proxy from the
// clients of every other instance for a while.

const fw4Comment = "oc-office: passed by table inet oc_office"

// fw4File sorts behind the files of others, so the rules stand right before fw4's own first one.
const fw4File = "zz-oc-office.nft"

// fw4Chain is a chain of fw4 with our rules and the comment of the rule they stand before.
type fw4Chain struct {
	name, before string
	rules        []string
}

func fw4Chains(pass uint32) []fw4Chain {
	rule := func(match string) string {
		return fmt.Sprintf(`%s "%s*" meta mark %#08x accept comment "%s"`, match, ifacePrefix, pass, fw4Comment)
	}
	return []fw4Chain{
		{"input", "!fw4: Handle inbound flows", []string{rule("iifname")}},
		{"forward", "!fw4: Handle forwarded flows", []string{rule("iifname"), rule("oifname")}},
	}
}

func (c fw4Chain) file(dir string) string { return filepath.Join(dir, c.name, fw4File) }
func (c fw4Chain) text() string           { return strings.Join(c.rules, "\n") + "\n" }

// fw4Refusal says why the rules cannot be in this firewall, or nothing.
func (n *Network) fw4Refusal() error {
	sections, err := uci.Load(filepath.Join(n.ConfigDir, "firewall"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, s := range sections {
		if s.Type == "defaults" && off(s.Get("auto_includes", "1")) {
			return &backend.Error{Message: "the firewall is set to ignore the rules of packages (auto_includes is 0 in /etc/config/firewall): the office network needs three of them"}
		}
	}
	return nil
}

// lockFW4 waits for a running start or reload of fw4, which hold the same lock.
func (n *Network) lockFW4(ctx context.Context) (unlock func(), err error) {
	f, err := os.OpenFile(n.FW4Lock, os.O_CREATE|os.O_WRONLY|syscall.O_CLOEXEC, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("the firewall is busy: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

type fw4Rule struct {
	handle  int
	comment string
	text    string
}

// liveFW4 lists a chain of the running fw4; ok is false when fw4 is not loaded.
func (n *Network) liveFW4(ctx context.Context, chain string) (rules []fw4Rule, ok bool, err error) {
	out, err := n.run(ctx, "", "nft", "-a", "-s", "list", "chain", "inet", "fw4", chain)
	if isAbsent(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	for _, l := range strings.Split(string(out), "\n") {
		text, h, found := strings.Cut(strings.TrimSpace(l), " # handle ")
		if !found || strings.HasPrefix(text, "chain ") || strings.HasPrefix(text, "table ") {
			continue
		}
		r := fw4Rule{text: text}
		if _, err := fmt.Sscan(h, &r.handle); err != nil {
			return nil, false, fmt.Errorf("a firewall rule without a number: %s", l)
		}
		if _, c, found := strings.Cut(text, ` comment "`); found {
			r.comment = strings.TrimSuffix(c, `"`)
		}
		rules = append(rules, r)
	}
	return rules, true, nil
}

// oursIn picks our rules from a chain, whatever mark an older setting gave them.
func oursIn(rules []fw4Rule) (out []fw4Rule) {
	for _, r := range rules {
		if r.comment == fw4Comment {
			out = append(out, r)
		}
	}
	return out
}

func sameRules(live []fw4Rule, want []string) bool {
	if len(live) != len(want) {
		return false
	}
	for i := range live {
		if live[i].text != want[i] {
			return false
		}
	}
	return true
}

// fw4Live is a chain of the running fw4.
type fw4Live struct {
	rules  []fw4Rule
	loaded bool
}

// dirMark is a file in the directories for includes that were not there before. fw4 reads *.nft only.
const dirMark = ".made-by-openclash-office"

// openFW4 puts the rules into the files and the running firewall.
func (n *Network) openFW4(ctx context.Context, pass uint32) error {
	unlock, err := n.lockFW4(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, c := range fw4Chains(pass) {
		for _, dir := range []string{n.FW4Dir, filepath.Join(n.FW4Dir, c.name)} {
			if err := os.Mkdir(dir, 0o755); err == nil {
				if err := os.WriteFile(filepath.Join(dir, dirMark), nil, 0o644); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		if err := writeFile(c.file(n.FW4Dir), c.text()); err != nil {
			return err
		}
		rules, loaded, err := n.liveFW4(ctx, c.name)
		if err != nil {
			return err
		}
		if !loaded || sameRules(oursIn(rules), c.rules) {
			continue
		}
		var script strings.Builder
		for _, r := range oursIn(rules) {
			fmt.Fprintf(&script, "delete rule inet fw4 %s handle %d\n", c.name, r.handle)
		}
		at := ""
		for _, r := range rules {
			if r.comment == c.before {
				at = fmt.Sprintf(" position %d", r.handle)
			}
		}
		if at == "" {
			return &backend.Error{Message: "the firewall has no rule \"" + c.before + "\": this version of firewall4 is not known to the office network"}
		}
		for _, r := range c.rules {
			fmt.Fprintf(&script, "insert rule inet fw4 %s%s %s\n", c.name, at, r)
		}
		if _, err := n.run(ctx, script.String(), "nft", "-f", "-"); err != nil {
			return err
		}
	}
	return nil
}

// fw4Right reports whether the files and the running firewall have exactly our rules.
func (n *Network) fw4Right(live map[string]fw4Live, pass uint32) bool {
	for _, c := range fw4Chains(pass) {
		if b, err := os.ReadFile(c.file(n.FW4Dir)); err != nil || string(b) != c.text() {
			return false
		}
		if l := live[c.name]; l.loaded && !sameRules(oursIn(l.rules), c.rules) {
			return false
		}
	}
	return true
}

// removeMarkedDir removes an empty directory that openFW4 made.
func removeMarkedDir(dir string) {
	left, err := os.ReadDir(dir)
	if err == nil && len(left) == 1 && left[0].Name() == dirMark {
		_ = os.Remove(filepath.Join(dir, dirMark))
		_ = os.Remove(dir)
	}
}

// closeFW4 takes out our rules, and nothing else.
func (n *Network) closeFW4(ctx context.Context) error {
	unlock, err := n.lockFW4(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, c := range fw4Chains(0) {
		if b, err := os.ReadFile(c.file(n.FW4Dir)); err == nil && strings.Contains(string(b), fw4Comment) {
			if err := os.Remove(c.file(n.FW4Dir)); err != nil {
				return err
			}
		}
		removeMarkedDir(filepath.Join(n.FW4Dir, c.name))
		rules, _, err := n.liveFW4(ctx, c.name)
		if err != nil {
			return err
		}
		var script strings.Builder
		for _, r := range oursIn(rules) {
			fmt.Fprintf(&script, "delete rule inet fw4 %s handle %d\n", c.name, r.handle)
		}
		if script.Len() == 0 {
			continue
		}
		if _, err := n.run(ctx, script.String(), "nft", "-f", "-"); err != nil {
			return err
		}
	}
	removeMarkedDir(n.FW4Dir)
	return nil
}
