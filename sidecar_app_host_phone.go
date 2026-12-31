//go:build !ios_extension && !js

// What the app's sidecar host (sidecar_app_host.go) drives on a phone: the sdk's local Sidecar, the device's sign-in and
// a few small files an instance.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type sidecarAppPhone struct {
	settings *SidecarAppHostSettings
	keyStore SidecarKeyStore
	signers  SidecarPresenceSignerSource
}

func newSidecarAppPhone(settings *SidecarAppHostSettings, keyStore SidecarKeyStore, signers SidecarPresenceSignerSource) *sidecarAppPhone {
	return &sidecarAppPhone{settings: settings, keyStore: keyStore, signers: signers}
}

// See sidecarAppPlatform. The store that every Sidecar of this app is opened with, so each finds them there.
func (self *sidecarAppPhone) teamJoins() *sidecarTeamJoins {
	return newSidecarTeamJoins(newSidecarKeyStoreAdapter(self.keyStore), defaultSidecarTeamJoinsSettings())
}

// Who the device is signed in as, nil while it holds no credential or its account asks for a new sign-in.
func (self *sidecarAppPhone) account(device Device) *sidecarAppAccount {
	account, _ := traceWithReturn(func() *sidecarAppAccount {
		if device == nil {
			return nil
		}
		clientId := device.GetClientId()
		networkId, signIn := sidecarSignedInPerson(device.GetNetworkSpace())
		if clientId == nil || networkId == (sidecar.Id{}) {
			return nil
		}
		account := &sidecarAppAccount{networkId: networkId, memberId: signIn.MemberId, clientId: clientId.String(), device: device}
		if byJwt, err := device.GetNetworkSpace().GetAsyncLocalState().GetLocalState().ParseByJwt(); err == nil {
			account.networkName, account.team = byJwt.NetworkName, byJwt.MemberId != nil
			if byJwt.UserId != nil {
				account.userId = sidecar.Id(byJwt.UserId.id)
			}
		}
		return account
	})
	return account
}

func (self *sidecarAppPhone) stateDir(instance string) string {
	return filepath.Join(self.settings.StateRoot, instance)
}

// Each person has a state of their own. One that an earlier build named by the network alone goes on being used by the
// person whose sidecar it holds, and stays closed and as it is for anybody else.
func (self *sidecarAppPhone) place(account *sidecarAppAccount) sidecarAppPlace {
	own, shared := self.ownPlace(account), sidecar.SidecarInstanceForNetwork(account.networkId)
	if _, err := os.Stat(self.stateDir(own.instance)); err == nil {
		return own
	}
	if _, err := os.Stat(self.stateDir(shared)); errors.Is(err, fs.ErrNotExist) {
		return own
	}
	place := sidecarAppPlace{instance: shared, enrolledUnder: self.enrolledUnder(shared)}
	// a device client is one sign-in's, so it is that person's without asking
	place.unclaimed = place.enrolledUnder != account.clientId
	return place
}

func (self *sidecarAppPhone) ownPlace(account *sidecarAppAccount) sidecarAppPlace {
	instance := sidecar.SidecarInstanceForMember(account.networkId, account.memberId)
	return sidecarAppPlace{instance: instance, enrolledUnder: self.enrolledUnder(instance)}
}

func (self *sidecarAppPhone) claim(account *sidecarAppAccount) (sidecarAppPlace, error) {
	shared := sidecar.SidecarInstanceForNetwork(account.networkId)
	args, err := self.instanceArgs(shared)
	if err != nil {
		return sidecarAppPlace{}, err
	}
	memberId, err := sidecar.SidecarStateMember(args, account.networkId)
	switch {
	case err == nil && memberId == account.memberId:
		return sidecarAppPlace{instance: shared, enrolledUnder: self.enrolledUnder(shared)}, nil
	case err == nil, errors.Is(err, sidecar.ErrSidecarStoreAbsent), errors.Is(err, sidecar.ErrSidecarKeystoreLost):
		// another person's, nobody's, or lost for good, when nobody can tell. A recovery code no longer reaches a lost
		// one from here, though UnlockWithRecoveryCode accepts its name: no released app made such a directory
		return self.ownPlace(account), nil
	}
	return sidecarAppPlace{}, err
}

// The components of each kind's Sidecar. The app's has every one but the bridge, which is the VPN component's (§18.4). A
// fill reads mail's vault; a search, repos and mail's flags; a wake reads what waits, and receives the mail that comes to
// this phone itself.
func sidecarAppComponents(kindId string) *StringList {
	components := NewStringList()
	add := func(names ...string) {
		for _, name := range names {
			components.Add(name)
		}
	}
	switch kindId {
	case sidecarAppSessionApp, SidecarAppWindowWake:
		add(SidecarComponentEvs, SidecarComponentMail, SidecarComponentSockets, SidecarComponentTls)
	case SidecarAppWindowFill:
		add(SidecarComponentMail)
	case SidecarAppWindowSearch:
		add(SidecarComponentEvs, SidecarComponentMail)
	}
	return components
}

func (self *sidecarAppPhone) sidecarSettings(instance string, kindId string) *SidecarSettings {
	settings := DefaultSidecarSettings()
	settings.Instance = instance
	settings.StateDir = self.stateDir(instance)
	settings.Components = sidecarAppComponents(kindId)
	settings.HostClass = self.settings.HostClass
	settings.MemoryBudgetByteCount = self.settings.MemoryBudgetByteCount
	settings.SessionCopyByteCount = self.settings.SessionCopyByteCount
	// they run once the host says for what: the app's when it is in front, a fill's and a wake's under its grant, by which
	// the core knows that nobody has the app in front
	settings.InitiallyPaused = kindId != SidecarAppWindowSearch
	return settings
}

func (self *sidecarAppPhone) open(account *sidecarAppAccount, instance string, kindId string) (sidecarAppRole, error) {
	// no prompt shows in the background
	var signer SidecarPresenceSigner
	if kindId == sidecarAppSessionApp && self.signers != nil {
		signer = self.signers.PresenceSigner(instance)
	}
	owner, err := NewSidecarLocal(account.device.GetNetworkSpace(), self.keyStore, signer, self.sidecarSettings(instance, kindId))
	if err != nil {
		return nil, err
	}
	return &sidecarAppLocal{owner: owner, api: account.device.GetApi()}, nil
}

const sidecarAppEnrolledUnderSuffix = ".enrolled_under"

// Beside the state directory, whose files are the core's: the device client the sidecar was enrolled under, which is no
// secret. The core's own record, where it has one, comes before it.
func (self *sidecarAppPhone) enrolledUnderPath(instance string) string {
	return self.pathBeside(instance, sidecarAppEnrolledUnderSuffix)
}

func (self *sidecarAppPhone) enrolledUnder(instance string) string {
	clientId, err := os.ReadFile(self.enrolledUnderPath(instance))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(clientId))
}

func (self *sidecarAppPhone) setEnrolledUnder(instance string, clientId string) {
	if err := os.MkdirAll(self.settings.StateRoot, 0o700); err == nil {
		os.WriteFile(self.enrolledUnderPath(instance), []byte(clientId), LocalStorageFilePermissions)
	}
}

// --- the networks that were deleted (sidecar_app_host_deleted.go) ---

const sidecarAppDeletedSuffix = ".deleted_network"

// Where the core looks for agents' folders in a state that has no place for them. A phone's always has one.
const sidecarAppNoWorkspaceDirectory = ""

// One that doesn't read says nothing: the server's refusal of the next sign-in there would say it again.
func (self *sidecarAppPhone) deletedNetworks() []sidecarAppDeletedNetwork {
	records := []sidecarAppDeletedNetwork{}
	for instance, record := range readSidecarAppFiles[sidecarAppDeletedNetwork](self, sidecarAppDeletedSuffix) {
		if record.NetworkId == "" {
			continue
		}
		record.instance = instance
		records = append(records, record)
	}
	return records
}

// On the disk before anything of the state goes.
func (self *sidecarAppPhone) keepDeletedNetwork(record sidecarAppDeletedNetwork) error {
	return self.keepFileBeside(record.instance, sidecarAppDeletedSuffix, &record)
}

// One that can't be read is there: what it holds isn't gone.
func (self *sidecarAppPhone) keepsState(instance string) bool {
	_, err := os.Stat(self.stateDir(instance))
	return !errors.Is(err, fs.ErrNotExist)
}

// The state in instance as the core's calls take it while no Sidecar has it.
func (self *sidecarAppPhone) instanceArgs(instance string) (*sidecar.SidecarInstanceArgs, error) {
	backend, err := sidecar.NewSidecarOsBackend(self.stateDir(instance))
	if err != nil {
		return nil, err
	}
	return &sidecar.SidecarInstanceArgs{
		Backend: backend, KeyStore: newSidecarKeyStoreAdapter(self.keyStore), MachineId: sidecar.SidecarMachineId(), Settings: sidecar.DefaultSidecarSettings(),
	}, nil
}

func (self *sidecarAppPhone) unsavedWork(ctx context.Context, record sidecarAppDeletedNetwork) (*sidecar.SidecarUnsavedWork, error) {
	networkId, err := sidecar.ParseId(record.NetworkId)
	if err != nil {
		return nil, err
	}
	args, err := self.instanceArgs(record.instance)
	if err != nil {
		return nil, err
	}
	return sidecar.SidecarStateUnsavedWork(ctx, args, sidecarAppNoWorkspaceDirectory, networkId)
}

func (self *sidecarAppPhone) erase(record sidecarAppDeletedNetwork) error {
	if self.keepsState(record.instance) {
		networkId, err := sidecar.ParseId(record.NetworkId)
		if err != nil {
			return err
		}
		signIn := sidecar.SidecarSignIn{}
		if signIn.MemberId, err = sidecar.ParseId(record.MemberId); err != nil {
			return err
		}
		if record.ClientId != "" {
			if signIn.ClientId, err = sidecar.ParseId(record.ClientId); err != nil {
				return err
			}
		}
		args, err := self.instanceArgs(record.instance)
		if err != nil {
			return err
		}
		if err := sidecar.EraseSidecarState(context.Background(), args, sidecarAppNoWorkspaceDirectory, networkId, signIn, sidecar.SidecarActConfirmed); err != nil {
			return err
		}
	}
	for _, suffix := range []string{sidecarAppToldSuffix, sidecarAppNoticesSuffix} {
		if err := self.removeFileBeside(record.instance, suffix); err != nil {
			return err
		}
	}
	// the host's own files last: until here the next start of the app would go on with it
	if err := os.Remove(self.enrolledUnderPath(record.instance)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return self.keepDeletedNetwork(sidecarAppDeletedNetwork{NetworkId: record.NetworkId, Erased: true, instance: record.instance})
}

func (self *sidecarAppPhone) signInCause(device Device) string {
	return device.GetAuthLogoutCause()
}

// A logout listener of a function.
type sidecarAppLogoutListener func()

// See AuthLogoutListener.
func (self sidecarAppLogoutListener) AuthLogout() {
	self()
}

func (self *sidecarAppPhone) followSignIn(device Device, ended func(cause string)) Sub {
	return device.AddAuthLogoutListener(sidecarAppLogoutListener(func() { ended(device.GetAuthLogoutCause()) }))
}

func (self *sidecarAppPhone) checkDeviceClock(device Device) {
	if clock, ok := device.(interface{ CheckClock() }); ok {
		clock.CheckClock()
	}
}

func (self *sidecarAppPhone) readGuest(device Device, answer func(guest bool, err error)) {
	api := device.GetApi()
	if api == nil {
		answer(false, errors.New("the device has no api"))
		return
	}
	api.SubscriptionBalance(connect.NewApiCallback(func(result *SubscriptionBalanceResult, err error) {
		if err == nil && result == nil {
			err = errors.New("the plan was not read")
		}
		answer(err == nil && result.Guest, err)
	}))
}

func (self *sidecarAppPhone) now() time.Time {
	return time.Now()
}

func (self *sidecarAppPhone) after(wait time.Duration, call func()) (cancel func()) {
	timer := time.AfterFunc(wait, call)
	return func() { timer.Stop() }
}

// One local Sidecar as the host drives it.
type sidecarAppLocal struct {
	owner *Sidecar
	// the signed-in person's, nil in a test
	api *Api
	sub Sub
	// where a restore from an export stands, nil before listen
	restore *sidecarAppRestoreWatch
	// ends followSending
	stopSending func()
	// what it was given last; the host gives one thing at a time
	served sidecarAppServices
}

func (self *sidecarAppLocal) core() sidecarAppCore {
	core := sidecarAppCore{stateId: self.owner.GetState(), reasonId: self.owner.GetStateReason(), start: self.owner.GetNetworkStart()}
	if local, _ := self.owner.backends(); local != nil {
		// one read of them all, since they move together
		status := local.Status()
		core.stateId, core.reasonId, core.idle = string(status.State), string(status.Reason), status.IdleLocked
		core.opening = status.Opening
		core.closed = local.Closed()
		if status.State == sidecar.SidecarStateRevoked || status.State == sidecar.SidecarStateUnenrolled {
			core.signedOutStorage = local.StorageStatus().Apart == sidecar.StorageApartSignedOut
		}
		if harness, err := local.Harness(); err == nil {
			core.sessions, _ = harness.SessionsAtWork()
		}
	}
	core.waiting, core.waitingBy = self.owner.waitsToBeLetIn()
	core.restore = self.restore.waitId()
	core.settingUp = self.owner.setUps.some()
	core.logUnread = self.owner.logUnread()
	if mail := self.owner.attachedMail(); mail != nil {
		core.sendingMail, _ = mail.OutsideSending()
	}
	if core.waitingBy == SidecarWaitingRemoved && core.stateId != SidecarAppHostRevoked {
		// the log says so before the core has verified it, which takes keys that never come
		core.stateId, core.reasonId = SidecarAppHostRevoked, ""
	}
	if sidecarId := self.owner.GetSidecarId(); sidecarId != nil {
		core.sidecarId = sidecarId.String()
	}
	var enrollment sidecar.SidecarEnrollment
	if err := json.Unmarshal([]byte(self.owner.GetEnrollment()), &enrollment); err == nil {
		core.enrolled, core.parentClientId, core.memberId = enrollment.Enrolled, enrollment.ParentClientId, enrollment.MemberId
	}
	return core
}

// An answer of a call that the Sidecar makes.
type sidecarAppAnswer func(result *SidecarResult, err error)

// See SidecarResultCallback.
func (self sidecarAppAnswer) Result(result *SidecarResult, err error) {
	self(result, err)
}

func (self *sidecarAppLocal) enroll(device Device, answer func(*SidecarResult, error)) {
	self.owner.EnrollWithDevice(device, sidecarAppAnswer(answer))
}

// The host takes an answer for the end of the unlock, and a state that is locked then for a key store that failed. It says
// itself when this takes long (sidecarAppUnlockWait), and an answer still counts after that.
func (self *sidecarAppLocal) unlock(answer func(*SidecarResult, error)) {
	self.keychain(answer, func(local *sidecar.Sidecar) error { return local.UnlockAndWait(self.owner.ctx, nil) })
}

func (self *sidecarAppLocal) signOut(networkId string, review string, deleteStorage bool, keepUnreadableStorage bool, answer func(*SidecarResult, error)) {
	self.owner.signOut(networkId, review, deleteStorage, keepUnreadableStorage, connect.NewApiCallback[*SidecarResult](answer))
}

func (self *sidecarAppLocal) use(answer func(*SidecarResult, error)) {
	self.keychain(answer, func(local *sidecar.Sidecar) error {
		ctx, cancel := context.WithTimeout(self.owner.ctx, sidecarUseTimeout)
		defer cancel()
		return local.Use(ctx)
	})
}

// Runs open on the core, and names the one refusal that the host tells apart: the key store itself is locked, or didn't
// answer in time.
func (self *sidecarAppLocal) keychain(answer func(*SidecarResult, error), open func(local *sidecar.Sidecar) error) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			local, _ := self.owner.backends()
			if local == nil || !self.owner.beginLocalWork() {
				return sidecarResultOf("", sidecar.ErrSidecarClosed), nil
			}
			defer self.owner.localWork.Done()
			err := open(local)
			result := sidecarResultOf("", err)
			if errors.Is(err, sidecar.ErrSidecarStoreLocked) || errors.Is(err, context.DeadlineExceeded) {
				result.Code = sidecarAppCodeLocked
			}
			return result, nil
		})
		answer(result, err)
	}()
}

func (self *sidecarAppLocal) setForwardingDevice(device Device) {
	self.owner.SetForwardingDevice(device)
}

func (self *sidecarAppLocal) serve(services sidecarAppServices) {
	if services.goAppsHidden {
		services.goAppEngines = nil
	}
	self.owner.goAppsHidden.Store(services.goAppsHidden)
	served := self.served
	self.served = services
	if services.connectHost != served.connectHost {
		self.owner.SetConnectHost(services.connectHost)
	}
	if services.cloudKeyHost != served.cloudKeyHost {
		// it ends a cloud sign-in that is under way
		self.owner.CloudSetup().SetCloudKeyHost(services.cloudKeyHost)
	}
	if services.goAppEngines != served.goAppEngines || services.goAppsDownload != served.goAppsDownload {
		if services.goAppsDownload {
			self.owner.SetGoAppEngineHostWithDownload(services.goAppEngines)
		} else {
			self.owner.SetGoAppEngineHost(services.goAppEngines)
		}
	}
	if services.givenFolders != served.givenFolders {
		self.owner.SetGivenFolderHost(services.givenFolders)
	}
	if services.localEngine != served.localEngine {
		self.owner.SetLocalInferenceHost(services.localEngine)
	}
	if services.safetyCheck != served.safetyCheck {
		self.owner.SetSafetyClassifierHost(services.safetyCheck)
	}
	if services.locale != served.locale {
		self.owner.SetDisclosureLocale(services.locale)
	}
}

func (self *sidecarAppLocal) askLog() {
	if local, _ := self.owner.backends(); local != nil {
		local.AskNetworkLog()
	}
}

func (self *sidecarAppLocal) checkClock() {
	self.owner.CheckClock()
}

func (self *sidecarAppLocal) busy() bool {
	local, _ := self.owner.backends()
	return local != nil && local.Working()
}

func (self *sidecarAppLocal) losesEnclave() bool {
	local, _ := self.owner.backends()
	return local != nil && local.EndingLosesEnclave()
}

func (self *sidecarAppLocal) stopsMail() bool {
	local, _ := self.owner.backends()
	return local != nil && local.EndingStopsMail()
}

func (self *sidecarAppLocal) setMetered(metered bool) {
	self.owner.setMetered(metered)
}

// How long one hold of what wakes the phone may take: it reads the approvals too.
const sidecarAppHoldWakesTimeout = time.Minute

func (self *sidecarAppLocal) holdWakes(wanted sidecarAppNotifications, answer func(whole bool)) {
	go func() {
		whole, _ := traceWithReturn(func() bool {
			local, _ := self.owner.backends()
			if hostClass := self.owner.hostClass; hostClass == nil || !hostClass.foregroundOnly {
				// a desktop's, which nothing has to wake
				return true
			}
			if local == nil || !self.owner.beginLocalWork() {
				return false
			}
			defer self.owner.localWork.Done()
			ctx, cancel := context.WithTimeout(self.owner.ctx, sidecarAppHoldWakesTimeout)
			defer cancel()
			held, err := local.HoldWakeLeases(ctx, &sidecar.WakeLeasesArgs{
				Approvals: wanted.approvals || wanted.security, Mail: wanted.mail, Ends: wanted.finishes,
			})
			if err != nil {
				return false
			}
			// a person who has no such thing yet, as before their first agent or address, is asked for again
			approvals := !wanted.approvals && !wanted.security || 0 < held.Approvals.LeasesWanted && len(held.Approvals.Leased) == held.Approvals.LeasesWanted
			return approvals && (!wanted.mail || held.Mailbox || held.MailOff) && (!wanted.finishes || held.Ends)
		})
		answer(whole)
	}()
}

func (self *sidecarAppLocal) setForeground(on bool) {
	self.owner.SetForeground(on)
}

// On a goroutine of its own, since letting gigabytes go takes a while.
func (self *sidecarAppLocal) freeModels() {
	go trace(func() {
		if local, _ := self.owner.backends(); local != nil {
			// a core without models holds none
			local.InferLocalFree()
		}
	})
}

func (self *sidecarAppLocal) grant(kindId string, budget time.Duration) (end func()) {
	local, _ := self.owner.backends()
	if local == nil {
		return func() {}
	}
	if _, release, err := local.OpenForegroundWindow(kindId, budget.Milliseconds()); err == nil && release != nil {
		return release
	}
	return func() {}
}

func (self *sidecarAppLocal) workOn(budget time.Duration, ownModels bool) (end func()) {
	local, _ := self.owner.backends()
	if local == nil {
		return func() {}
	}
	// first the models, so that no session comes to its next call before they may answer
	endModels := func() {}
	if ownModels {
		endModels = local.InferLocalWorksOn()
	}
	endWindow := self.grant(sidecar.SidecarWindowWork, budget)
	self.owner.setWorksOn(true, ownModels)
	return func() {
		self.owner.setWorksOn(false, false)
		endModels()
		endWindow()
	}
}

// Lets the sessions of the app's harness go on, or pause.
func (self *Sidecar) setWorksOn(worksOn bool, ownModels bool) {
	self.foregroundLock.Lock()
	defer self.foregroundLock.Unlock()
	if self.foregroundHarness != nil {
		self.foregroundHarness.setWorksOn(worksOn, ownModels)
	}
}

type sidecarAppEvents struct {
	changed func()
}

// See SidecarEventListener.
func (self *sidecarAppEvents) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch event.Kind {
	case string(sidecar.SidecarEventState), string(sidecar.SidecarEventNetworkStart), string(sidecar.SidecarEventWaiting):
		self.changed()
	}
}

func (self *sidecarAppLocal) listen(changed func()) {
	self.restore = newSidecarAppRestoreWatch(self.owner, changed)
	self.sub = self.owner.AddEventListener(&sidecarAppEvents{changed: changed})
	self.restore.start()
	self.owner.setUps.listen(changed)
	ctx, cancel := context.WithCancel(self.owner.ctx)
	self.stopSending = cancel
	go connect.HandleError(func() { self.followSending(ctx, changed) })
	go connect.HandleError(func() { self.followSessions(ctx, changed) })
}

// How often the host hears how far the sessions at work are.
const sidecarAppSessionsInterval = 5 * time.Second

// Calls changed as a session begins or ends its work, and now and then while one is at it, until ctx ends.
func (self *sidecarAppLocal) followSessions(ctx context.Context, changed func()) {
	wake := newSidecarAreasWake()
	if notify := self.owner.componentsNotify; notify != nil {
		defer notify.add(wake)()
	}
	last := sidecar.HarnessSessionsAtWork{}
	for {
		var next <-chan struct{}
		var again <-chan time.Time
		if local, _ := self.owner.backends(); local != nil {
			if harness, err := local.Harness(); err == nil {
				now := sidecar.HarnessSessionsAtWork{}
				now, next = harness.SessionsAtWork()
				if now.Count == 0 {
					now.StepCount = last.StepCount
				} else {
					again = time.After(sidecarAppSessionsInterval)
				}
				if now != last {
					last = now
					changed()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-again:
		case <-next:
			// what begins or ends together is told together
			select {
			case <-ctx.Done():
				return
			case <-time.After(sidecarAppSessionsSettle):
			}
		}
	}
}

// How long the changes of the sessions at work are gathered.
const sidecarAppSessionsSettle = 100 * time.Millisecond

// Calls changed as a send outside the network begins and as the last one ends, until ctx ends. The mail that is
// attached is asked anew at each change of the components.
func (self *sidecarAppLocal) followSending(ctx context.Context, changed func()) {
	wake := newSidecarAreasWake()
	if notify := self.owner.componentsNotify; notify != nil {
		defer notify.add(wake)()
	}
	told := false
	for {
		sending := false
		var next <-chan struct{}
		if mail := self.owner.attachedMail(); mail != nil {
			sending, next = mail.OutsideSending()
		}
		if sending != told {
			told = sending
			changed()
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-next:
		}
	}
}

func (self *sidecarAppLocal) close(closed func()) {
	if self.sub != nil {
		self.sub.Close()
	}
	self.restore.close()
	if self.stopSending != nil {
		self.stopSending()
	}
	self.owner.CloseWithCallback(sidecarAppAnswer(func(*SidecarResult, error) { closed() }))
}

func (self *sidecarAppLocal) sidecar() *Sidecar {
	return self.owner
}
