//go:build !ios_extension && !js

// App links are isolated from the forwarding role. These tests drive the
// dedicated link manager without an operator, provider or live credential.
package sdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"go/build"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A preverified rule whose generator records the exact destination before
// refusing to create a real transport. Cancellation represents withdrawal.
type testAppExitWindow struct {
	ctx          context.Context
	cancel       context.CancelFunc
	targetId     sidecar.Id
	exitClientId sidecar.Id
	sourceId     sidecar.Id
	attempted    chan connect.Id
}

// Observe the one lifetime owned by the app.
func (self *testAppExitWindow) Context() context.Context { return self.ctx }

// A host with a pinned client key needs no lookup.
func (self *testAppExitWindow) Link() (*bridge.BridgeRuleLink, sidecar.Id, sidecar.Id, sidecar.Id) {
	return &bridge.BridgeRuleLink{
		TargetSidecarId: self.targetId.Bytes(), TargetClientId: self.exitClientId.Bytes(),
		TargetIdentityKeySha256: bytes.Repeat([]byte{1}, bridge.SigningKeyHashSize),
		TargetClientPublicKey:   bytes.Repeat([]byte{2}, ed25519.PublicKeySize), Weight: 1,
	}, sidecar.NewId(), sidecar.NewId(), self.sourceId
}

// No contract is possible with the synthetic provider.
func (self *testAppExitWindow) Sign(context.Context, *bridge.WindowDelegation) ([]byte, error) {
	return nil, sidecar.ErrBridgeDelegationRefused
}

// Any unexpected binding lookup refuses the build.
func (self *testAppExitWindow) TargetKey(context.Context, connect.Id, connect.Id) ([]byte, error) {
	return nil, sidecar.ErrBridgeDelegationRefused
}

// Signal the build directly before denying any network work.
func (self *testAppExitWindow) Generator(ctx context.Context, target connect.Id) (connect.MultiClientGenerator, error) {
	select {
	case self.attempted <- target:
	case <-ctx.Done():
	}
	return nil, sidecar.ErrServiceEgressUnavailable
}

// Return the app's slot.
func (self *testAppExitWindow) Close() { self.cancel() }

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

// The private dialer compiles into the two Go app legs alone. Neither
// the tunnel extension nor the page carries the dedicated host.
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

// One app can consume one link and one fixed window. A second caller cannot
// steal it. A changed config shuts the route before any packet goes out.
func TestAppExitMemoryBound(t *testing.T) {
	targetId := sidecar.NewId()
	selector := "sidecar:" + targetId.String()
	var window *testAppExitWindow
	exits := &sidecarModelExits{open: func(ctx context.Context, asked string) (sidecarExitWindow, error) {
		linkCtx, cancel := context.WithCancel(ctx)
		window = &testAppExitWindow{ctx: linkCtx, cancel: cancel, targetId: targetId, exitClientId: sidecar.NewId(), sourceId: sidecar.NewId(), attempted: make(chan connect.Id, 1)}
		return window, nil
	}}
	wrong := "sidecar:" + sidecar.NewId().String()
	if _, err := exits.OpenExit(t.Context(), wrong, nil); !errors.Is(err, sidecar.ErrServiceEgressUnavailable) || window.ctx.Err() == nil {
		t.Fatalf("mismatched selector: %v", err)
	}
	link, err := exits.OpenExit(t.Context(), selector, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	select {
	case attempted := <-window.attempted:
		if sidecar.Id(attempted) != window.exitClientId {
			t.Fatal("the link chose a different provider")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the link did not reach its generator")
	}
	id, _, known, changed := link.Exit()
	if id != window.exitClientId || !known || link.Source() != connect.SourceId(connect.Id(window.sourceId)) || link.ProvideMode() != protocol.ProvideMode_Network {
		t.Fatal("the app did not open exactly the approved link")
	}
	if _, err := exits.OpenExit(t.Context(), selector, nil); !errors.Is(err, sidecar.ErrServiceEgressUnavailable) {
		t.Fatal("a second link opened")
	}
	window.cancel()
	<-changed
	if id, _, known, _ := link.Exit(); id != (sidecar.Id{}) || !known || link.SendPacket(link.Source(), link.ProvideMode(), nil, 0) {
		t.Fatal("the revoked link still accepts traffic")
	}
	link.Close()
	link.Close()
	next, err := exits.OpenExit(t.Context(), selector, nil)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

// A dedicated network exit cannot dial locally, take a share, or grow its
// fixed provider window. Direct and automatic calls use separate sessions.
func TestAppExitNoLocalFallback(t *testing.T) {
	host := &sidecarExitHost{settings: sidecardevice.MobileBridgeSettings()}
	settings, err := host.linkSettings()
	if err != nil {
		t.Fatal(err)
	}
	if err := sidecardevice.CheckBridgeLinkMultiClientSettings(settings, false); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.LocalDialContextSettings.DialContext(t.Context(), "tcp", "192.0.2.17:443"); !errors.Is(err, sidecar.ErrServiceEgressUnavailable) {
		t.Fatalf("local fallback: %v", err)
	}
	if _, err := host.NewBridgeLink(t.Context(), connect.NewId(), connect.NewId(), []netip.Prefix{}, nil); !errors.Is(err, sidecar.ErrServiceEgressUnavailable) {
		t.Fatalf("share: %v", err)
	}
}
