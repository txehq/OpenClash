//go:build linux

// oc-officed is the root daemon of the office network and the only writer of its state.
package main

import (
	"os"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/daemon"
	"github.com/txehq/OpenClash/office/internal/live"
)

// parts are the implementations this version has. There are none yet: the daemon answers,
// checks the numbering and refuses to set anyone up. It never pretends; the fakes are in
// oc-officed-fake, which is not in the package.
var parts backend.Set

func main() { os.Exit(daemon.Main(parts, live.NewRouter())) }
