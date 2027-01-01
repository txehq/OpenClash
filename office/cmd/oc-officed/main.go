//go:build linux

// oc-officed is the root daemon of the office network and the only writer of its state.
package main

import (
	"os"

	"github.com/txehq/OpenClash/office/internal/backend"
	"github.com/txehq/OpenClash/office/internal/backend/router"
	"github.com/txehq/OpenClash/office/internal/daemon"
	"github.com/txehq/OpenClash/office/internal/live"
)

func main() {
	// Gate and Network are real. The other parts are not built yet: the daemon answers, checks
	// the numbering and refuses to set anyone up. It never pretends; the fakes are in
	// oc-officed-fake, which is not in the package.
	network, gate := router.New()
	os.Exit(daemon.Main(backend.Set{Gate: gate, Network: network}, live.NewRouter()))
}
