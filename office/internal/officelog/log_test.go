package officelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNinetyDays(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "log.jsonl")
	l := Open(path, func() time.Time { return now })
	add := func(who, key string) {
		t.Helper()
		if err := l.Append(Entry{Who: who, By: "root", Action: "stop", Result: "done", Key: key}); err != nil {
			t.Fatal(err)
		}
	}
	add("old", "1")
	now = now.Add(Keep - time.Hour)
	add("new", "2")
	add("new", "2") // the same operation after a crash
	if got, err := l.List(); err != nil || len(got) != 2 || got[0].Who != "new" {
		t.Fatalf("%+v %v", got, err)
	}
	now = now.Add(2 * time.Hour)
	if got, _ := l.List(); len(got) != 1 {
		t.Errorf("after 90 days: %+v", got)
	}
	if err := l.Prune(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "old") || !strings.Contains(string(b), "new") {
		t.Errorf("the file after pruning: %s %v", b, err)
	}
}
