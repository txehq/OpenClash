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
	c := Default()
	for table, want := range map[int]int{0: 0, 65536: 0, 16384: 1} {
		if got := c.Notes(table); len(got) != want || want > 0 && (!got[0].Note || !strings.Contains(got[0].Message, "62000")) {
			t.Errorf("%d: %+v", table, got)
		}
	}
	if c.MaxEngineers = 254; len(c.Notes(65536)) != 1 {
		t.Error("254 engineers, and no word about the stock table")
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
