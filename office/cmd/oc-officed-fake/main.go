//go:build linux

// oc-officed-fake is oc-officed on a pretend router, for developing and testing the pages,
// the portal and the package. It is not in the package. It takes oc-officed's flags;
// OC_FAKE_WORLD names the file the pretend router is kept in (see package fake), and
// OC_FAKE_LIVE=1 makes the clash checks read this machine instead of nothing.
package main

import (
	"fmt"
	"os"

	"github.com/txehq/OpenClash/office/internal/backend/fake"
	"github.com/txehq/OpenClash/office/internal/daemon"
	"github.com/txehq/OpenClash/office/internal/live"
)

func main() {
	fmt.Fprintln(os.Stderr, "FAKE: nothing here touches a router")
	router := fake.New(os.Getenv("OC_FAKE_WORLD"))
	router.AddControl()
	var reader live.Reader = &live.Static{}
	if os.Getenv("OC_FAKE_LIVE") == "1" {
		reader = live.NewRouter()
	}
	os.Exit(daemon.Main(router.Backends(), reader))
}
