package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "office")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Errorf("a second writer: %v", err)
	}
	if err := s.Update(func(st *State) error {
		st.Engineers["a"] = &Engineer{ID: "a", Subscription: "https://x.example/SECRET"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	no := errors.New("no")
	if err := s.Update(func(st *State) error { delete(st.Engineers, "a"); return no }); err != no || s.Get().Engineers["a"] == nil {
		t.Errorf("a refused change was kept: %v", err)
	}
	for path, mode := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "rules"): 0o700, filepath.Join(dir, "state.json"): 0o600} {
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", path, i.Mode(), err)
		}
	}
	s.Close()
	s, err = Open(dir)
	if err != nil || s.Get().Engineers["a"].Subscription.Reveal() != "https://x.example/SECRET" {
		t.Fatalf("read again: %v", err)
	}
	s.Close()

	// a damaged file is never taken for an empty one, and is not quoted
	file := filepath.Join(dir, "state.json")
	for _, text := range []string{`{"version":1,"engineers":{"a":{"subscription":"SECRET`, `{"version":2}`, ``} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: %v", text, err)
		}
		if b, _ := os.ReadFile(file); string(b) != text {
			t.Error("the damaged file was changed")
		}
	}
}
