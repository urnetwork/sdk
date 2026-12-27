//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_cloud_host_page.go -- what a machine's setup in the person's own cloud has
// of ur.io's page (owner decision 1427; the core's cloud_program.go). The clouds'
// adapters are another program of the page's Worker, which the core's
// CloudSettings.Host reaches. A sign-in's page is a link that the person opens: a
// program may open no tab by itself, and the page there must not be ur.io's to
// steer. The cloud sends that tab back to the key origin's own page, which hands the
// answer to this Worker alone (sidecar.ur.io's v1/cloud-return.js). Neither the
// answer nor what it holds is ever in a snapshot.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// Has received called once with the address that the tab of the sign-in with key came
// back by, until the answered function is called.
type SidecarPageCloudReturn func(key string, received func(address string)) (stop func())

// Whether AWS's regions are compared here: their round trips can't be told through
// the page's one way out, so a page reads the prices alone (regionPrices).
const sidecarCloudCompares = false

// The page has a way back of its own (ReturnToBrowser), so nobody hands in a link here.
const sidecarCloudTakesLinks = false

// A making that failed ends its sign-in at Google (sidecar's cloud_gcp_revoke.go).
const sidecarCloudSignInEndsWithMaking = true

// A cloud's page that waits for the person.
type sidecarCloudPageSignIn struct {
	cloudId   string
	address   string
	expiresAt time.Time
	// the person left it
	leave context.CancelFunc
}

// The one sign-in that is open on this page, whoever asked for it: a new machine's, or
// a making's that waits for Amazon's console.
type sidecarCloudPageSignIns struct {
	stateLock sync.Mutex
	// nil where the Worker has no way back
	returned SidecarPageCloudReturn
	open     *sidecarCloudPageSignIn
	changed  chan struct{}
}

// Gives the clouds' sign-ins their way back. Set it before the first controller
// opens.
func (self *Sidecar) SetPageCloudReturn(returned SidecarPageCloudReturn) {
	self.cloudSignIns.stateLock.Lock()
	defer self.cloudSignIns.stateLock.Unlock()
	self.cloudSignIns.returned = returned
}

// How the answer of a sign-in in another tab gets to this Worker, nil where it has no way back. Connected services take
// it too (sidecar_connections_view_source_js.go).
func (self *sidecarCloudPageSignIns) wayBack() SidecarPageCloudReturn {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.returned
}

// Nil where the Worker has no way back.
func (self *Sidecar) cloudSignInHost() sidecarCloudSignInHost {
	if self.cloudSignIns.wayBack() == nil {
		return nil
	}
	return &self.cloudSignIns
}

// What is open, and closed at its next change.
func (self *sidecarCloudPageSignIns) now() (*sidecarCloudPageSignIn, <-chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.changed == nil {
		self.changed = make(chan struct{})
	}
	return self.open, self.changed
}

// Opens signIn in the place of whichever is open, or, where signIn is nil, closes before
// if it still is. The one that goes ends.
func (self *sidecarCloudPageSignIns) set(before *sidecarCloudPageSignIn, signIn *sidecarCloudPageSignIn) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if signIn == nil && self.open != before {
		return
	}
	if self.open != nil {
		self.open.leave()
	}
	self.open = signIn
	if self.changed != nil {
		close(self.changed)
		self.changed = nil
	}
}

// See sidecarCloudSignInHost. It ends with ctx, at the sign-in's lapse, when the person
// leaves it, and when another one takes its place.
func (self *sidecarCloudPageSignIns) openCloudSignIn(ctx context.Context, start *sidecar.CloudSignInStart, loopback bool) (string, error) {
	returned := self.wayBack()
	key := start.ReturnKey()
	if returned == nil || key == "" {
		return "", errSidecarCloudNoHost
	}
	expiresAt := time.UnixMilli(start.ExpiresMs)
	waitCtx, leave := context.WithDeadline(ctx, expiresAt)
	defer leave()
	answers := make(chan string, 1)
	stop := returned(key, func(address string) {
		select {
		case answers <- address:
		default:
		}
	})
	defer stop()
	signIn := &sidecarCloudPageSignIn{cloudId: start.Cloud, address: start.Url, expiresAt: expiresAt, leave: leave}
	self.set(nil, signIn)
	defer self.set(signIn, nil)
	select {
	case address := <-answers:
		return address, nil
	case <-waitCtx.Done():
		return "", errSidecarCloudSignInLeft
	}
}

// The setup of machines in the person's own cloud, on the page's core. It ends with the
// Sidecar's ctx.
func (self *Sidecar) CloudSetup() *SidecarCloudSetup {
	return sidecarComputeWrapperOf(self, &self.cloudSetup, func(args *sidecarComputeArgs) *SidecarCloudSetup {
		setup := newSidecarCloudSetup(args, self)
		context.AfterFunc(args.ctx, setup.close)
		return setup
	})
}

// The core's wizard over the clouds' program, which has the device's keys for the
// machines from the Worker. No app sets hardware here.
func sidecarCloudLocalWizard(local *sidecar.Sidecar, _ sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
	host, err := local.CloudHost()
	if err != nil {
		return nil, err
	}
	return local.NewCloudWizardOn(host)
}

// Where the network's store is, nil without a core.
func (self *Sidecar) cloudStoreStatus(ctx context.Context) *SidecarStorageStatus {
	core, _ := self.viewBackends()
	if core == nil {
		return nil
	}
	return sidecarStorageStatusOf(core.StorageStatus())
}

// See sidecarCloudCompares.
func (self *SidecarCloudSetup) regionPrices(spec SidecarCloudSpec) ([]byte, error) {
	return nil, errSidecarRemoteNoMethod
}

// A page has no daemon that signs in for it.
type sidecarCloudRemoteSignIn struct{}

func (self *sidecarCloudCoreSource) signInRemote() (sidecarBackend, SidecarPageOpener, bool) {
	return nil, nil, false
}

func (self *sidecarCloudCoreSource) projectsRemote(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, paged func(open func() bool, opened bool)) (*sidecarCloudProjects, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarCloudCoreSource) signInToRemote(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, stackId sidecar.Id, paged func(open func() bool, opened bool)) error {
	return errSidecarViewUnavailable
}

func (self *sidecarCloudCoreSource) takeRemoteSignIn(signInId string) *sidecarCloudRemoteSignIn {
	return nil
}

func (self *sidecarCloudCoreSource) pickProjectRemote(ctx context.Context, signIn *sidecarCloudRemoteSignIn, projectId string) (string, error) {
	return "", errSidecarViewUnavailable
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) leaveSignIn(signInId string) {
	setup, err := self.setup()
	if err != nil {
		return
	}
	if id, err := sidecar.ParseId(signInId); err == nil {
		setup.leaveProjects(id)
	}
}

// See device_local.go's.
func cloneId(id *Id) *Id {
	if id == nil {
		return nil
	}
	cloned := *id
	return &cloned
}

// The key origin asks for the passkey in the core's own steps.
func sidecarCloudLettingIn(owner *Sidecar, ctx context.Context) context.Context {
	return ctx
}

// Why the person's yes to an act in their cloud is missing: SidecarSaveNoKey or SidecarSaveNotConfirmed, "" where it isn't
// what stopped it. The core asks for it here (sidecar's cloud_confirm.go).
func sidecarCloudKeyReason(err error) string {
	return sidecarSaveKeyReason(err)
}
