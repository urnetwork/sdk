//go:build !ios_extension && !js

// Admission and target-platform checks for the in-process app installer.
package sdk

import (
	"errors"
	"go/build"
	"testing"

	"github.com/urnetwork/sidecar"
)

// One local app, neither forwarding nor a daemon, mounts its own exit
// dialer. Before enrollment there is no verified config to authorize a link.
func TestAppExitDialerInAppProcessOnly(t *testing.T) {
	app := newTestSidecarWorld(t).open(t)
	if _, err := app.local.SidecarEgress(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.local.OpenModelExit(t.Context(), "sidecar:"+sidecar.NewId().String()); !errors.Is(err, sidecar.ErrServiceEgressUnavailable) {
		t.Fatalf("unenrolled app opened an exit: %v", err)
	}
}

// The private dialer compiles into the two Go app legs alone. The
// Worker has its own installer. The tunnel extension has none.
func TestAppExitNotInVpnComponent(t *testing.T) {
	for _, leg := range []struct {
		goos string
		tags []string
		want bool
	}{
		{goos: "android", want: true}, {goos: "ios", want: true}, {goos: "ios", tags: []string{"ios_extension"}}, {goos: "js"},
	} {
		target := build.Default
		target.GOOS = leg.goos
		target.BuildTags = leg.tags
		included, err := target.MatchFile(".", "sidecar_model_exits.go")
		if err != nil || included != leg.want {
			t.Fatalf("included on %+v: %t, %v", leg, included, err)
		}
	}
}
