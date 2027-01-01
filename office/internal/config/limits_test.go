package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	for _, c := range []struct{ table, each, all, wantEach, wantAll int }{
		{65536, 0, 0, 2048, 32768}, {262144, 0, 0, 4000, 131072}, {16384, 0, 0, 512, 8192},
		{65536, 3000, 20000, 3000, 20000}, {65536, 0, 65536, 3072, 49152}, // a quarter stays free, whatever is set
	} {
		l := Config{MaxConnections: c.each, MaxConnectionsAll: c.all}.Limits(c.table)
		if l.Each != c.wantEach || l.All != c.wantAll {
			t.Errorf("%+v: %+v", c, l)
		}
		if l.Open()+l.Short()+l.Spare() > l.All || l.Core() <= l.Each {
			t.Errorf("%+v: the parts are %d %d %d, a core has %d", c, l.Open(), l.Short(), l.Spare(), l.Core())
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
