//go:build !ios_extension && !js

// The app role's lifecycle on the local core and on the remote desktop daemon (§18.4, AN-3, AN-45, QD-1705).

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The SDK app host supplies its class's optional foreground policy to the core at construction.
type sdkSidecarLifecycleHost struct {
	*sdkSidecarHost
	foreground sidecar.SidecarForegroundSettings
}

// The policy stays fixed for the life of this Sidecar.
func (self *sdkSidecarLifecycleHost) SidecarForegroundSettings() sidecar.SidecarForegroundSettings {
	return self.foreground
}

// Foreground-only hosts refresh their child in its generation. A refresher on the app's longer-lived SDK session
// would keep issuing requests after the generation has ended.
func (self *sdkSidecarLifecycleHost) TokenSource() sidecar.SidecarTokenSource {
	if self.foreground.ForegroundOnly {
		return nil
	}
	return self.sdkSidecarHost.TokenSource()
}

// Takes the native call's grant before its worker starts. The worker uses its normal Mail call timeout.
func sidecarMailFillAnswer[T any](mail *SidecarMail, call func(context.Context) T, callback connect.ApiCallback[T]) {
	if backend, ok := mail.backend.(*sidecarMailCoreBackend); ok && backend.client != nil {
		withFill := backend.client.CaptureForegroundFillRead()
		sidecarMailAnswer(mail, func(ctx context.Context) T { return call(withFill(ctx)) }, callback)
		return
	}
	sidecarMailAnswer(mail, call, callback)
}

// Reports the app's foreground. On a phone, leaving starts its picker grace and then pauses the role at an item
// boundary. Returning resumes it with the open keychain. A desktop's daemon keeps running independently of its UI.
func (self *Sidecar) SetForeground(on bool) {
	trace(func() {
		local, remote := self.backends()
		if local == nil {
			self.callForeground(self.ctx, remote, sidecar.DaemonMethodSidecarForeground,
				&sidecar.SidecarForegroundParams{On: &on}, true, nil)
			return
		}
		if self.hostClass == nil || !self.hostClass.foregroundOnly {
			return
		}
		self.foregroundLock.Lock()
		defer self.foregroundLock.Unlock()
		self.foregroundReported = true
		self.foreground = on
		if on {
			local.SetForeground(true)
		}
		if self.searchHost != nil {
			self.searchHost.reportForeground(on, true, local.SetSearchForeground)
		} else {
			local.SetSearchForeground(on)
		}
		if self.foregroundHarness != nil {
			self.foregroundHarness.setForeground(on, true)
		}
		self.openTunings().setForeground(on)
		if !on {
			local.SetForeground(false)
		}
	})
}

// Whether the role has stopped admitting work. An admitted item may still be finishing, and the keychain can still
// be open. An unavailable remote answer or a closed handle reads paused.
func (self *Sidecar) GetPaused() bool {
	paused, err := traceWithReturn(func() bool {
		local, remote := self.backends()
		if local != nil {
			return local.ForegroundPaused()
		}
		var reply sidecar.SidecarForegroundReply
		err := self.callForeground(self.ctx, remote, sidecar.DaemonMethodSidecarPaused,
			&sidecar.SidecarForegroundParams{}, false, &reply)
		return err != nil || reply.Paused == nil || *reply.Paused
	})
	return paused || err != nil
}

// Opens one OS-granted background_sync, wake, fill or picker window. The callback is answered once, at the end
// of its grant or when its budget expires. On a continuous host a valid window answers immediately.
// A cold fill uses InitiallyPaused and the mail component. Wait within the grant for GetMail to attach.
// GetVaultEntries, Book.Entry and Book.Codes wait for the verified mailbox within that same grant.
// Close the fill handle when finished.
func (self *Sidecar) RunWindow(kind string, budgetMillis int64, callback SidecarResultCallback) {
	local, remote := self.backends()
	if local == nil {
		sidecarSearchAnswer(func() *SidecarResult {
			params := &sidecar.SidecarForegroundParams{Kind: kind, BudgetMillis: budgetMillis}
			err := self.callForeground(self.ctx, remote, sidecar.DaemonMethodSidecarRunWindow, params, true, nil)
			return sidecarResultOf("", err)
		}, callback)
		return
	}
	// Publish the grant before returning so a host can start the inline work of the OS request.
	done, release, err := local.OpenForegroundWindow(kind, budgetMillis)
	sidecarSearchAnswer(func() *SidecarResult {
		if release != nil {
			defer release()
			select {
			case <-done:
			case <-self.ctx.Done():
			}
		}
		return sidecarResultOf("", err)
	}, callback)
}

// Sends a lifecycle call on the same authenticated network the handle follows, with confirmation for a report or
// grant. A new handle reads status first, and a read across a network change is discarded.
func (self *Sidecar) callForeground(ctx context.Context, remote sidecarBackend, method string, params *sidecar.SidecarForegroundParams, confirmed bool, result any) error {
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		return sidecar.ErrSidecarClosed
	}
	network, revision := backend.enrollmentSelection()
	if network == "" {
		if err := backend.refresh(ctx); err != nil {
			return err
		}
		network, revision = backend.enrollmentSelection()
		if network == "" {
			return errors.New("no sidecar network is selected")
		}
	}
	params.Network = network
	if err := backend.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	if currentNetwork, currentRevision := backend.enrollmentSelection(); currentNetwork != network || currentRevision != revision {
		return errors.New("the sidecar network changed during its foreground call")
	}
	return nil
}
