//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_page_js.go -- the sidecar screens' controllers in ur.io's page Worker,
// which has the core in its own process. sdk.wasm has none, and there a Sidecar
// is the extension's port to a daemon (sidecar_remote_js.go).

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// What a js Sidecar has of the page's Worker.
type sidecarPageCore struct {
	// tells the open controllers of an act that changed what the record shows (sidecar_record_news.go)
	recordNews sidecarRecordNews
	core       *sidecar.Sidecar
	// a test's in place of the core's, which only a sidecar_testhooks build can set
	// (sidecar_harness_page_testhooks.go)
	harness     *sidecar.Harness
	disclosures *sidecarDisclosureMemory
	// none: the core has the page's log (sidecar_support_page_js.go)
	supportLog *sidecarSupportLog
	// the set-ups that the pages of this Sidecar began, as on Sidecar elsewhere
	setUps    sidecarSetUpsAtWork
	localWork sync.WaitGroup
	// each made at its first call (sidecarComputeWrapperOf)
	programs   *SidecarPrograms
	redactions *SidecarRedactions
	plans      *SidecarPlans
	calendar   *SidecarCalendar
	cloudSetup *SidecarCloudSetup
	// the pages of the clouds' sign-ins (sidecar_cloud_host_page.go)
	cloudSignIns sidecarCloudPageSignIns
	// the browser's own key, nil for none, set before a controller opens
	presence SidecarPagePresence
	// the page's own way to the network's API, nil for none, set before a controller
	// opens
	network SidecarPageNetwork
	// the Worker's way to its other program, nil for none, set before a controller opens
	whole SidecarPageWhole
	// what the Worker's agents ask the person to type in private, nil where they are
	// asked nothing here, set before a controller opens
	inputs *SidecarPageInputs
	// the tunings the page runs, nil where it runs none, set before a controller opens
	tunings *SidecarPageTunings
	// the Worker's remote control, nil where it has none, and this Sidecar's views by
	// it (sidecar_harness_page.go)
	harnesses    sidecar.HarnessPageRemote
	harnessViews *sidecarManagedHarnesses
	// the editor's listeners. No picker is a platform's here (sidecar_file_editor_page.go)
	fileUi sidecarFileUi
	// they end with the Sidecar's ctx
	pageFiles *sidecarPageFiles
	// its controllers are of the key origin's own sheets, and show the person what a
	// login holds (NewSidecarOfPageFrame)
	framed bool
	// the file links that this page serves, nil before its first use (sidecar_file_links_source_js.go)
	pageFileShares *sidecar.SidecarPageFileShares
	// the Worker's room for the files of a readable copy, nil for none, set before a
	// controller opens (sidecar_takeout_source_js.go)
	pageTakeout SidecarPageTakeout
	// the public names' sign-in, made at its first call
	tlsSignIn *SidecarTlsSignIn
	sidecarPageMail
	// who the Team's people are, as the page says it (sidecar_team_page_names.go)
	teamNames sidecarTeamPageNames
}

// The key that this browser's authenticator holds for the device, which the page's
// Worker reaches through ur.io's page. Safe for concurrent use.
type SidecarPagePresence interface {
	Held() bool
	// Asks the person for the key, in the key origin's own sheet, before that sheet
	// shows a secret or does what the apps ask the device's unlock for: nil once they
	// gave it. It signs nothing. Refused for the page's own screens.
	Unlock(ctx context.Context) error
	// a check for the acts of one call: it asks the person until ctx ends
	// save names what the act saves for the person's agents (sidecar.HarnessSave), and
	// is empty for any other. accepts names the provider whose disclosure is accepted
	// with it, untrusted, and is empty for none.
	Check(ctx context.Context, save string, accepts string) sidecar.SidecarPresenceCheck
	// Asks for the person's press in the key origin's own sheet, which says facts, for
	// an act that takes no key and that the page can't vouch for: nil once it came.
	Press(ctx context.Context, save string, facts []*sidecar.ApprovalLine) error
}

// Wrapped by what SidecarPageNetwork answers for a request that never left: nothing was done.
var ErrSidecarPageNetworkUnsent = errors.New("the page was not asked")

// The requests to the network's API that the person's own sign-in has to make, which
// stays in ur.io's page. Safe for concurrent use.
type SidecarPageNetwork interface {
	// Has the page send the request that name stands for, one of the frame's closed
	// list (networkAsks in sidecar.ur.io's loader.js), with body, nil for none. The
	// status and the body are what the page says that the API answered, unsigned, a
	// refusal's too. An error of a change leaves open whether it was made, but for
	// ErrSidecarPageNetworkUnsent.
	Ask(ctx context.Context, name string, body []byte) (int, []byte, error)
}

var errSidecarPageRemote = errors.New("the page's sidecar has no daemon")

// A Sidecar over the page Worker's core, to open the screens' controllers from.
// They end with ctx or its Close, neither of which closes the core.
func NewSidecarOfPage(ctx context.Context, core *sidecar.Sidecar) *Sidecar {
	return newSidecarOfPage(ctx, core, false)
}

// The same, for the controllers of the sheets that the key origin's own frame draws
// (page_views.json's frame_only). They may hold what a login holds, so nothing of them
// goes to ur.io's page: its Worker opens them for the frame alone.
func NewSidecarOfPageFrame(ctx context.Context, core *sidecar.Sidecar) *Sidecar {
	return newSidecarOfPage(ctx, core, true)
}

func newSidecarOfPage(ctx context.Context, core *sidecar.Sidecar, framed bool) *Sidecar {
	cancelCtx, cancel := context.WithCancel(ctx)
	remoteSettings := defaultSidecarRemoteSettings()
	self := &Sidecar{
		ctx:             withSidecarStorageFailure(sidecarViewUseContext(cancelCtx, core), core, nil),
		cancel:          cancel,
		settings:        DefaultSidecarSettings(),
		sidecarPageCore: sidecarPageCore{core: core, framed: framed, pageFiles: newSidecarPageFiles(defaultSidecarPageFilesSettings())},
		events:          make(chan *SidecarEvent, remoteSettings.EventQueueSize),
		listeners:       map[int]SidecarEventListener{},
		// it answers as one whose daemon is gone, and nothing dials
		remote: newSidecarRemoteBackend(cancelCtx, func(ctx context.Context) (sidecarControlChannel, error) {
			return nil, errSidecarPageRemote
		}, remoteSettings, nil, nil),
	}
	context.AfterFunc(cancelCtx, self.pageFiles.close)
	if core != nil {
		if !framed {
			// one for the core: the page's screens save what its agents follow
			core.SetHarnessSavePresence(self.pageSavePresence)
			core.SetHarnessSavePress(self.pageSavePress)
		}
		// the callback does not block: a full queue drops the event, and a screen
		// reads where things stand
		remove := core.AddEventCallback(func(event sidecar.SidecarEvent) {
			select {
			case self.events <- newSidecarEventOf(&event):
			default:
			}
		})
		context.AfterFunc(cancelCtx, remove)
		go self.deliver()
	}
	return self
}

// Gives the screens' acts the browser's own key. Set it before the first of them
// opens.
func (self *Sidecar) SetPagePresence(presence SidecarPagePresence) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.presence = presence
}

// Gives the screens the page's own way to the network's API. Set it before the first
// of them opens.
func (self *Sidecar) SetPageNetwork(network SidecarPageNetwork) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.network = network
}

// Nil where the page makes no request.
func (self *Sidecar) pageNetwork() SidecarPageNetwork {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.network
}

func (self *Sidecar) pagePresence() SidecarPagePresence {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.presence
}

func (self *Sidecar) pagePresenceHeld() bool {
	presence := self.pagePresence()
	return presence != nil && presence.Held()
}

// The check for a controller that is given one as it opens, whose view ends with ctx.
// It asks the key that the browser holds at the act, and signs nothing in a browser
// that has none by then. An act whose view has ended asks nothing any more, and what it
// had asked is not signed: another view would show the question as its own.
func (self *Sidecar) PagePresenceCheck(ctx context.Context) sidecar.SidecarPresenceCheck {
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		presence := self.pagePresence()
		if presence == nil {
			return nil, errSidecarPresenceNoSigner
		}
		check := presence.Check(ctx, "", "")
		if check == nil {
			return nil, errSidecarPresenceNoSigner
		}
		return check(message)
	}
}

// The person's approval of a request that this browser filed itself, by the passkey that
// it holds for the device. Every other request is decided on the approvals' own screen.
// The core refuses a requestSha256 that isn't the waiting request's.
func (self *Sidecar) approvePageRequest(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error {
	core, _ := self.viewBackends()
	if core == nil {
		return errSidecarViewUnavailable
	}
	approver, err := core.ApprovalApprover()
	if err != nil {
		return err
	}
	err = approver.ForHost(sidecar.ApprovalHostAppLocal).Decide(ctx, approvalId, &sidecar.SidecarRequestDecision{
		Decision: sidecar.SidecarDecisionApprove, RequestSha256: requestSha256, OwnRequest: true,
	}, sidecar.SidecarActConfirmed, self.PagePresenceCheck(ctx))
	if errors.Is(err, sidecar.ErrPagePresenceSession) {
		// the prompt was closed, or nobody answered it: nothing is signed
		return errSidecarPresenceRefused
	}
	return err
}

// How long the person has for the passkey that starts an enclave. Closing the page ends
// it sooner.
const sidecarPageApproveTimeout = 5 * time.Minute

// The network's enclaves for one act on a screen, which ends with ctx. What it signs
// takes the browser's passkey, asked while that screen is shown, and so does the
// approval that a start needs.
func (self *Sidecar) pageEnclaves(ctx context.Context) *SidecarEnclaves {
	args := self.computeArgs()
	ask := sidecarEnclaveAsk(self.approvePageRequest, sidecarPageApproveTimeout)
	args.ctx = sidecar.WithEnclaveAsk(ctx, ask)
	args.presence = sidecarStandingCheckOf(ctx, self)
	enclaves := newSidecarEnclaves(args)
	enclaves.askPerson = ask
	return enclaves
}

// The core's state: locked, unenrolled, offline, online or revoked.
func (self *Sidecar) GetState() string {
	if self.core == nil || self.ctx.Err() != nil {
		return sidecarRemoteStateUnenrolled
	}
	return string(self.core.Status().State)
}

// The state's reason, empty where the state has none.
func (self *Sidecar) GetStateReason() string {
	if self.core == nil || self.ctx.Err() != nil {
		return ""
	}
	return string(self.core.Status().Reason)
}

// This browser's sidecar_id, nil before it has one.
func (self *Sidecar) GetSidecarId() *Id {
	if self.core == nil {
		return nil
	}
	identity := self.core.Identity()
	if identity == nil {
		return nil
	}
	return newId([16]byte(identity.SidecarId))
}

// What follows the core's events ends with the Sidecar.
func (self *Sidecar) eventsCtx() context.Context {
	return self.ctx
}

// The core, and no daemon.
func (self *Sidecar) backends() (core *sidecar.Sidecar, remote sidecarBackend) {
	return self.core, nil
}

// See sidecar_team_agents_link.go: the page has no daemon.
func (self *Sidecar) teamAgentsRemote(remote sidecarBackend, _ sidecar.Id, _ time.Duration) sidecarBackend {
	return remote
}

// See sidecar_team_agents_link.go.
func (self *Sidecar) teamAgentsListRemote(remote sidecarBackend, _ time.Duration, _ time.Duration) sidecarBackend {
	return remote
}

// The core of a Sidecar that is open, none of one that closed. Called with
// stateLock held.
func (self *Sidecar) openBackendsWithLock() (*sidecar.Sidecar, sidecarBackend) {
	if self.closed {
		return nil, nil
	}
	return self.core, nil
}

// What a compute wrapper calls: the page's core, and no daemon.
type sidecarComputeArgs struct {
	ctx    context.Context
	local  *sidecar.Sidecar
	remote sidecarBackend
	// the browser's own key for an act this device signs, nil for none
	presence sidecar.SidecarPresenceCheck
}

// See sidecar.go's.
func (self *Sidecar) computeArgs() *sidecarComputeArgs {
	return &sidecarComputeArgs{ctx: self.ctx, local: self.core}
}

// See sidecar_close.go's. Its Close leaves the core open, and so waits for none.
func (self *Sidecar) beginLocalWork() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return false
	}
	self.localWork.Add(1)
	return true
}

// The person's calendars in the page's core. They end with the Sidecar's ctx.
func (self *Sidecar) Calendar() *SidecarCalendar {
	return sidecarComputeWrapperOf(self, &self.calendar, func(args *sidecarComputeArgs) *SidecarCalendar {
		return newSidecarCalendar(args, self)
	})
}

// The person's programs in the page's core. They end with the Sidecar's ctx.
func (self *Sidecar) Programs() *SidecarPrograms {
	return sidecarComputeWrapperOf(self, &self.programs, newSidecarPrograms)
}
