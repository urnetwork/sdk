//go:build !ios_extension && !sidecar_http && (!js || (wasm && sidecar_page))

// Native and full Worker calls share the core's selected exit.
// A named exit gets a dedicated network link. No packets go through the
// forwarding host and the window has no local fallback (§30.8).
package modelexit

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The verified choice and generation held by the core until the window ends.
type sidecarExitWindow interface {
	Context() context.Context
	Link() (*bridge.BridgeRuleLink, sidecar.Id, sidecar.Id, sidecar.Id)
	Sign(context.Context, *bridge.WindowDelegation) ([]byte, error)
	TargetKey(context.Context, connect.Id, connect.Id) ([]byte, error)
	Generator(context.Context, connect.Id) (connect.MultiClientGenerator, error)
	Close()
}

// Only one dedicated model link per app core, including one opening or
// closing. Contenders retry their own choice within the model's wait.
type sidecarModelExits struct {
	local *sidecar.Sidecar
	open  func(context.Context, string) (sidecarExitWindow, error)
	busy  atomic.Bool
}

// Install on an in-process backend or the full page Worker. Removing an old dialer cannot
// remove a replacement. The core itself joins its sessions at shutdown.
func Install(ctx context.Context, local *sidecar.Sidecar) error {
	exits := &sidecarModelExits{local: local, open: func(ctx context.Context, selector string) (sidecarExitWindow, error) {
		return local.OpenModelExit(ctx, selector)
	}}
	remove, err := local.InstallSidecarEgressExitDialer(exits)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, remove)
	return nil
}

// Open only the one exit named in the verified compile. Closing the link
// gives its slot back after the last build and the config subscription end.
func (self *sidecarModelExits) OpenExit(ctx context.Context, selector string, receive connect.ReceivePacketFunction) (sidecar.SidecarEgressLink, error) {
	if ctx.Err() != nil || !self.busy.CompareAndSwap(false, true) {
		return nil, sidecar.ErrServiceEgressUnavailable
	}
	window, err := self.open(ctx, selector)
	if err != nil {
		self.busy.Store(false)
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			window.Close()
			self.busy.Store(false)
		}
	}()
	rule, networkId, subjectId, clientId := window.Link()
	target, ok := sidecardevice.BridgeComputeExitTarget(rule)
	if !ok || networkId == (sidecar.Id{}) || subjectId == (sidecar.Id{}) || clientId == (sidecar.Id{}) ||
		selector != "sidecar:"+sidecar.Id(target.SidecarId).String() || window.Context().Err() != nil {
		return nil, sidecar.ErrServiceEgressUnavailable
	}
	settings := sidecardevice.MobileBridgeSettings()
	settings.LinkSign = window.Sign
	settings.LinkTargetKey = window.TargetKey
	host := &sidecarExitHost{window: window, receive: receive, settings: settings}
	dedicated, err := sidecardevice.NewBridgeDedicatedLink(window.Context(), host, settings, networkId.Bytes(), subjectId.Bytes(), target)
	if err != nil {
		return nil, err
	}
	ready = true
	return &sidecarModelLink{window: window, dedicated: dedicated, source: connect.SourceId(connect.Id(clientId)), release: func() { self.busy.Store(false) }}, nil
}

// The chosen exit's addresses must be excluded before sending traffic.
func (self *sidecarModelExits) ExitAddresses(ctx context.Context, link sidecar.SidecarEgressLink) ([]netip.Addr, bool) {
	return self.local.SidecarEgressExitAddresses(ctx, link)
}

// A window's private host, isolated from the device's routes and tun.
type sidecarExitHost struct {
	window   sidecarExitWindow
	receive  connect.ReceivePacketFunction
	settings *sidecardevice.BridgeSettings
}

// No policy override may route the link's traffic through the local stack.
func (self *sidecarExitHost) linkSettings() (*connect.MultiClientSettings, error) {
	settings := sidecardevice.BridgeLinkMultiClientSettings(self.settings)
	if err := sidecardevice.CheckBridgeLinkMultiClientSettings(settings, false); err != nil {
		return nil, err
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, sidecar.ErrServiceEgressUnavailable
	}}
	return settings, nil
}

// Only a same-network exit, with delegation and target-key checks on every contract.
func (self *sidecarExitHost) NewBridgeLink(ctx context.Context, target, subject connect.Id, shareAliases []netip.Prefix,
	sign func(connect.Id, []byte, time.Time) ([]byte, error)) (connect.UserNatClient, error) {
	if shareAliases != nil {
		return nil, sidecar.ErrServiceEgressUnavailable
	}
	settings, err := self.linkSettings()
	if err != nil {
		return nil, err
	}
	generator, err := self.window.Generator(ctx, target)
	if err != nil {
		return nil, err
	}
	return connect.NewRemoteUserNatMultiClient(ctx, sidecardevice.NewBridgeLinkGenerator(ctx, generator, sign), self.receive, protocol.ProvideMode_Network, settings), nil
}

// The window and its one link have the same lifetime. Only Close releases
// admission, even if the generation has already ended.
type sidecarModelLink struct {
	window    sidecarExitWindow
	dedicated *sidecardevice.BridgeDedicatedLink
	source    connect.TransferPath
	release   func()
	closeOnce sync.Once
}

// Packets name the core's own current client.
func (self *sidecarModelLink) Source() connect.TransferPath { return self.source }

// Only contracts with this network's exit carry the window.
func (self *sidecarModelLink) ProvideMode() protocol.ProvideMode { return protocol.ProvideMode_Network }

// Takes the packet on success only. Refuse before a build, after a
// withdrawal, or if the caller changed the source or contract mode.
func (self *sidecarModelLink) SendPacket(source connect.TransferPath, mode protocol.ProvideMode, packet []byte, timeout time.Duration) bool {
	if self.window.Context().Err() != nil || source != self.source || mode != self.ProvideMode() {
		return false
	}
	client := self.dedicated.Client()
	return client != nil && client.SendPacket(source, mode, packet, timeout)
}

// The target is fixed from admission and withdrawn as soon as authority ends.
func (self *sidecarModelLink) Exit() (sidecar.Id, string, bool, <-chan struct{}) {
	ctx := self.window.Context()
	changed := ctx.Done()
	if ctx.Err() != nil {
		return sidecar.Id{}, "", true, nil
	}
	return sidecar.Id(self.dedicated.Target().ClientId), "", true, changed
}

// Join any in-progress client build before another window can open.
func (self *sidecarModelLink) Close() {
	self.closeOnce.Do(func() {
		self.window.Close()
		self.dedicated.Close()
		self.release()
	})
}
