//go:build !ios_extension && !js

// NewSidecarRemote (§18.5, D-SDK-2, R-SDK-9): a desktop app's Sidecar, whose core runs in `ur daemon` and is reached
// over §5.8's control mode. The app holds no sidecar key, token or state: every call forwards, and the state and the
// sidecar_id it names are the daemon's (sidecar_backend.go).
//
//	no daemon  the Sidecar reads offline and starts nothing: it embeds no local core and spawns no daemon
//	           (plan-SDK-small-readings #9). It dials again at each status read and each call
//	pairing    EnrollWithDevice: the app's device token mints the child, admin_refused and strict_exp, the app gives
//	           it to the daemon through pair, and the daemon binds generation n+1 under the sidecar_id it has (§5.8).
//	           The daemon never holds the device's token, and the app keeps no copy of the child's. A child the
//	           daemon refused is removed with the device's token; one whose pairing lost its session is left, since
//	           the daemon may have bound it
//	Unlock     refused: the daemon unlocks its own keychain (§5.9), so no pass ever crosses this backend
//	push       refused: the daemon registers no app wake token (sidecar_push.go)
//	events     every kind, from the daemon's events method on a session of their own (QD-821; sidecar_backend.go),
//	           each as the core event it stands for, so a listener gets what the local backend's gets; state also from
//	           the status reads while that long-poll does not answer, each naming its generation
//	forwarding the paired app relays its VPN component's bridge.ForwardingKeys out and the daemon's
//	           bridge.ForwardingHandOff back (§18.6; BRIDGE-M8-06), public halves and the hand-off alone, never a key.
//	           SDK-M8-07's setup run calls these
//	confirm    control mode grants nothing: a call §5.8 signs only on a person's confirmation goes with confirmed
//	           set by a wrapper whose bound call is that person's act in the app's UI (D-CORE-13), never from here
//
// Components name wrappers over the daemon's engines, and none is bound on this backend yet, so a Sidecar named with
// one is refused rather than opened without it.

package sdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A child api minted without the marks a daemon's client carries (§7.4): nothing is paired and the child is removed.
var errSidecarRemoteChildMarks = errors.New("api minted the daemon's client without admin_refused and strict_exp")

// A forwarding call on a Sidecar whose core runs in this process: the local backend sets forwarding up itself.
var errSidecarNotRemote = errors.New("this sidecar's core runs in this process, not in a daemon")

// Remote session selection and test seams. An app's usual long-lived handle uses the zero value.
type sidecarRemoteOptions struct {
	// A tray opening selects only this network and starts its events after
	// checking enrollment. It never falls back to the daemon's first network.
	menuNetworkId *Id
	// The person the app is signed in as, asked at each call that names them. Nil names nobody.
	memberOf func() sidecar.Id
	// Nil: the instance's control socket (sidecarDaemonControlDial).
	dial sidecarControlDial
	// Nil: defaultSidecarRemoteSettings.
	remoteSettings *sidecarRemoteSettings
	// Nil: defaultSidecarEventSettings.
	eventSettings *sidecarEventSettings
	// The test reads the daemon's status itself: no read runs on its own, and no events long-poll unless followEvents.
	noStatusPoll bool
	// With noStatusPoll, the events long-poll runs all the same.
	followEvents bool
}

// A Sidecar on the remote backend: the daemon of settings' Instance, reached on §5.9's socket or, with
// DaemonSocketDir, the one in a sandboxed app's app-group container. presenceSigner may be nil, in which case another
// device approves. With no daemon the Sidecar is offline, and nothing is started.
func NewSidecarRemote(presenceSigner SidecarPresenceSigner, settings *SidecarSettings) (*Sidecar, error) {
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarRemote(context.Background(), presenceSigner, settings, &sidecarRemoteOptions{})
	})
}

// NewSidecarRemote with a test's options.
func newSidecarRemote(ctx context.Context, presenceSigner SidecarPresenceSigner, settings *SidecarSettings, options *sidecarRemoteOptions) (*Sidecar, error) {
	if settings == nil {
		return nil, errors.New("a remote sidecar needs settings")
	}
	// no wrapper is bound over the daemon yet, so every component name refuses
	noFactory := func(name string) (sidecarComponentFactory, bool) {
		return nil, false
	}
	settings, err := checkedSidecarSettingsWith(settings, false, noFactory)
	if err != nil {
		return nil, err
	}
	if settings.DaemonSocketDir != "" && !filepath.IsAbs(settings.DaemonSocketDir) {
		return nil, errors.New("a remote sidecar's DaemonSocketDir must be an absolute directory")
	}
	dial := options.dial
	if dial == nil {
		dial, err = sidecarDaemonControlDial(settings)
		if err != nil {
			return nil, err
		}
	}
	remoteSettings := options.remoteSettings
	if remoteSettings == nil {
		remoteSettings = defaultSidecarRemoteSettings()
	}
	eventSettings := options.eventSettings
	if eventSettings == nil {
		eventSettings = defaultSidecarEventSettings()
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	events := newSidecarEventDispatch(cancelCtx, eventSettings)
	disclosures := newSidecarDisclosureMemory()
	disclosures.remoteWake = make(chan struct{}, 1)
	offer := func(event sidecar.SidecarEvent, fresh bool) {
		if fresh {
			events.offerFresh(event)
		} else {
			events.offer(event)
		}
	}
	backend := newSidecarRemoteBackend(cancelCtx, dial, remoteSettings, func(generation int64, state string, reason string, fresh bool) {
		disclosures.wakeRemotePolicy(nil)
		offer(sidecar.SidecarEvent{
			Kind:       sidecar.SidecarEventState,
			Generation: generation,
			State:      sidecar.SidecarState(state),
			Reason:     sidecar.SidecarStateReason(reason),
		}, fresh)
	}, func(event *sidecarControlEvent, fresh bool) {
		switch event.Kind {
		case string(sidecar.SidecarEventComputePolicyChanged):
			disclosures.wakeRemotePolicy(event)
		case sidecarControlEventKindState:
			disclosures.wakeRemotePolicy(nil)
		}
		offer(sidecarCoreEventOf(event), fresh)
	})
	self := &Sidecar{
		ctx:                context.WithValue(cancelCtx, sidecarViewUserKey{}, sidecarViewUser(backend)),
		cancel:             cancel,
		settings:           settings,
		presenceSigner:     presenceSigner,
		events:             events,
		closeDone:          make(chan struct{}),
		remote:             backend,
		components:         map[string]sidecar.SidecarComponent{},
		componentFactoryOf: noFactory,
		disclosures:        disclosures,
		memberOf:           options.memberOf,
	}
	self.deviceNames = newSidecarDeviceNameStore(self)
	self.ctx = withSidecarStorageFailure(cancelCtx, nil, self.deviceNames.nameOf)
	if options.menuNetworkId != nil {
		backend.networkId = options.menuNetworkId
		return self, nil
	}
	if !options.noStatusPoll {
		self.followRemote(backend)
		return self, nil
	}
	go disclosures.followRemotePolicyWakes(cancelCtx)
	if options.followEvents {
		go backend.followEvents()
	}
	return self, nil
}

// Follows the daemon until the Sidecar closes: its policies, its status and its events. Called once.
func (self *Sidecar) followRemote(backend *sidecarRemoteBackend) {
	go self.disclosures.followRemotePolicyWakes(self.ctx)
	go backend.run()
	go backend.followEvents()
}

// The core event a ring event of the daemon stands for, so the dispatch delivers it as it delivers the local backend's
// (sidecar_events.go): the same kinds, ids, values and times.
func sidecarCoreEventOf(event *sidecarControlEvent) sidecar.SidecarEvent {
	idOf := func(id *Id) *sidecar.Id {
		if id == nil {
			return nil
		}
		coreId := sidecar.Id(id.id)
		return &coreId
	}
	timeOf := func(millis int64) time.Time {
		if millis == 0 {
			return time.Time{}
		}
		return time.UnixMilli(millis)
	}
	core := sidecar.SidecarEvent{
		Kind:              sidecar.SidecarEventKind(event.Kind),
		Generation:        event.Generation,
		State:             sidecar.SidecarState(event.State),
		Reason:            sidecar.SidecarStateReason(event.Reason),
		IdleLocked:        event.IdleLocked,
		GroupId:           idOf(event.GroupId),
		SidecarId:         idOf(event.SidecarId),
		RepoId:            idOf(event.RepoId),
		RefId:             idOf(event.RefId),
		Path:              event.Path,
		DropId:            idOf(event.DropId),
		DropState:         sidecar.SidecarDropState(event.DropState),
		NotBefore:         timeOf(event.NotBeforeMs),
		SearchAlarm:       sidecar.SidecarSearchAlarm(event.SearchAlarm),
		RequestId:         idOf(event.RequestId),
		Outcome:           event.Outcome,
		SendId:            idOf(event.SendId),
		ApprovalId:        idOf(event.ApprovalId),
		HeadAlarm:         sidecar.SidecarHeadAlarm(event.HeadAlarm),
		Evidence:          [2][]byte{sidecarControlBytesOf(event.FirstEvidence), sidecarControlBytesOf(event.SecondEvidence)},
		EvsAlarm:          sidecar.SidecarEvsAlarm(event.EvsAlarm),
		EvsAlarmDetail:    sidecar.SidecarEvsAlarmDetail(event.EvsAlarmDetail),
		Version:           event.Version,
		PushId:            idOf(event.PushId),
		Count:             event.Count,
		VerifiedSince:     timeOf(event.VerifiedSinceMs),
		RecordAlarm:       sidecar.SidecarRecordAlarm(event.RecordAlarm),
		BridgeAlarm:       sidecar.SidecarBridgeAlarm(event.BridgeAlarm),
		DnsAlarm:          sidecar.SidecarDnsAlarm(event.DnsAlarm),
		CtAlarm:           sidecar.SidecarCtAlarm(event.CtAlarm),
		MailReceiverAlarm: sidecar.SidecarMailReceiverAlarm(event.MailReceiverAlarm),
		AuthFeatures:      sidecar.ParseAuthFeatureNames(event.AuthFeatures),
		DisclosureId:      event.DisclosureId,
	}
	if erasure := event.Erasure; erasure != nil {
		core.Erasure = &sidecar.SidecarErasure{
			State:       erasure.State,
			ObjectsLeft: erasure.ObjectsLeft,
			BytesLeft:   erasure.BytesLeft,
			Unreached:   timeOf(erasure.UnreachedMs),
			NextTry:     timeOf(erasure.NextTryMs),
			Finish:      timeOf(erasure.FinishMs),
		}
		if erasureId := idOf(erasure.ErasureId); erasureId != nil {
			core.Erasure.ErasureId = *erasureId
		}
	}
	if storage := event.Storage; storage != nil {
		core.Storage = &sidecar.SidecarStorageState{
			Mode:            storage.Mode,
			Holder:          storage.Holder,
			HolderId:        idOf(storage.HolderId),
			HolderThis:      storage.HolderThis,
			HolderEnclave:   storage.HolderEnclave,
			HolderProvider:  storage.HolderProvider,
			HolderEnd:       timeOf(storage.HolderEndMs),
			HolderCloud:     storage.HolderCloud,
			HolderAccount:   storage.HolderAccount,
			GraceKind:       storage.GraceKind,
			GraceReason:     storage.GraceReason,
			GraceEnd:        timeOf(storage.GraceEndMs),
			GraceWarning:    timeOf(storage.GraceWarningMs),
			Clearable:       storage.Clearable,
			Backup:          storage.Backup,
			BackupRecovery:  storage.BackupRecovery,
			StoreBytes:      storage.StoreBytes,
			CapBytes:        storage.CapBytes,
			DiskBytes:       storage.DiskBytes,
			FreeBytes:       storage.FreeBytes,
			Full:            storage.Full,
			CacheBytes:      storage.CacheBytes,
			CacheCapBytes:   storage.CacheCapBytes,
			Queued:          storage.Queued,
			QueueWaits:      sidecar.EvsQueueWaits(storage.QueueWaits),
			Left:            storage.Left,
			Refused:         storage.Refused,
			RefusedRepo:     storage.RefusedRepo,
			RefusedPath:     storage.RefusedPath,
			RefusedCode:     storage.RefusedCode,
			MovingRepo:      storage.MovingRepo,
			MovingWait:      storage.MovingWait,
			ImportExport:    timeOf(storage.ImportExportMs),
			ImportKept:      storage.ImportKept,
			ImportUnkept:    storage.ImportUnkept,
			NotOpen:         storage.NotOpen,
			HolderReachable: storage.HolderReachable,
			HolderRestored:  storage.HolderRestored,
			HolderUnasked:   storage.HolderUnasked,
			MigrationBytes:  storage.MigrationBytes,
			Migrations:      storage.Migrations,
			Migration:       storage.Migration,
			Paired:          storage.Paired,
			PairingPending:  storage.PairingPending,
			Switching:       storage.Switching,
			SwitchingWaits:  storage.SwitchingWaits,
			FinishingWrites: storage.FinishingWrites,
			HostedBytes:     storage.HostedBytes,
			IncludedBytes:   storage.IncludedBytes,
			CanMoveToHosted: storage.CanMoveToHosted,
			CanMoveHome:     storage.CanMoveHome,
			MoveVersion:     storage.MoveVersion,
			Apart:           storage.Apart,
			ApartRepos:      storage.ApartRepos,
			ApartMoreCount:  storage.ApartMoreCount,
			JoinStage:       sidecar.StorageJoinPageStage(storage.JoinStage),
			JoinHolder:      storage.JoinHolder,
			JoinHolderKind:  storage.JoinHolderKind,
			JoinOpens:       storage.JoinOpens,
			JoinStays:       storage.JoinStays,
			CopiesOffered:   storage.CopiesOffered,
			Copies:          storage.Copies,
			CopyStays:       storage.CopyStays,
			Conflicts:       int(storage.Conflicts),
			Restored:        storage.Restored,
			RestoredExport:  timeOf(storage.RestoredMs),
		}
		if end := storage.PlanEnd; end != nil {
			core.Storage.PlanEnd = &sidecar.QuotaPlanEnd{State: end.State, EndTime: end.EndTime, DeleteTime: end.DeleteTime, Chosen: end.Chosen, ByteCount: end.ByteCount}
		}
	}
	return core
}

// EnrollWithDevice on the remote backend (§5.8's pair row): the device's Api mints the child on its own token, the
// daemon takes it through pair and binds the next generation under its sidecar_id, and the answer is that sidecar_id.
// The daemon must answer before anything is minted, so a daemon that is not there leaves no client behind, and a child
// the daemon did not take is removed.
func (self *Sidecar) pairWithDeviceApi(ctx context.Context, remote sidecarBackend, deviceApi *Api) (string, error) {
	if deviceApi == nil {
		return "", errors.New("the device holds no client token to mint the daemon's client with")
	}
	return self.pairWithDeviceJwt(ctx, remote, deviceApi, deviceApi.GetByJwt())
}

// pairWithDeviceApi on a client token given apart from the Api, as a desktop that is signed in and not connected has
// it: its Api holds the network's credential, and its LocalState the token of the client the sign-in registered.
func (self *Sidecar) pairWithDeviceJwt(ctx context.Context, remote sidecarBackend, deviceApi *Api, deviceJwt string) (string, error) {
	if deviceJwt == "" {
		return "", errors.New("the device holds no client token to mint the daemon's client with")
	}
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok || backend == nil {
		return "", errSidecarNotRemote
	}
	if err := remote.refresh(ctx); err != nil {
		return "", err
	}
	parentClientId, err := sidecarDeviceParent(deviceJwt)
	if err != nil {
		return "", err
	}
	child, err := mintSidecarChildForParent(ctx, deviceApi, deviceJwt, parentClientId, nil)
	if err != nil {
		return "", err
	}
	removeChild := func() {
		if child.ClientId == (sidecar.Id{}) {
			return
		}
		// best effort: an unbound strict_exp child that stays ends at its exp (§7.4)
		removeSidecarChild(ctx, deviceApi, deviceJwt, newId([16]byte(child.ClientId)))
	}
	if !child.AdminRefused || !child.StrictExp {
		removeChild()
		return "", errSidecarRemoteChildMarks
	}
	pair, err := remote.pair(ctx, child.ByClientJwt)
	// the daemon holds the child's token now, or nobody does
	child.ByClientJwt = ""
	if err != nil {
		// a session that died mid-call leaves the outcome unknown: the daemon may have bound the child, so it is
		// removed only on the daemon's own refusal, and one nobody bound ends at its exp
		if !errors.Is(err, errSidecarRemoteOffline) && !errors.Is(err, errSidecarRemoteClosed) &&
			!strings.Contains(err.Error(), sidecar.ErrSidecarBindingPending.Error()) {
			removeChild()
		}
		return "", err
	}
	// The daemon committed this child. Observation failure leaves the binding standing.
	readyCtx, cancel := context.WithTimeout(ctx, backend.settings.CallTimeout)
	defer cancel()
	stop := context.AfterFunc(backend.ctx, cancel)
	defer stop()
	sidecarId, err := getPairedSidecarIdentity(readyCtx, deviceApi, deviceJwt, child.ClientId, pair)
	if err != nil {
		if backend.ctx.Err() != nil {
			return "", errSidecarRemoteClosed
		}
		return "", errors.Join(errSidecarRemotePairNotReady, err)
	}
	if err := backend.waitForPairIdentity(readyCtx, pair, newId([16]byte(sidecarId))); err != nil {
		return "", err
	}
	return sidecarId.String(), nil
}

type sidecarPairedIdentityReply struct {
	SidecarId         sidecar.Id `json:"sidecar_id"`
	IdentityPublicKey []byte     `json:"identity_public_key"`
	Status            string     `json:"status"`
	Binding           []byte     `json:"binding"`
}

// Read the binding with the same bearer that minted this child, even if the device signed in again during Pair.
// The selected network and generation identify a slot; the child's signed binding identifies who owns it.
func getPairedSidecarIdentity(ctx context.Context, deviceApi *Api, deviceJwt string, clientId sidecar.Id, pair *sidecarControlPairReply) (sidecar.Id, error) {
	reply, err := connect.HttpGetWithRawFunction(
		ctx,
		deviceApi.getHttpGetRaw(),
		fmt.Sprintf("%s/sidecar/identity?client_id=%s", deviceApi.apiUrl, clientId.String()),
		deviceJwt,
		&sidecarPairedIdentityReply{},
		connect.NewNoopApiCallback[*sidecarPairedIdentityReply](),
	)
	if err != nil {
		return sidecar.Id{}, err
	}
	if reply == nil || reply.Status != "active" {
		return sidecar.Id{}, errSidecarRemotePairReply
	}
	binding, err := sidecar.VerifySidecarIdentityBinding(reply.Binding)
	if err != nil {
		return sidecar.Id{}, err
	}
	if binding.ClientId != clientId || binding.NetworkId.String() != pair.NetworkId.String() ||
		binding.Generation != pair.Generation || binding.SidecarId != reply.SidecarId ||
		!bytes.Equal(binding.IdentityPublicKey, reply.IdentityPublicKey) {
		return sidecar.Id{}, errSidecarRemotePairReply
	}
	return binding.SidecarId, nil
}

// POST /network/remove-client on the device's token, for a child the daemon did not take.
func removeSidecarChild(ctx context.Context, deviceApi *Api, deviceJwt string, clientId *Id) error {
	_, err := connect.HttpPostWithRawFunction(
		ctx,
		deviceApi.getHttpPostRaw(),
		fmt.Sprintf("%s/network/remove-client", deviceApi.apiUrl),
		&RemoveNetworkClientArgs{ClientId: clientId},
		deviceJwt,
		&RemoveNetworkClientResult{},
		connect.NewNoopApiCallback[*RemoveNetworkClientResult](),
	)
	return err
}

// The remote backend's forwarding relay, or errSidecarNotRemote on the local backend.
func (self *Sidecar) remoteForwarding() (*sidecarRemoteBackend, error) {
	_, remote := self.backends()
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok || backend == nil {
		return nil, errSidecarNotRemote
	}
	return backend, nil
}

// Relays forwarding's setup for a paired desktop app's VPN component to the daemon (§18.6; bridge.forwarding.setup):
// the component's keys out, public halves only, and the daemon's hand-off back, for that component alone. Go only:
// SDK-M8-07's setup run calls it. confirmAfterRevocation is the person's confirmation, in the app's UI, of setting
// forwarding up again after another signer's revocation; nothing else sets it.
func (self *Sidecar) relayForwardingSetup(ctx context.Context, keys *bridge.ForwardingKeys, confirmAfterRevocation bool) (*bridge.ForwardingHandOff, error) {
	backend, err := self.remoteForwarding()
	if err != nil {
		return nil, err
	}
	if keys == nil {
		return nil, errors.New("forwarding's setup takes the component's keys")
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(keys)
	if err != nil {
		return nil, err
	}
	reply, err := backend.forwardingSetup(ctx, encoded, confirmAfterRevocation)
	if err != nil {
		return nil, err
	}
	handOff := &bridge.ForwardingHandOff{}
	if err := proto.Unmarshal(reply, handOff); err != nil {
		// the bytes may hold F's token: the error names nothing of them (I-7)
		return nil, errors.New("the daemon's hand-off does not read")
	}
	return handOff, nil
}

// What the daemon's sidecar witnessed for the app's VPN component (§18.6; bridge.forwarding.witness).
type sidecarForwardingWitness struct {
	Pin       *bridge.AuthPin
	Witnessed bool
	Fork      bool
	// The base the daemon's sidecar refused, nil for any other fork.
	Refused *bridge.AuthPin
	// Why a setup is due, a sidecar.ForwardingSetupReason's text; empty when none is.
	SetupDue string
	// The zones the component's names answer under, empty before the network's label is known or from an older daemon.
	NameZones []string
}

// Relays forwarding's witness hint from the daemon. Go only: SDK-M8-07 hands it to the VPN component.
func (self *Sidecar) relayForwardingWitness(ctx context.Context) (*sidecarForwardingWitness, error) {
	backend, err := self.remoteForwarding()
	if err != nil {
		return nil, err
	}
	reply, err := backend.forwardingWitness(ctx)
	if err != nil {
		return nil, err
	}
	pin := &bridge.AuthPin{}
	if err := proto.Unmarshal(reply.Pin, pin); err != nil {
		return nil, errors.New("the daemon's witnessed pin does not read")
	}
	refused, err := forwardingRefusedPin(reply.Refused)
	if err != nil {
		return nil, err
	}
	return &sidecarForwardingWitness{Pin: pin, Witnessed: reply.Witnessed, Fork: reply.Fork, Refused: refused, SetupDue: reply.SetupDue, NameZones: reply.NameZones}, nil
}
