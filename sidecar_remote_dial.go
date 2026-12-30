//go:build !ios_extension && !js && (!ios || macos) && !android

// The remote backend's control session on a desktop (§5.8): the root's DaemonClient on the instance's socket or pipe,
// or on the socket in a sandboxed app's app-group container, in control mode at this build's version. The daemon
// checks the peer's uid and refuses another version; nothing here spawns one (R-SDK-9).
//
// The macOS app is a desktop. gomobile runs each of its slices in two configurations and fails the bind if either
// fails: the binding step type-checks with GOOS=ios and the macos tag, and the archive the slice links compiles with
// GOOS=darwin and the bind's tags alone. `|| macos` puts this file in both, as the root's daemon client is, so the
// macOS app's NewSidecarRemote reaches ur daemon from the one xcframework (§18.4, §18.5, §18.10's tags; owner
// decisions 493, 554).

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/urnetwork/sidecar"
)

// The path of the control socket settings name: DaemonSocketDir's socket for the instance, else §5.9's.
func sidecarDaemonSocketPath(settings *SidecarSettings) (string, error) {
	if settings.DaemonSocketDir != "" {
		return filepath.Join(settings.DaemonSocketDir, sidecar.DaemonAppGroupSocketName(settings.Instance)), nil
	}
	return sidecar.DaemonSocketPath(settings.Instance)
}

// A dial of the control socket settings name.
func sidecarDaemonControlDial(settings *SidecarSettings) (sidecarControlDial, error) {
	socketPath, err := sidecarDaemonSocketPath(settings)
	if err != nil {
		return nil, err
	}
	return sidecarDaemonSocketDial(socketPath, sidecar.Version), nil
}

// A dial of the daemon at socketPath, in control mode at version.
func sidecarDaemonSocketDial(socketPath string, version string) sidecarControlDial {
	return func(ctx context.Context) (sidecarControlChannel, error) {
		hello := &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl, Version: version, Pid: int64(os.Getpid())}
		client, err := sidecar.DialDaemon(ctx, socketPath, hello)
		if err != nil {
			return nil, err
		}
		return &sidecarDaemonChannel{client: client}, nil
	}
}

// A control session on the root's DaemonClient.
type sidecarDaemonChannel struct {
	client    *sidecar.DaemonClient
	closeOnce sync.Once
}

// See sidecarControlChannel. The daemon's refusal crosses as a *sidecarControlError.
func (self *sidecarDaemonChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.callNotified(ctx, method, params, confirmed, result, nil)
}

// See sidecarNotifiedChannel. A nil notified drops what comes before the answer.
func (self *sidecarDaemonChannel) callNotified(ctx context.Context, method string, params any, confirmed bool, result any, notified func(method string, params json.RawMessage)) error {
	if isSidecarQuiet(ctx) {
		ctx = sidecar.WithDaemonQuiet(ctx)
	}
	err := self.client.CallNotified(ctx, method, params, confirmed, result, notified)
	var refusal *sidecar.DaemonRpcError
	if errors.As(err, &refusal) {
		return newSidecarControlError(refusal)
	}
	return err
}

func newSidecarControlError(refusal *sidecar.DaemonRpcError) *sidecarControlError {
	err := &sidecarControlError{Code: refusal.Code, Message: refusal.Message}
	if refusal.Data != nil {
		err.Reason, err.DisclosureId, err.Start = refusal.Data.Reason, refusal.Data.Disclosure, refusal.Data.Start
		err.Limit = refusal.Data.Limit
		if refusal.Data.ProgramRun != nil {
			err.ProgramRun = refusal.Data.ProgramRun
		}
		if refusal.Data.TemplateRepository != nil {
			err.TemplateRepository = refusal.Data.TemplateRepository
		}
		if refusal.Data.SessionUnchecked != nil {
			err.SessionUnchecked = refusal.Data.SessionUnchecked
		}
		if refusal.Data.HolderId != nil {
			err.HolderId = refusal.Data.HolderId.String()
		}
	}
	return err
}

// See sidecarControlChannel.
func (self *sidecarDaemonChannel) close() {
	self.closeOnce.Do(func() {
		self.client.Close()
	})
}
