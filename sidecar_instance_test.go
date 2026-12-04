//go:build !ios_extension && !js

// Network instances keep the same names as already-installed apps and cannot be selected by a mobile environment.

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarInstanceForNetworkUsesExistingDirectoryName(t *testing.T) {
	networkId, err := ParseId("12ABCDEF-2ABC-3ABC-4ABC-123456789ABC")
	if err != nil {
		t.Fatal(err)
	}
	const expected = "12abcdef2abc3abc4abc123456789abc"
	for _, id := range []*Id{networkId, newId(networkId.id)} {
		if name := SidecarInstanceForNetwork(id); name != expected {
			t.Fatalf("got %q instead of %q", name, expected)
		}
		if name, err := sidecar.SidecarInstanceName(SidecarInstanceForNetwork(id)); err != nil || name != expected {
			t.Fatalf("the core refused the SDK's network instance: %v", err)
		}
	}
	if SidecarInstanceForNetwork(NewId()) == expected || SidecarInstanceForNetwork(nil) != "" {
		t.Fatal("different or absent networks named this network's instance")
	}
}

func TestLocalMobileSidecarRequiresAnExplicitInstance(t *testing.T) {
	t.Setenv("UR_INSTANCE", "from-environment")
	world := newTestSidecarWorld(t)
	for _, class := range []string{SidecarHostClassIos, SidecarHostClassAndroid} {
		settings := &SidecarSettings{StateDir: world.stateDir, HostClass: class}
		local, err := NewSidecarLocal(world.space, world.keyStore, nil, settings)
		if local != nil || err == nil || !strings.Contains(err.Error(), "explicit instance name") {
			t.Fatalf("%s: an empty instance read the environment: %v", class, err)
		}
		settings.Instance = SidecarInstanceForNetwork(NewId())
		local = world.openWith(t, settings, &sidecarLocalOptions{})
		if local.settings.Instance != settings.Instance {
			t.Fatalf("%s: the SDK did not use the explicit instance", class)
		}
		world.close(t, local)
	}
	local := world.openWith(t, &SidecarSettings{HostClass: SidecarHostClassDesktop}, &sidecarLocalOptions{})
	if local.settings.Instance != "from-environment" {
		t.Fatal("the desktop stopped honoring its instance environment")
	}
}
