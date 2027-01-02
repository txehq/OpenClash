package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	for _, c := range []struct{ table, each, all, wantEach, wantAll int }{
		{65536, 0, 0, 2048, 32768}, {262144, 0, 0, 8192, 131072}, {16384, 0, 0, 512, 8192}, {1 << 20, 0, 0, 32768, 1 << 19},
		{65536, 3000, 20000, 3000, 20000}, {65536, 0, 65536, 3072, 49152}, // a quarter stays free, whatever is set
	} {
		l := Config{MaxConnections: c.each, MaxConnectionsAll: c.all}.Limits(c.table)
		if l.Each != c.wantEach || l.All != c.wantAll {
			t.Errorf("%+v: %+v", c, l)
		}
		if l.Open()+l.Short()+l.Spare() > l.All || l.Core() <= 2*l.Each || c.each == 0 && l.Each+l.Core() > l.Open()/2 {
			t.Errorf("%+v: the parts are %d %d %d, a core has %d", c, l.Open(), l.Short(), l.Spare(), l.Core())
		}
	}
}

func TestBurst(t *testing.T) {
	for each, want := range map[int]int{512: 256, 2048: 1024, 8192: 1024} {
		if l := (Limits{Each: each}); l.Burst() != want || l.CoreBurst() != want*9/4 {
			t.Errorf("%d: %d %d", each, l.Burst(), l.CoreBurst())
		}
	}
}

func TestNotes(t *testing.T) {
	for _, c := range []struct {
		table, engineers, all int
		want                  []string // in the one note; none: no note
	}{
		{0, 31, 0, nil},
		{65536, 31, 0, []string{"about 14 engineers", "max_engineers is 31", "about 57 new", "nf_conntrack_max to 262144, which takes up to 101 MiB"}},
		{65536, 14, 0, nil},
		{262144, 31, 0, nil},
		{262144, 57, 0, nil},
		{262144, 58, 0, []string{"about 57 engineers", "about 229 new", "nf_conntrack_max to 524288,"}},
		{262144, 254, 0, []string{"nf_conntrack_max to 2097152,"}},
		{262144, 31, 20000, []string{"about 8 engineers", "can leave max_connections_all at 0"}},
		{65536, 31, 20000, []string{"to 262144, which takes up to 101 MiB of memory, and leave max_connections_all at 0"}},
	} {
		got := Config{MaxEngineers: c.engineers, MaxConnectionsAll: c.all}.Notes(c.table)
		if len(got) != min(len(c.want), 1) {
			t.Errorf("%+v: %+v", c, got)
			continue
		}
		for _, w := range c.want {
			if !got[0].Note || got[0].Field != "max_engineers" || !strings.Contains(got[0].Message, w) {
				t.Errorf("%+v: no %q in %+v", c, w, got[0])
			}
		}
	}
}

func TestConnectionSettings(t *testing.T) {
	f := filepath.Join(t.TempDir(), "oc-office")
	if err := os.WriteFile(f, []byte("config office\n\toption max_connections '1500'\n\toption max_connections_all 'many'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, p, err := Load(f)
	if err != nil || c.MaxConnections != 1500 || c.MaxConnectionsAll != 0 || len(p) != 1 || p[0].Field != "max_connections_all" {
		t.Errorf("%+v %+v %v", c, p, err)
	}
}
