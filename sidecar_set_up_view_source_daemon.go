//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_set_up_view_source_daemon.go -- the set-up page's core over ur daemon, which a desktop app reaches its device
// by, in its own process or in the person's ur.
//
//   - What the page reads is the daemon's status row, asked for at each look.
//   - The daemon asks the person to unlock the computer before anything starts, so no page of a desktop checks that they
//     are there. With a code it is one unlock for the start and for that code's binding, which so go on one session.
//   - The client that starts the network is made here, on the account's own sign-in, once the daemon said that it needs
//     one. SidecarDaemon pairs the daemon with the app's device again once the network stands (followNetworkStart).

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The core's errors that a refusal of network.start can carry.
var sidecarNetworkStartDaemonErrs = []error{
	sidecar.ErrSidecarNetworkStarted, sidecar.ErrSidecarNetworkStartStore, sidecar.ErrSidecarBindingPending, sidecar.ErrSidecarOtherMember,
	sidecar.ErrSidecarEnrollNotAdminRefused, sidecar.ErrSidecarEnrollEphemeral, sidecar.ErrNetworkStartToken, sidecar.ErrSidecarNoIdentity,
	sidecar.ErrDaemonMethodPersonOnly,
}

const (
	// how often a wait asks the daemon for its status
	sidecarSetUpDaemonPollInterval = time.Second
	// a binding, and the two minutes that the computer's prompt waits for the person
	sidecarSetUpDaemonBindTimeout = sidecarSetUpBindWait + 2*time.Minute + 30*time.Second
)

// The set-up page's calls over remote.
func newSidecarSetUpDaemonSource(owner *Sidecar, app *sidecarSetUpAppHost, remote sidecarBackend) *sidecarSetUpDaemonSource {
	host := &sidecarSetUpDaemonHost{sidecarSetUpAppHost: app, remote: remote, isInApp: IsSidecarInApp}
	return &sidecarSetUpDaemonSource{host: host, sidecarSetUpCoreSource: &sidecarSetUpCoreSource{
		sidecarSetUpHost: host, owner: owner, core: host.core, pollInterval: sidecarSetUpDaemonPollInterval, bindTimeout: sidecarSetUpDaemonBindTimeout,
	}}
}

type sidecarSetUpDaemonSource struct {
	*sidecarSetUpCoreSource
	host *sidecarSetUpDaemonHost
}

// See sidecarSetUpSource. Where no code of this page's is bound, its session ends here.
func (self *sidecarSetUpDaemonSource) awaitStarted(ctx context.Context) (*sidecarSetUpStarted, error) {
	started, err := self.sidecarSetUpCoreSource.awaitStarted(ctx)
	if err != nil || started.other {
		self.host.endSession()
	}
	return started, err
}

type sidecarSetUpDaemonHost struct {
	*sidecarSetUpAppHost
	remote sidecarBackend
	// whether the services are this app's own
	isInApp func() bool

	// the pass under way's own, which runs on one goroutine; nil for none
	session *sidecarRemoteSession
}

// The device as the daemon's status has it now.
func (self *sidecarSetUpDaemonHost) core(ctx context.Context) (sidecarSetUpCore, error) {
	if err := self.remote.refresh(sidecarQuiet(ctx)); err != nil {
		return nil, err
	}
	row, ok := sidecarNetworkRowOf(self.remote)
	if !ok {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	return &sidecarSetUpDaemonCore{host: self, row: row}, nil
}

// See sidecarSetUpHost. A start whose last answer was lost is none that failed: what the daemon says next decides.
func (self *sidecarSetUpDaemonHost) startNetwork(ctx context.Context, keySha256 []byte) error {
	scope, err := sidecarRecoveryScopeOf(self.remote, self.owner.signedInMember)
	if err != nil {
		return err
	}
	self.endSession()
	self.session = newSidecarRemoteSession(self.remote)
	params := &sidecar.DaemonNetworkStartParams{Network: scope.Network, ExpectedMemberId: scope.ExpectedMemberId, RecoveryKeySha256: keySha256}
	reply, err := self.askStart(ctx, params)
	if err == nil && reply.NeedsClient {
		params.ClientJwt, err = self.mintStarter(ctx)
		if err != nil {
			self.endSession()
			return sidecarSetUpAppFailure(err)
		}
		reply, err = self.askStart(ctx, params)
		if sidecarRemoteUnanswered(err) && self.startStands(ctx) {
			err = nil
		}
		if err == nil && reply.NeedsClient {
			err = errSidecarSetUpClientRefused
		}
	}
	if len(keySha256) == 0 || err != nil && !errors.Is(err, sidecar.ErrSidecarNetworkStarted) {
		self.endSession()
	}
	if err == nil {
		// GetNetworkStart is as of the last status, and a page that is opened again now goes on with this start
		_ = self.remote.refresh(sidecarQuiet(ctx))
	}
	return err
}

// The daemon still asks for a client after it was given one.
var errSidecarSetUpClientRefused = &sidecarSetUpFailure{id: SidecarSetUpErrorFailed, err: errors.New("ur didn't take the client that starts the network")}

func (self *sidecarSetUpDaemonHost) askStart(ctx context.Context, params *sidecar.DaemonNetworkStartParams) (*sidecar.DaemonNetworkStartReply, error) {
	reply := &sidecar.DaemonNetworkStartReply{}
	if err := self.session.call(ctx, sidecar.DaemonMethodNetworkStart, params, true, reply); err != nil {
		return reply, sidecarRemoteKnown(err, sidecarNetworkStartDaemonErrs...)
	}
	if reply.RefusalCode != "" {
		return reply, sidecarSetUpUnlockErr(reply.RefusalCode)
	}
	return reply, nil
}

// The error of a refusal's code, which has the reason of an unlock that wasn't given.
func sidecarSetUpUnlockErr(code string) error {
	err := fmt.Errorf("%w: %s", sidecar.ErrSidecarActPresence, code)
	if sidecar.PersonUnlockReason(strings.TrimPrefix(code, sidecar.DaemonRecoveryUnlockPrefix)).Unavailable() {
		return &sidecarSetUpFailure{id: SidecarSetUpErrorNoUnlock, err: err}
	}
	return err
}

// Whether the daemon is starting the network, or has.
func (self *sidecarSetUpDaemonHost) startStands(ctx context.Context) bool {
	if self.remote.refresh(ctx) != nil {
		return false
	}
	row, _ := sidecarNetworkRowOf(self.remote)
	return row.NetworkStart != "" && row.NetworkStart != SidecarNetworkStartAbsent
}

// A client of the account's own, which only the person's sign-in to the account makes.
func (self *sidecarSetUpDaemonHost) mintStarter(ctx context.Context) (string, error) {
	byJwt := self.api.networkCredential()
	if !sidecarAccountSignInOf(byJwt, self.api.GetByJwt()) {
		return "", &sidecarChildMintRefusal{code: SidecarCodeNetworkStartSignIn, message: "this sign-in can't start the network"}
	}
	client, err := mintSidecarClient(ctx, self.api, byJwt, nil, sidecarDeviceNameOf(ctx, self.api), nil)
	if err != nil {
		return "", err
	}
	return client.ByClientJwt, nil
}

func (self *sidecarSetUpDaemonHost) endSession() {
	if self.session != nil {
		self.session.close()
		self.session = nil
	}
}

// The daemon asks the person, and the app's own presence key answers where the log asks for one.
func (self *sidecarSetUpDaemonHost) presenceCheck() sidecar.SidecarPresenceCheck {
	return nil
}

// OpenStorageRestoreViewController's page takes an export back in the app's own services. A person's own ur has a command for
// it.
func (self *sidecarSetUpDaemonHost) restoresExport() bool {
	return self.isInApp()
}

// One status row, read as the page reads a core.
type sidecarSetUpDaemonCore struct {
	host *sidecarSetUpDaemonHost
	row  sidecarControlNetworkStatus
}

// status's word for a person who is known to have no recovery code.
const sidecarControlRecoveryKeyNone = "none"

// status's words for where a network's first record goes.
const (
	sidecarControlStartStoreHosted = "hosted"
	sidecarControlStartStoreOwn    = "own"
)

func (self *sidecarSetUpDaemonCore) recoveryKey() ([]byte, bool) {
	if self.row.RecoveryKeyHash == sidecarControlRecoveryKeyNone {
		return nil, true
	}
	keySha256, err := hex.DecodeString(self.row.RecoveryKeyHash)
	return keySha256, err == nil && len(keySha256) != 0
}

func (self *sidecarSetUpDaemonCore) recoveryKeyWaits() bool {
	return self.row.RecoveryKeyWaiting != ""
}

func (self *sidecarSetUpDaemonCore) recoveryKeyMadeMs() int64 {
	return self.row.RecoveryKeyMadeMs
}

func (self *sidecarSetUpDaemonCore) startStore() (sidecar.StorageMode, bool) {
	switch self.row.NetworkStartStore {
	case sidecarControlStartStoreHosted:
		return sidecar.StorageModeHosted, true
	case sidecarControlStartStoreOwn:
		return sidecar.StorageModeIsland, true
	}
	return "", false
}

func (self *sidecarSetUpDaemonCore) starter() (string, bool) {
	if self.row.NetworkStarter == nil {
		return "", false
	}
	return self.row.NetworkStarter.String(), self.row.SidecarId != nil && !sidecarControlSameId(self.row.NetworkStarter, self.row.SidecarId)
}

func (self *sidecarSetUpDaemonCore) startRefused() bool {
	return self.row.NetworkStartRefused
}

func (self *sidecarSetUpDaemonCore) goesBack() bool {
	return self.row.NetworkStart == SidecarDaemonNetworkStartReturn
}

func (self *sidecarSetUpDaemonCore) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, check sidecar.SidecarPresenceCheck) (*sidecar.RecoveryRotation, error) {
	host := self.host
	scope, err := sidecarRecoveryScopeOf(host.remote, host.owner.signedInMember)
	if err != nil {
		return nil, err
	}
	if host.session == nil {
		host.session = newSidecarRemoteSession(host.remote)
	}
	rotation, err := sidecarBindRecoveryCodeOn(ctx, host.session, scope, code, host.owner.presenceSigner)
	if errors.Is(err, sidecar.ErrRecoveryBindingNotReady) || errors.Is(err, sidecar.ErrSidecarActNoAuthority) {
		// the page asks again in a moment, by the same unlock
		return rotation, err
	}
	host.endSession()
	var refusal *sidecarDeviceRefusalError
	if errors.As(err, &refusal) && strings.HasPrefix(refusal.code, sidecar.DaemonRecoveryUnlockPrefix) {
		return nil, sidecarSetUpUnlockErr(refusal.code)
	}
	return rotation, err
}

func (self *sidecarSetUpDaemonCore) askLog() {
	scope, err := sidecarRecoveryScopeOf(self.host.remote, self.host.owner.signedInMember)
	if err != nil {
		return
	}
	// the page goes on by itself, whatever comes of it
	_ = self.host.remote.call(sidecarQuiet(self.host.owner.ctx), sidecar.DaemonMethodNetworkWaiting,
		&sidecar.DaemonNetworkWaitingParams{DaemonRecoveryScope: *scope, Ask: true}, false, nil)
}
