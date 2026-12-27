//go:build !ios_extension && !js && !ios && !android && !sidecar_http

package sdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The person confirms a publish by its name, the one the core gives an approval's action, so an app says what it is.
func TestSidecarGoAppsCheckNamesAPublish(t *testing.T) {
	name := protocol.SidecarActionKind_name[int32(sidecar.SidecarActionPublish)]
	if strings.ToLower(strings.TrimPrefix(name, "SIDECAR_ACTION_KIND_")) != sidecarActionPublish {
		t.Fatalf("the core names a publish %q", name)
	}
	world := newTestPresenceKeyWorld(t)
	world.add(t)
	if _, err := sidecarGoAppsCheckOf(&Sidecar{presenceSigner: world.signer})([]byte("the bytes of one publish")); err != nil {
		t.Fatal(err)
	}
	if asks := world.host.asked(); !slices.Equal(asks, []string{"add_key", "approve publish"}) {
		t.Errorf("the person was asked for %q", asks)
	}
}
