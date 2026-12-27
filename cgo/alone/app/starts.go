//go:build sidecar_alone

package main

// starts.go -- how each app starts its Sidecar, line by line as the app's own code does it. The source beside a line is
// that code's; a test compares the two (../starts_test.go). A line without one is not the app's and has to go.
//
// Not here, since only the platform has it: the app's screens, its tunnel process, its cloud key, its Go app engine and its
// engine for local models. The person's browser is outside the app: connect.go says which page the app opens in it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

type start struct {
	// the kind of SidecarAppHost, "" for an app that runs ur's daemon in its own process
	hostClass   string
	keepRunning bool
	// the folder of the app's own that holds its Sidecar's state
	stateDirectory string
	// the app's client can't administer the account
	adminRefused bool
	// the app runs its device itself, and doesn't hold the tunnel's
	localDevice bool
	// the app asks the system for the person's unlock itself
	personUnlock bool
	// a folder that the person picks has no path (folders.go)
	documents bool
	// how the build reached the device, which decides what it sells
	distribution string
	// a store's test build, which that store charges nothing for
	testChannel bool
	// how the app's test build reaches the device, "" where there is none
	testDistribution string
	// the app keeps the account's own sign-in for the session only, and after a restart has its client's alone
	sessionOnly bool
	// the app seals its sign-in under a key in its key store
	sealed bool
	wallet string
	// the space's values with Google's sign-in
	google bool
	// what the desktop's menu reads the network's ports and programs from (desktop.go), "" where there is no such menu
	menu string
	// the system asks this app for the sign-in on a site's form, and for the site's passkey (desktop.go)
	fills bool
	// the system asks an extension beside the app for them (fill.go)
	autoFill bool
	// who answers a browser on the computer that asks for a login (browsers.go): the app itself, the daemon, "" for nobody
	browsers string
}

// The app as its store's test build.
func (self start) testing() (*start, error) {
	if self.testDistribution == "" {
		return nil, errors.New("the app has no test build")
	}
	self.testChannel, self.distribution = true, self.testDistribution
	return &self, nil
}

var starts = map[string]*start{
	// android app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarHost.kt: openHost
	// and ui/login/NetworkServerSelector.kt: the space of a server that the person names
	"android": {hostClass: sdk.SidecarHostClassAndroid, stateDirectory: "no_backup/sidecar", localDevice: true, wallet: "solana", google: true, documents: true, fills: true,
		distribution: sdk.ClientDistributionAndroidDirect, testDistribution: sdk.ClientDistributionPlay},
	// apple app/network/Shared/Sidecar/Core/SidecarAppConnection.swift: open
	// and ViewModels/DeviceManager.swift: prepare and applyNetworkSpace
	"ios": {hostClass: sdk.SidecarHostClassIos, stateDirectory: "Library/Application Support/Sidecar", wallet: "circle", autoFill: true,
		distribution: sdk.ClientDistributionAppStore, testDistribution: sdk.ClientDistributionAppStore},
	"mac": {hostClass: sdk.SidecarHostClassDesktop, keepRunning: true, stateDirectory: "Library/Application Support/Sidecar",
		adminRefused: true, personUnlock: true, sealed: true, wallet: "circle", distribution: sdk.ClientDistributionMacDirect, menu: "sidecar", autoFill: true,
		browsers: "app", testDistribution: sdk.ClientDistributionAppStore},
	// windows app/src/App/SdkHost.cpp: OpenSidecarDaemon, and app/src/Common/NetworkSpaceStartup.h: ServerSpaceValuesOver
	"windows": {adminRefused: true, sessionOnly: true, wallet: "circle", google: true, distribution: sdk.ClientDistributionWindows, menu: "sidecar", browsers: "daemon"},
	// linux app/src/SdkHost.cpp: OpenDaemon, and app/src/NetworkSpaceBootstrap.hpp: UrNetworkSpaceValuesOver
	"linux": {adminRefused: true, sessionOnly: true, wallet: "circle", distribution: sdk.ClientDistributionLinux, menu: "daemon", browsers: "daemon"},
}

// The Sidecar as the app holds it.
type runningSidecar interface {
	handle() any
	sidecar() *sdk.Sidecar
	snapshot() any
	foreground(on bool)
	// the shell opened or closed
	shellIs(open bool)
	// the person signed out of the app, which runs on
	signedOut()
	close() error
}

// The app's process begins: its network space, and where its person is signed in, their device and Sidecar.
func (self *app) open() error {
	files := filepath.Join(self.config.Directory, "files")
	if err := os.MkdirAll(files, 0o700); err != nil {
		return err
	}
	if err := self.openLogs(); err != nil {
		return err
	}
	manager := sdk.NewNetworkSpaceManager(files)
	if self.start.sealed {
		vault, err := newVault(filepath.Join(self.config.Directory, "keys"))
		if err != nil {
			return err
		}
		manager = sdk.NewNetworkSpaceManagerWithLocalStateSealer(files, true, &sealer{vault: vault})
	}
	key := sdk.NewNetworkSpaceKey(self.config.HostName, "main")
	// what the app's own server picker writes for a server that isn't ours
	space := manager.UpdateNetworkSpaceValues(key, &sdk.NetworkSpaceValues{NetExposeServerIps: true, NetExposeServerHostNames: true,
		LinkHostName: self.config.HostName, SessionOnlyNetworkCredential: self.start.sessionOnly, Wallet: self.start.wallet,
		SsoGoogle: self.start.google, ApiUrl: self.config.ApiUrl, PlatformUrl: self.config.PlatformUrl})
	if space == nil {
		return errors.New("no network space")
	}
	manager.SetActiveNetworkSpace(space)
	self.stateLock.Lock()
	self.space = space
	self.stateLock.Unlock()
	local := space.GetAsyncLocalState().GetLocalState()
	if local.GetByClientJwt() == "" {
		return nil
	}
	if self.start.sessionOnly {
		// a phone's comes back with its device
		space.RestoreApiAuthorization()
	}
	return self.signedIn()
}

type signUpArgs struct {
	Name        string `json:"name"`
	NetworkName string `json:"network_name"`
	Address     string `json:"address"`
	Password    string `json:"password"`
}

// The sign-up screen's Continue: a new account, whose code is on its way to the address.
func (self *app) signUp(args []json.RawMessage) (any, error) {
	form, err := argument[signUpArgs](args)
	if err != nil {
		return nil, err
	}
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.NetworkCreateResult]) {
		self.space.GetApi().NetworkCreate(&sdk.NetworkCreateArgs{UserName: form.Name, NetworkName: form.NetworkName, UserAuth: form.Address,
			Password: form.Password, Terms: true, VerifyOtpNumeric: true}, callback)
	})
	if err != nil {
		return nil, err
	}
	if result.Error != nil {
		return nil, errors.New(result.Error.Message)
	}
	if result.VerificationRequired == nil || result.Network == nil || result.Network.NetworkId == nil {
		return nil, errors.New("the new account asks for no code")
	}
	return result.Network.NetworkId, nil
}

type verifyArgs struct {
	Address string `json:"address"`
	Code    string `json:"code"`
}

// The code's screen: the person is signed in, and their device and Sidecar open.
func (self *app) verify(args []json.RawMessage) error {
	form, err := argument[verifyArgs](args)
	if err != nil {
		return err
	}
	api := self.space.GetApi()
	verified, err := awaitApi(func(callback connect.ApiCallback[*sdk.AuthVerifyResult]) {
		api.AuthVerify(&sdk.AuthVerifyArgs{UserAuth: form.Address, VerifyCode: form.Code}, callback)
	})
	if err != nil {
		return err
	}
	if verified.Error != nil {
		return errors.New(verified.Error.Message)
	}
	if verified.Network == nil || verified.Network.ByJwt == "" {
		return errors.New("the code signs nobody in")
	}
	return self.enter(verified.Network.ByJwt)
}

type signInArgs struct {
	Address  string `json:"address"`
	Password string `json:"password"`
}

// The sign-in screen's Continue, for a person who has an account: its address, and its password on the next page.
func (self *app) signIn(args []json.RawMessage) error {
	form, err := argument[signInArgs](args)
	if err != nil {
		return err
	}
	api := self.space.GetApi()
	known, err := awaitApi(func(callback connect.ApiCallback[*sdk.AuthLoginResult]) {
		api.AuthLogin(&sdk.AuthLoginArgs{UserAuth: form.Address}, callback)
	})
	if err != nil {
		return err
	}
	if known.Error != nil {
		return errors.New(known.Error.Message)
	}
	byJwt, err := self.passwordSignsIn(form)
	if err != nil {
		return err
	}
	return self.enter(byJwt)
}

func (self *app) passwordSignsIn(form *signInArgs) (byJwt string, err error) {
	signedIn, err := awaitApi(func(callback connect.ApiCallback[*sdk.AuthLoginWithPasswordResult]) {
		self.space.GetApi().AuthLoginWithPassword(&sdk.AuthLoginWithPasswordArgs{UserAuth: form.Address, Password: form.Password, VerifyOtpNumeric: true}, callback)
	})
	if err != nil {
		return "", err
	}
	if signedIn.Error != nil {
		return "", errors.New(signedIn.Error.Message)
	}
	if signedIn.Network == nil || signedIn.Network.ByJwt == "" {
		return "", errors.New("the password signs nobody in")
	}
	return signedIn.Network.ByJwt, nil
}

// Where the app keeps no sign-in to the account on disk, it asks for it once per start, before the first page that needs it.
// linux MainWindow.cpp: WithAccountSignIn, windows MainWindow.xaml.cpp
func (self *app) signInToAccount(args []json.RawMessage) (asked bool, err error) {
	if !self.start.sessionOnly || self.space.GetApi().HasNetworkCredential() {
		return false, nil
	}
	form, err := argument[signInArgs](args)
	if err != nil {
		return false, err
	}
	byJwt, err := self.passwordSignsIn(form)
	if err != nil {
		return true, err
	}
	if kept := self.space.KeepAccountSignIn(byJwt); kept != sdk.AccountSignInKept {
		return true, fmt.Errorf("the sign-in to the account isn't kept: %s", kept)
	}
	return true, nil
}

// The person's sign-in to one of their networks: it is kept, the app has a client of its own there, and the device and
// Sidecar open.
func (self *app) enter(byJwt string) error {
	api, local := self.space.GetApi(), self.space.GetAsyncLocalState().GetLocalState()
	api.SetByJwt(byJwt)
	if err := local.SetByJwt(byJwt); err != nil {
		return err
	}
	client, err := awaitApi(func(callback connect.ApiCallback[*sdk.AuthNetworkClientResult]) {
		api.AuthNetworkClient(&sdk.AuthNetworkClientArgs{DeviceDescription: "a person's " + self.config.App, DeviceSpec: self.config.App,
			AdminRefused: self.start.adminRefused}, callback)
	})
	if err != nil {
		return err
	}
	if client.Error != nil {
		return errors.New(client.Error.Message)
	}
	if client.ByClientJwt == "" || self.start.adminRefused && !client.AdminRefused {
		return errors.New("the account gave the app no client it takes")
	}
	if err := local.SetByClientJwt(client.ByClientJwt); err != nil {
		return err
	}
	return self.signedIn()
}

// The app signs its person out of itself, once the page of the sign-out is done with their Sidecar
// (SidecarSignOutViewController). android MainApplication.kt: logoutInternal
func (self *app) signedOut() error {
	self.stateLock.Lock()
	running, shell, device := self.running, self.shell, self.device
	self.running, self.shell, self.device = nil, nil, nil
	self.views = map[int64]reflect.Value{}
	self.stateLock.Unlock()
	if running == nil {
		return errors.New("nobody is signed in")
	}
	running.signedOut()
	shell.Close()
	device.Close()
	api := self.space.GetApi()
	_, signOutErr := awaitApi(func(callback connect.ApiCallback[*sdk.SessionSignOutResult]) { api.SignOut(callback) })
	logoutErr := self.space.GetAsyncLocalState().GetLocalState().Logout()
	api.SetByJwt("")
	return errors.Join(signOutErr, logoutErr)
}

// Account > Profile: the network's name as the server has it.
func (self *app) networkName() (string, error) {
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.GetNetworkUserResult]) {
		self.space.GetApi().GetNetworkUser(callback)
	})
	if err != nil {
		return "", err
	}
	if result.Error != nil {
		return "", errors.New(result.Error.Message)
	}
	return result.NetworkUser.NetworkName, nil
}

// Account > Profile: a new name, and the server's words where it takes none. android ProfileViewModel.kt, windows and linux
// AccountPage.cpp, apple UrApiService.swift: changeNetworkName
func (self *app) renameNetwork(args []json.RawMessage) (refusal string, err error) {
	name, err := argument[string](args)
	if err != nil {
		return "", err
	}
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.ChangeNetworkNameResult]) {
		self.space.GetApi().ChangeNetworkName(&sdk.ChangeNetworkNameArgs{NewName: *name}, callback)
	})
	if err != nil {
		return "", err
	}
	if result.Error != nil {
		return result.Error.Message, nil
	}
	return "", nil
}

// What an app keeps free for its device: DeviceManager.kt, DEVICE_MEMORY_TARGET_BYTE_COUNT of the default profile.
const androidDeviceMemoryByteCount = 32 * 1024 * 1024

func (self *app) signedIn() error {
	api, local := self.space.GetApi(), self.space.GetAsyncLocalState().GetLocalState()
	var device sdk.Device
	var err error
	if self.start.localDevice {
		device, err = sdk.NewDeviceLocalWithMemoryTarget(self.space, local.GetByClientJwt(), "a person's "+self.config.App, self.config.App,
			"alone", local.GetInstanceId(), false, nil, androidDeviceMemoryByteCount)
	} else {
		device, err = sdk.NewDeviceRemoteWithDefaults(self.space, local.GetByClientJwt(), local.GetInstanceId())
	}
	if err != nil {
		return fmt.Errorf("the device: %w", err)
	}

	// android SdkSidecarShell.kt, apple SidecarShellController.swift, windows SdkHost.cpp: OpenSidecarShell, linux sidecar/Host.cpp: Ready.
	// A build that people have has no developer switch, so the shell opens by the server's word alone
	shell := api.OpenSidecarShellViewController()
	shell.AddListener(self)
	shell.SetBuild(false)
	shell.SetForeground(!self.config.Behind)
	shell.Start()
	shell.RefreshAvailability()

	var running runningSidecar
	if self.start.hostClass != "" {
		running, err = self.openHost(shell, device)
	} else {
		running = &daemonSidecar{api: api, local: local, shell: shell, opener: &pageOpener{app: self}}
	}
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.device, self.shell, self.running = device, shell, running
	self.ShellChanged()
	return nil
}

// A phone's Sidecar, or the Mac's: in the app's own process.
type hostSidecar struct {
	host *sdk.SidecarAppHost
	// it sleeps behind another app, but for what its system gives it time for (phone.go)
	phone bool
}

func (self *app) openHost(shell *sdk.SidecarShellViewController, device sdk.Device) (runningSidecar, error) {
	self.stateLock.Lock()
	host := self.host
	self.stateLock.Unlock()
	if host != nil {
		// the app has one for as long as it runs: the next sign-in goes into it
		host.SetShell(shell)
		host.SetDevice(device)
		return &hostSidecar{host: host, phone: !self.start.keepRunning}, nil
	}
	keys, err := newKeyStore(filepath.Join(self.config.Directory, "keys"))
	if err != nil {
		return nil, err
	}
	presence, err := newPresenceKeys(filepath.Join(self.config.Directory, "chip"), self.ask)
	if err != nil {
		return nil, err
	}
	settings := sdk.DefaultSidecarAppHostSettings()
	settings.StateRoot = filepath.Join(self.config.Directory, self.start.stateDirectory)
	settings.HostClass = self.start.hostClass
	settings.KeepRunning = self.start.keepRunning
	if err := os.MkdirAll(settings.StateRoot, 0o700); err != nil {
		return nil, err
	}
	host = sdk.NewSidecarAppHost(settings, keys, sdk.NewSidecarPresenceKeySigners(presence))
	host.SetLocale("en")
	if self.start.personUnlock {
		host.SetPersonUnlock(presence)
	}
	self.serveBrowsers(host)
	host.SetConnectHost(&connectBrowser{app: self})
	var autoFill *fillHost
	if self.start.autoFill {
		if autoFill, err = newFillHost(self.config.Directory, self.ask); err != nil {
			return nil, err
		}
		host.SetFillHost(autoFill)
	}
	check, err := openSafetyCheck()
	if err != nil {
		return nil, err
	}
	host.SetSafetyClassifierHost(check)
	host.SetShell(shell)
	host.SetDevice(device)
	host.SetUserUnlocked(true)
	host.SetForeground(!self.config.Behind)
	if !self.start.keepRunning {
		// a phone's person lets the app show its notices, which the app says as it starts and each time it comes to the front
		allowNotices(host)
		tellTimeZone(host)
		host.SetGivenFolderHost(phoneFolders{})
	}
	self.stateLock.Lock()
	self.host, self.autoFill = host, autoFill
	self.stateLock.Unlock()
	return &hostSidecar{host: host, phone: !self.start.keepRunning}, nil
}

func (self *hostSidecar) handle() any { return self.host }

func (self *hostSidecar) sidecar() *sdk.Sidecar {
	return self.host.GetSidecar(self.host.GetSnapshot().SessionId)
}

func (self *hostSidecar) snapshot() any { return self.host.GetSnapshot() }

func (self *hostSidecar) foreground(on bool) {
	self.host.SetForeground(on)
	if self.phone && !on {
		goOnBehind(self.host)
	}
}

// The host listens to the shell itself.
func (self *hostSidecar) shellIs(open bool) {}

func (self *hostSidecar) signedOut() {
	self.host.SetDevice(nil)
	self.host.SetShell(nil)
}

func (self *hostSidecar) close() error {
	closed := make(resultCallback, 1)
	self.host.CloseWithCallback(closed)
	select {
	case <-closed:
		return nil
	case <-time.After(30 * time.Second):
		return errors.New("the app's Sidecar has not closed")
	}
}

// Windows' and Linux's: ur's daemon in the app's own process (in_app.go), or the person's own ur where one runs. It is there
// while the shell is open: windows Sidecar/Core/Gate.h, linux sidecar/Host.cpp: SetOpen.
type daemonSidecar struct {
	api   *sdk.Api
	local *sdk.LocalState
	shell *sdk.SidecarShellViewController
	// opens a sign-in's page in the person's browser
	opener *pageOpener

	stateLock sync.Mutex
	daemon    *sdk.SidecarDaemon
	events    sdk.Sub
	signedOff bool
}

func (self *daemonSidecar) shellIs(open bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	switch {
	case open && self.daemon == nil && !self.signedOff:
		settings := sdk.DefaultSidecarDaemonSettings()
		settings.InApp = true
		self.daemon = self.api.OpenSidecarDaemon(self.local, nil, settings)
		self.events = self.daemon.AddListener(self)
		self.OnSidecarDaemonChanged()
	case !open:
		self.closeWithLock()
	}
}

func (self *daemonSidecar) closeWithLock() {
	if self.daemon == nil {
		return
	}
	// the shell reads nobody's Sidecar before this one ends
	self.shell.AttachSidecar(nil)
	self.events.Close()
	self.daemon.Close()
	self.daemon, self.events = nil, nil
}

func (self *daemonSidecar) OnSidecarDaemonChanged() {
	go func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.daemon != nil {
			sidecar := self.daemon.GetSidecar()
			if sidecar != nil {
				// before any page asks whether a sign-in can begin
				sidecar.SetPageOpener(self.opener)
			}
			self.shell.AttachSidecar(sidecar)
		}
	}()
}

func (self *daemonSidecar) opened() *sdk.SidecarDaemon {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.daemon
}

func (self *daemonSidecar) handle() any {
	if daemon := self.opened(); daemon != nil {
		return daemon
	}
	return nil
}

func (self *daemonSidecar) sidecar() *sdk.Sidecar {
	if daemon := self.opened(); daemon != nil {
		return daemon.GetSidecar()
	}
	return nil
}

func (self *daemonSidecar) snapshot() any {
	if daemon := self.opened(); daemon != nil {
		return daemon.GetSnapshot()
	}
	return map[string]string{"state": "closed"}
}

func (self *daemonSidecar) foreground(on bool) {}

// linux SdkHost.cpp and windows SdkHost.cpp: Logout
func (self *daemonSidecar) signedOut() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.signedOff = true
	self.closeWithLock()
}

func (self *daemonSidecar) close() error {
	self.signedOut()
	return closeInApp()
}

func closeInApp() error {
	if !sdk.CloseSidecarInApp(sdk.SidecarInAppCloseMillis) {
		return errors.New("the app's daemon has not ended")
	}
	return nil
}

func (self *app) standing() any {
	self.stateLock.Lock()
	running := self.running
	self.stateLock.Unlock()
	if running == nil {
		return nil
	}
	return running.snapshot()
}

func (self *app) foreground(on bool) {
	self.stateLock.Lock()
	shell, running := self.shell, self.running
	self.stateLock.Unlock()
	if running != nil {
		shell.SetForeground(on)
		running.foreground(on)
	}
	if running != nil && on {
		// android SidecarAppGate.kt: follow, apple SidecarShell.swift: setForeground, windows Sidecar/Core/Gate.h, linux MainWindow.cpp
		shell.RefreshAvailability()
	}
}

// The person quits the app.
func (self *app) quit() error {
	self.stateLock.Lock()
	running, shell, device, host := self.running, self.shell, self.device, self.host
	self.stateLock.Unlock()
	switch {
	case running == nil && host != nil:
		return (&hostSidecar{host: host}).close()
	case running == nil && self.start.hostClass == "":
		return closeInApp()
	case running == nil:
		return nil
	}
	err := running.close()
	shell.Close()
	device.Close()
	return err
}
