package api

import (
	"testing"

	"github.com/txehq/OpenClash/office/internal/config"
)

// A note keeps nothing from being used.
func TestPreflightNotes(t *testing.T) {
	note, stop := config.Problem{Code: "connections", Note: true}, config.Problem{Code: "clash"}
	for _, c := range []struct {
		p    []config.Problem
		want bool
	}{{nil, true}, {[]config.Problem{note}, true}, {[]config.Problem{note, stop}, false}} {
		if got := Preflight(c.p).(map[string]any)["ok"]; got != c.want {
			t.Errorf("%+v: ok %v", c.p, got)
		}
	}
}
