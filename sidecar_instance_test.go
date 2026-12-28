//go:build !ios_extension && !js

// An app person's instance keeps its name and cannot be selected by a mobile environment.

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarInstanceForMemberNamesOnePersonOfOneNetwork(t *testing.T) {
	networkId, err := ParseId("12ABCDEF-2ABC-3ABC-4ABC-123456789ABC")
	if err != nil {
		t.Fatal(err)
	}
	memberId := NewId()
	name := SidecarInstanceForMember(networkId, memberId)
	if checked, err := sidecar.SidecarInstanceName(name); err != nil || checked != name {
		t.Fatalf("the core refused the SDK's instance %q: %v", name, err)
	}
	if SidecarInstanceForMember(newId(networkId.id), newId(memberId.id)) != name {
		t.Fatal("one person has two instances")
	}
	for _, other := range []string{SidecarInstanceForMember(networkId, NewId()), SidecarInstanceForMember(NewId(), memberId)} {
		if other == name || other == "" {
			t.Fatal("another person or network named this one's instance")
		}
	}
	if SidecarInstanceForMember(nil, memberId) != "" || SidecarInstanceForMember(networkId, nil) != "" {
		t.Fatal("somebody without an id has an instance")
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
		settings.Instance = SidecarInstanceForMember(NewId(), NewId())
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
