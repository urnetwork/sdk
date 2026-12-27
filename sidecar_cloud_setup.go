//go:build !ios_extension && (!js || sidecar_page)

// The cloud setup wizard's calls for the apps (owner decision 817; §18.5's CloudSetup(), D-SDK-38, D-SDK-39;
// DESIGN-UI.md CL1 to CL10; STORAGE-814 T73): resources in the person's own Google Cloud project or AWS account, billed
// by that cloud and never through the compute balance. The local backend runs the root's wizard (cloud_wizard.go) on
// the in-process core; the remote one calls ur daemon's cloud.* methods (the root's daemon_cloud.go), so a desktop app
// drives the wizard its daemon runs, which then keeps the credential.
//
//	Clouds(callback)                 the wizard's offers as JSON (sidecar.CloudOffer): each cloud with its kinds, the
//	                                 regions of each kind, its sizes and whether its adapter signs in on this device;
//	                                 remote: cloud.clouds
//	SignIn(cloud, callback)          the app's act through its SidecarConnectHost: the wizard's sign-in begun
//	                                 (cloud.sign_in_begin), its page opened with the host's Open, and what the page
//	                                 handed back given to the wizard (cloud.sign_in_end), which keeps this device's
//	                                 credential; Value: the project or account the credential names, nothing else of it
//	SignInTo(resourceId, callback)   the same for a stack another of the person's devices made, CL10's "Sign in here":
//	                                 v1 shares no credential between devices (QD-1670), so each device signs in itself
//	Projects(callback)               Google sign-in and the projects it offers, with their billing flags
//	SignInProject(id, project, cb)   the person's choice on that sign-in
//	Plan(spec, callback)             the wizard's plan and the cloud's price, kept here under a new PlanId for Create
//	Create(planId, listener)         the person's confirmed act on the plan, with a new id at the first callback
//	Resume(resourceId, listener)     reattach by that id after a restart. Poll cloud.status while the wizard runs
//	                                 and resume a stopped creation with a confirmed cloud.create
//	Resource(resourceId, callback)   one stack's record and its VM's state (cloud.status), CL10's read
//	Status(callback)                 each stack with a credential on this device (cloud.stacks)
//	Start, Stop, Resize, Delete      the person's acts, confirmed: cloud.start, cloud.stop, cloud.resize and
//	                                 cloud.delete (Delete's withStore the person's "Delete the store too"). An
//	                                 enclave's Start is its next incarnation, whose steps Resume follows
//	Update(resourceId, callback)     the person's act: an enclave moved to the newest image (cloud.update), its steps
//	                                 followed by Resume; CLOUD_SIGN_IN until SignInTo's sign-in on this device
//	SetCloudKeyHost(host)            the app's hardware key (the Secure Enclave, StrongBox) for each stack's key, which
//	                                 the local wizard's keyring then uses in place of a software key; the remote
//	                                 backend's daemon keeps its own (sidecar_cloud_key.go)
//
// There is no Share: v1 shares no cloud credential between devices (QD-1670, the 2026-12-02 simplification, and the
// second pass's entry 25), so CL10's "Get access from" is not built and every device signs in itself.
//
// A refusal keeps its code: the engine's CloudError, or the daemon's refusal, whose text is the same "CLOUD_X: reason",
// so either backend answers one text and SidecarResult.Code carries the code. No result, reply, listener call or error
// carries the kept credential's identifiers, a sign-in's token or the VM's invite (I-7): the wizard's replies hold
// none, and SignIn hands on only the account. Nothing here runs in the VPN extension or for an MCP tool or hook (the
// daemon refuses every cloud method outside a control session). ur.io's page runs the wizard on its own core, with its
// own way to a sign-in's page (sidecar_cloud_host_page.go); no other js build has it. Safe for concurrent use.

package sdk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The cloud setup wizard's calls on one Sidecar (the file's comment). Made once per Sidecar, at CloudSetup()'s first
// call; safe for concurrent use.
type SidecarCloudSetup struct {
	// the Sidecar's ctx and backends, which its methods call
	args *sidecarComputeArgs
	// the Sidecar, for the browser seam its app set (SetConnectHost); nil in a test that sets none
	owner    *Sidecar
	settings *sidecarCloudSetupSettings
	// Makes the local core's wizard over the hardware key store, nil for a software key; nil on the remote backend.
	// Tests set their own.
	localWizard func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error)
	// The wait between polls of a running create or resumes of one awaiting admission.
	after func(d time.Duration) <-chan time.Time
	// The clock a plan's lifetime and its PricedMillis read.
	now func() time.Time
	// The creates' goroutines, which a test waits out; Close ends them and waits for none.
	running sync.WaitGroup

	stateLock sync.Mutex
	// the local wizard, made at its first use and dropped when the key host changes
	wizard  *sidecar.CloudWizard
	keyHost SidecarCloudKeyHost
	// the plans Plan answered, by PlanId, until Create takes one or it lapses
	plans map[sidecar.Id]*sidecarCloudPlanned
	// The choices the app can make on each open sign-in, with no token or redirect.
	pickers map[sidecar.Id]*sidecarCloudProjects
	// each running Create's end, closed with the Sidecar
	creates map[*sidecarCloudCreate]bool
	// the sign-in that waits for the link of AWS's console
	console *sidecarCloudConsoleWait
	closed  bool
}

// What a create tells the app at each step (§18.5's SidecarCloudListener). App-implemented; called on a Go thread.
type SidecarCloudListener interface {
	// An independent snapshot at each step. The last is running or failed.
	CloudProgress(resource *SidecarCloudResource)
}

// What Plan is asked (§18.5's SidecarCloudSpec). json in the C ABI and js.
type SidecarCloudSpec struct {
	// gcp | aws
	Cloud string `json:"cloud"`
	// indexer | indexer_enclave | agents_enclave
	Kind string `json:"kind"`
	// An agents' enclave's name, one word no other enclave of the member has; empty lets the wizard name it. Refused for
	// the other kinds.
	Name string `json:"name,omitempty"`
	// Community: designate it the store indexer, the store on its persistent disk.
	Store bool `json:"store,omitempty"`
	// An indexer's services (§7.9): mail, mirror, search; none is search alone.
	Services *StringList `json:"services,omitempty"`
	// The cloud's own region or zone name.
	Region string `json:"region"`
	// One of Clouds' sizes for the kind.
	Size string `json:"size"`
	// The persistent data disk; 0 for the cloud's least.
	DiskByteCount int64 `json:"disk_byte_count,omitempty"`
}

// What Create would make, and the cloud's list-price estimate (§18.5's SidecarCloudPlan). json in the C ABI and js.
type SidecarCloudPlan struct {
	// What Create takes, within the plan's lifetime.
	PlanId *Id               `json:"plan_id"`
	Spec   *SidecarCloudSpec `json:"spec"`
	// The project or account the sign-in names; "" where the plan does not know it.
	Account string `json:"account,omitempty"`
	// The cloud's name for the shape.
	MachineType string `json:"machine_type"`
	// The selected family uses sev-snp or tdx. Empty for a plain indexer or an unknown family.
	Confidential string `json:"confidential,omitempty"`
	// An enclave's label (ComputeLabelA1's or ComputeLabelAp's word), who holds its machine and the label's line, each
	// from the policy (CL5). Empty for a plain indexer, and where the policy pins no image for the machine.
	Label      string `json:"label,omitempty"`
	Holder     string `json:"holder,omitempty"`
	Disclosure string `json:"disclosure,omitempty"`
	// The published image or AMI and its version; "" until cloud-images publishes them (incomplete).
	Image string `json:"image,omitempty"`
	// The egress-only path; "" until the adapters say (incomplete).
	EgressPath string `json:"egress_path,omitempty"`
	// The cloud's list-price estimate a month, in millionths of Currency, and its parts; 0 where the cloud gave no price.
	MonthlyMicros int64 `json:"monthly_micros"`
	ShapeMicros   int64 `json:"shape_micros"`
	DiskMicros    int64 `json:"disk_micros"`
	// The machine's own disks, and its public address.
	BootDiskMicros int64 `json:"boot_disk_micros"`
	AddressMicros  int64 `json:"address_micros"`
	// The day of the cloud's prices, as 2026-12-24; "" where the cloud was asked now.
	PricesDate string `json:"prices_date,omitempty"`
	// The engine prices no egress yet: 0, with EgressByteCount 0 (incomplete).
	EgressMicros    int64 `json:"egress_micros"`
	EgressByteCount int64 `json:"egress_byte_count"`
	// The cloud's, USD; "" where it gave no price.
	Currency string `json:"currency,omitempty"`
	// When the list prices were read, in unix milliseconds; 0 where the cloud gave no price.
	PricedMillis int64 `json:"priced_millis"`
}

// Answers Plan once.
type SidecarCloudPlanCallback connect.ApiCallback[*SidecarCloudPlan]

// One resource in the person's cloud (§18.5's SidecarCloudResource). json in the C ABI and js.
type SidecarCloudResource struct {
	// The stack's id, known from the first Create callback.
	ResourceId *Id    `json:"resource_id,omitempty"`
	Cloud      string `json:"cloud"`
	// The project or account; "" until the cloud made the stack.
	Account string `json:"account,omitempty"`
	Region  string `json:"region"`
	// indexer | indexer_enclave | agents_enclave
	Kind          string `json:"kind"`
	Size          string `json:"size"`
	DiskByteCount int64  `json:"disk_byte_count"`
	// creating | running | stopping | stopped | starting | deleted | failed
	State string `json:"state"`
	// creating's: invite | create | boot | enroll | evidence | admit | designate
	Step string `json:"step,omitempty"`
	// A stop the cloud made, in its own words; empty where the cloud says nothing of it.
	Reason string `json:"reason,omitempty"`
	// Once enrolled.
	SidecarId *Id `json:"sidecar_id,omitempty"`
	// The enclave's id when the stack names one.
	EnclaveId *Id `json:"enclave_id,omitempty"`
	// An enclave's label and who holds its machine, in SidecarCloudPlan's words, once a device verified its evidence
	// (CL10).
	Label      string `json:"label,omitempty"`
	Holder     string `json:"holder,omitempty"`
	HoldsStore bool   `json:"holds_store,omitempty"`
	// Whether this device may move the enclave to a newer image (Update).
	UpdateOffered bool `json:"update_offered,omitempty"`
	// Its plan's estimate, for a create this Sidecar ran; 0 otherwise.
	MonthlyMicros int64 `json:"monthly_micros,omitempty"`
	// failed: a CLOUD_ code.
	Code string `json:"code,omitempty"`
	// failed: what went wrong, for a person. Never a credential, a token or an invite.
	Message string `json:"message,omitempty"`

	// creating: Step waits for the person's answer to a request, as an enclave's first one does. Admit says it itself.
	asks bool
}

// Answers Resource once.
type SidecarCloudResourceCallback connect.ApiCallback[*SidecarCloudResource]

// The resources Status lists.
type SidecarCloudResourceList struct {
	exportedList[*SidecarCloudResource]
}

// An empty list.
func NewSidecarCloudResourceList() *SidecarCloudResourceList {
	return &SidecarCloudResourceList{
		exportedList: *newExportedList[*SidecarCloudResource](),
	}
}

// Answers Status once.
type SidecarCloudResourceListCallback connect.ApiCallback[*SidecarCloudResourceList]

// The cloud setup's tunables.
type sidecarCloudSetupSettings struct {
	// How long a plan stays open for Create after Plan answered it: 30 minutes, as the app shows its price before the
	// person confirms.
	PlanLifetime time.Duration
	// The most plans kept at once; the oldest goes first: 16.
	PlanMaxCount int
	// How long an act on a stack (start, stop, resize, delete) or a sign-in's end may run on its own control session:
	// 15 minutes, as a resize stops and starts the VM.
	ActCallTimeout time.Duration
	// How often a running create is polled or one waiting for admission is resumed. Default 5 s.
	CreatePendingInterval time.Duration
	// The hours a month's estimate counts: 730, the clouds' own basis for a monthly price.
	MonthHours int64
}

// The defaults, the only place one is set.
func defaultSidecarCloudSetupSettings() *sidecarCloudSetupSettings {
	return &sidecarCloudSetupSettings{
		PlanLifetime:          30 * time.Minute,
		PlanMaxCount:          16,
		ActCallTimeout:        15 * time.Minute,
		CreatePendingInterval: 5 * time.Second,
		MonthHours:            730,
	}
}

// The daemon's cloud methods, as daemon_cloud.go names them; TestCloudSetupControlWireMatchesTheDaemon holds them to
// that source on the legs that build it. cloud.share is not called: v1 shares nothing (QD-1670).
const (
	sidecarControlMethodCloudClouds      = "cloud.clouds"
	sidecarControlMethodCloudPlan        = "cloud.plan"
	sidecarControlMethodCloudStatus      = "cloud.status"
	sidecarControlMethodCloudStacks      = "cloud.stacks"
	sidecarControlMethodCloudProjects    = "cloud.projects"
	sidecarControlMethodCloudSignInBegin = "cloud.sign_in_begin"
	sidecarControlMethodCloudSignInEnd   = "cloud.sign_in_end"
	sidecarControlMethodCloudCreate      = "cloud.create"
	sidecarControlMethodCloudUpdate      = "cloud.update"
	sidecarControlMethodCloudStart       = "cloud.start"
	sidecarControlMethodCloudStop        = "cloud.stop"
	sidecarControlMethodCloudResize      = "cloud.resize"
	sidecarControlMethodCloudDelete      = "cloud.delete"
	sidecarControlMethodCloudForget      = "cloud.forget"

	sidecarControlMethodStorageEnclave       = "storage.enclave"
	sidecarControlMethodStorageEnclaveUnlock = "storage.enclave.unlock"
)

// The engine's pending values while a card awaits the person's signature (CloudCreateResult.Pending).
const (
	sidecarCloudPendingAdmission = "admission"
	sidecarCloudPendingApproval  = "approval"
)

// The resource states this file names.
const (
	sidecarCloudStateCreating = "creating"
	sidecarCloudStateRunning  = "running"
	sidecarCloudStateDeleted  = "deleted"
	sidecarCloudStateFailed   = "failed"
)

// The engine's create steps in their order (the root's cloud_stack.go).
var sidecarCloudSteps = []string{
	sidecar.CloudStepInvite, sidecar.CloudStepCreate, sidecar.CloudStepBoot, sidecar.CloudStepEnroll,
	sidecar.CloudStepEvidence, sidecar.CloudStepAdmit, sidecar.CloudStepDesignate,
}

var (
	// What CloudSetup answers with neither a local core nor a remote backend: a closed or bare Sidecar.
	errSidecarCloudNoCore = errors.New("cloud setup: this Sidecar has no core, local or remote")
	// The Sidecar closed.
	errSidecarCloudClosed = errors.New("cloud setup: the Sidecar is closed")
	// A request the method cannot take; the text names no value it held.
	errSidecarCloudRequest = errors.New("cloud setup: the request is malformed")
	// No browser seam to run a sign-in's page in: the app sets one with SetConnectHost first.
	errSidecarCloudNoHost = &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "no browser seam: the app sets one with SetConnectHost"}
	// The sign-in's page answered nothing: the person left it.
	errSidecarCloudSignInLeft = &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "the sign-in's page was left"}
	// No plan of that id is open: Create takes a plan Plan answered within its lifetime.
	errSidecarCloudPlanUnknown = &sidecar.CloudError{Code: sidecar.CloudCodeInvalid, Reason: "no such plan is open: plan again"}
)

// What Create needs from a plan, independent of the app's copy.
type sidecarCloudPlanned struct {
	args          *sidecar.CloudPlanArgs
	name          string
	services      []string
	store         bool
	monthlyMicros int64
	expiresAt     time.Time
	// the order plans were made in, for the oldest's eviction
	madeAt time.Time
}

// One running Create's end.
type sidecarCloudCreate struct {
	cancel context.CancelFunc
}

// The params the daemon's methods take, as daemon_cloud.go names them; the daemon reads params strictly.
type sidecarControlCloudStackParams struct {
	Network string      `json:"network,omitempty"`
	StackId *sidecar.Id `json:"stack_id,omitempty"`
	// of cloud.stacks: only the enclaves that can no longer be finished, from the network's record, asking no cloud
	UnfinishedOnly bool `json:"unfinished_only,omitempty"`
}

type sidecarControlCloudPlanParams struct {
	Network string `json:"network,omitempty"`
	sidecar.CloudPlanArgs
}

type sidecarControlCloudCreateParams struct {
	Network string `json:"network,omitempty"`
	sidecar.CloudCreateParams
}

type sidecarControlCloudResizeParams struct {
	Network     string     `json:"network,omitempty"`
	StackId     sidecar.Id `json:"stack_id"`
	Shape       string     `json:"shape"`
	DataDiskGiB int64      `json:"data_disk_gib,omitempty"`
}

type sidecarControlCloudDeleteParams struct {
	Network     string     `json:"network,omitempty"`
	StackId     sidecar.Id `json:"stack_id"`
	DeleteStore bool       `json:"delete_store,omitempty"`
	// the person says they deleted it in the cloud's own console
	Removed bool `json:"removed,omitempty"`
}

type sidecarControlCloudSignInBeginParams struct {
	Network string `json:"network,omitempty"`
	sidecar.CloudSignInBeginArgs
}

type sidecarControlCloudSignInEndParams struct {
	Network  string     `json:"network,omitempty"`
	SignInId sidecar.Id `json:"sign_in_id"`
	Answer   string     `json:"answer"`
}

// The way to a sign-in's page and back.
type sidecarCloudSignInHost interface {
	// Shows the person start's page and waits for what it hands back, "" only where loopback says that the core's own
	// loopback takes it. An error names nothing of the page's address.
	openCloudSignIn(ctx context.Context, start *sidecar.CloudSignInStart, loopback bool) (string, error)
}

// The wrapper over args, with owner's browser seam. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarCloudSetup(args *sidecarComputeArgs, owner *Sidecar) *SidecarCloudSetup {
	setup := &SidecarCloudSetup{
		args: args, owner: owner, settings: defaultSidecarCloudSetupSettings(), after: time.After, now: time.Now,
		plans: map[sidecar.Id]*sidecarCloudPlanned{}, creates: map[*sidecarCloudCreate]bool{},
		pickers: map[sidecar.Id]*sidecarCloudProjects{},
	}
	if local := args.local; local != nil {
		setup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
			return sidecarCloudLocalWizard(local, hardware)
		}
	}
	return setup
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarCloudSetup) ctx() context.Context {
	if self.args != nil && self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The context of an act whose answer goes to receiver: the Sidecar's, with the screen of the view that sent it, so that
// closing the screen ends a question the act asks there (sidecarViewOpenCtx).
func (self *SidecarCloudSetup) actCtx(receiver any) context.Context {
	ctx := sidecarCloudLettingIn(self.owner, self.ctx())
	if sender, ok := receiver.(interface{ sentOn() context.Context }); ok {
		if view := sender.sentOn().Value(sidecarViewOpenKey{}); view != nil {
			return context.WithValue(ctx, sidecarViewOpenKey{}, view)
		}
	}
	return ctx
}

// The local wizard, made at its first use over the key host as it stands, or the remote backend to call; one of them.
func (self *SidecarCloudSetup) backend() (*sidecar.CloudWizard, sidecarBackend, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, nil, errSidecarCloudClosed
	}
	switch {
	case self.localWizard != nil:
		if self.wizard == nil {
			var hardware sidecar.CloudSigningKeyStore
			if self.keyHost != nil {
				hardware = &sidecarCloudKeyStore{host: self.keyHost}
			}
			wizard, err := self.localWizard(hardware)
			if err != nil {
				return nil, nil, err
			}
			self.wizard = wizard
		}
		return self.wizard, nil, nil
	case self.args != nil && self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarCloudNoCore
}

// One call to the daemon's cloud method: a read on the Sidecar's own session; with timeout, a call that may outlast
// that session's bound, on a control session of its own, so it holds no other call up.
func sidecarCloudCall(ctx context.Context, remote sidecarBackend, timeout time.Duration, method string, params any, confirmed bool, result any) error {
	dialer, ownSession := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if timeout <= 0 || !ownSession {
		return remote.call(ctx, method, params, confirmed, result)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	channel, err := dialer.dialOwn(callCtx)
	if err != nil {
		return err
	}
	defer channel.close()
	return channel.call(callCtx, method, params, confirmed, result)
}

// The CLOUD_ code of err: the engine's CloudError, or the daemon's refusal, whose text starts with it. In ur.io's page also
// why the person's yes is missing (sidecarCloudKeyReason). "" for none.
func sidecarCloudCodeOf(err error) string {
	if reason := sidecarCloudKeyReason(err); reason != "" {
		return reason
	}
	if code := sidecar.CloudErrorCode(err); code != "" {
		return code
	}
	var refusal *sidecarControlError
	if !errors.As(err, &refusal) {
		return ""
	}
	code, _, _ := strings.Cut(refusal.Message, ":")
	if sidecarStorageEnclaveRefuses(code) {
		return code
	}
	rest, ok := strings.CutPrefix(code, "CLOUD_")
	if !ok || rest == "" {
		return ""
	}
	for _, c := range rest {
		if (c < 'A' || 'Z' < c) && c != '_' {
			return ""
		}
	}
	return code
}

// A call's result: value on success, else the refusal's code where it has one and its text.
func sidecarCloudResultOf(value string, err error) *SidecarResult {
	if err == nil {
		return &SidecarResult{Ok: true, Value: value}
	}
	result := sidecarResultOf(value, err)
	result.Value = ""
	if code := sidecarCloudCodeOf(err); code != "" {
		result.Code = code
	}
	return result
}

// The engine's id of a resource id the app gives.
func sidecarCloudStackId(resourceId *Id) (sidecar.Id, error) {
	if resourceId == nil {
		return sidecar.Id{}, errSidecarCloudRequest
	}
	id := sidecar.Id(resourceId.id)
	if id == (sidecar.Id{}) {
		return sidecar.Id{}, errSidecarCloudRequest
	}
	return id, nil
}

// The data disk in GiB the engine asks for byteCount, rounded up: 0 stays 0, the cloud's least.
func sidecarCloudDiskGiB(byteCount int64) (int64, error) {
	// a GiB is 1 << 30 bytes; the unit, not a limit
	gib := int64(1) << 30
	if byteCount < 0 {
		return 0, errSidecarCloudRequest
	}
	return (byteCount + gib - 1) / gib, nil
}

// The offers as JSON (see the file header).
func (self *SidecarCloudSetup) Clouds(callback SidecarBytesCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarBytes, error) {
			data, err := self.clouds()
			if err != nil {
				return &SidecarBytes{Code: sidecarCloudCodeOf(err), Message: err.Error()}, nil
			}
			return &SidecarBytes{Ok: true, Data: data}, nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// The offers' JSON from either backend.
func (self *SidecarCloudSetup) clouds() ([]byte, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	if remote != nil {
		var offers []*sidecar.CloudOffer
		params := &sidecarControlCloudStackParams{Network: sidecarSupportNetwork(remote)}
		if err := remote.call(self.ctx(), sidecarControlMethodCloudClouds, params, false, &offers); err != nil {
			return nil, err
		}
		for _, offer := range offers {
			offer.OrderEnclaveShapes()
		}
		return json.Marshal(offers)
	}
	return json.Marshal(wizard.Clouds())
}

// Signs this device in to cloud for a new stack (see the file header).
func (self *SidecarCloudSetup) SignIn(cloud string, callback SidecarResultCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			if cloud == "" {
				return sidecarCloudResultOf("", errSidecarCloudRequest), nil
			}
			return sidecarCloudResultOf(self.signIn(self.ctx(), &sidecar.CloudSignInBeginArgs{Cloud: cloud})), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Signs this device in to the stack resourceId names, which another device made: CL10's "Sign in here".
func (self *SidecarCloudSetup) SignInTo(resourceId *Id, callback SidecarResultCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			stackId, err := sidecarCloudStackId(resourceId)
			if err != nil {
				return sidecarCloudResultOf("", err), nil
			}
			return sidecarCloudResultOf(self.signIn(self.ctx(), &sidecar.CloudSignInBeginArgs{StackId: stackId})), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// The sign-in's steps, refused before the wizard is asked anything where the app set no browser seam; the account its
// credential names.
func (self *SidecarCloudSetup) signIn(ctx context.Context, args *sidecar.CloudSignInBeginArgs) (string, error) {
	start, answer, err := self.openSignIn(ctx, args, false)
	if err != nil {
		return "", err
	}
	// A browser returns only a callback URL. The wizard already bound this existing stack's project.
	if args.StackId != (sidecar.Id{}) && start.Cloud == sidecar.CloudGcp {
		encoded, err := json.Marshal(map[string]string{"redirect_url": answer, "project": ""})
		if err != nil {
			return "", err
		}
		answer = string(encoded)
	}
	// what the person signed in to is kept, also where the page that asked has closed since
	return self.finishSignIn(self.ctx(), start.SignInId, answer)
}

// The open sign-in and the browser's answer. A Google picker can use the redirect the loopback already took.
func (self *SidecarCloudSetup) openSignIn(ctx context.Context, args *sidecar.CloudSignInBeginArgs, loopback bool) (*sidecar.CloudSignInStart, string, error) {
	var host sidecarCloudSignInHost
	if self.owner != nil {
		host = self.owner.cloudSignInHost()
	}
	if host == nil {
		return nil, "", errSidecarCloudNoHost
	}
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, "", err
	}
	var start *sidecar.CloudSignInStart
	if remote != nil {
		start = &sidecar.CloudSignInStart{}
		params := &sidecarControlCloudSignInBeginParams{Network: sidecarSupportNetwork(remote), CloudSignInBeginArgs: *args}
		if err := remote.call(ctx, sidecarControlMethodCloudSignInBegin, params, false, start); err != nil {
			return nil, "", err
		}
	} else if start, err = wizard.SignInBegin(ctx, args); err != nil {
		return nil, "", err
	}
	if start == nil || start.SignInId == (sidecar.Id{}) || start.Url == "" {
		return nil, "", fmt.Errorf("%w: the wizard began no sign-in", sidecar.ErrCloud)
	}
	loopback = loopback || args.StackId != (sidecar.Id{}) && start.Cloud == sidecar.CloudGcp
	answer, err := self.openConsole(ctx, host, start, args.StackId, loopback)
	if err != nil && remote == nil {
		// nobody ends it any more
		wizard.SignInLeave(start.SignInId)
	}
	return start, answer, err
}

// Sends only the answer to the wizard, returning the project or account alone to the app.
func (self *SidecarCloudSetup) finishSignIn(ctx context.Context, signInId sidecar.Id, answer string) (string, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	credential := &sidecar.CloudCredential{}
	if remote != nil {
		params := &sidecarControlCloudSignInEndParams{Network: sidecarSupportNetwork(remote), SignInId: signInId, Answer: answer}
		if err := sidecarCloudCall(ctx, remote, self.settings.ActCallTimeout, sidecarControlMethodCloudSignInEnd, params, false, credential); err != nil {
			return "", err
		}
	} else if credential, err = wizard.SignInEnd(ctx, signInId, answer); err != nil {
		return "", err
	}
	if credential == nil {
		return "", fmt.Errorf("%w: the wizard kept no credential", sidecar.ErrCloud)
	}
	// the account alone: the credential's identifiers stay in the device's key store
	return credential.Account, nil
}

// Plans spec (see the file header).
func (self *SidecarCloudSetup) Plan(spec *SidecarCloudSpec, callback SidecarCloudPlanCallback) {
	// The app can edit its next request as soon as Plan returns.
	if spec != nil {
		request := *spec
		request.Services = NewStringList()
		if spec.Services != nil {
			request.Services.addAll(spec.Services.getAll()...)
		}
		spec = &request
	}
	go func() {
		result, err := traceWithReturnError(func() (*SidecarCloudPlan, error) {
			return self.plan(spec)
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// The plan, kept under a new PlanId.
func (self *SidecarCloudSetup) plan(spec *SidecarCloudSpec) (*SidecarCloudPlan, error) {
	if spec == nil || spec.Cloud == "" || spec.Kind == "" || spec.Region == "" || spec.Size == "" {
		return nil, errSidecarCloudRequest
	}
	diskGiB, err := sidecarCloudDiskGiB(spec.DiskByteCount)
	if err != nil {
		return nil, err
	}
	args := &sidecar.CloudPlanArgs{Cloud: spec.Cloud, Kind: spec.Kind, Shape: spec.Size, Region: spec.Region, DataDiskGiB: diskGiB}
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	var answered *sidecar.CloudPlan
	if remote != nil {
		answered = &sidecar.CloudPlan{}
		params := &sidecarControlCloudPlanParams{Network: sidecarSupportNetwork(remote), CloudPlanArgs: *args}
		if err := remote.call(self.ctx(), sidecarControlMethodCloudPlan, params, false, answered); err != nil {
			return nil, err
		}
	} else if answered, err = wizard.Plan(self.ctx(), args); err != nil {
		return nil, err
	}
	if answered == nil || answered.Cloud != args.Cloud || answered.Kind != args.Kind || answered.Shape != args.Shape || answered.Region != args.Region {
		return nil, fmt.Errorf("%w: the wizard answered another plan", sidecar.ErrCloud)
	}
	now := self.now()
	planId := sidecar.NewId()
	spec.DiskByteCount = answered.DataDiskGiB << 30
	plan := &SidecarCloudPlan{PlanId: sidecarIdOfValue(planId), Spec: spec, MachineType: answered.MachineType}
	if spec.Kind == sidecar.CloudKindIndexerEnclave || spec.Kind == sidecar.CloudKindAgentsEnclave {
		plan.Confidential = sidecar.CloudEnclaveMachine(spec.Cloud, answered.MachineType)
		plan.Label, plan.Holder, plan.Disclosure = string(answered.Label), answered.Holder, answered.Disclosure
	}
	if price := answered.Price; price != nil {
		hours := self.settings.MonthHours
		// nano-USD an hour to micro-USD a month
		plan.ShapeMicros = price.VmNanoUsdPerHour * hours / 1000
		plan.DiskMicros = price.DiskNanoUsdPerHour * hours / 1000
		plan.BootDiskMicros = price.BootDiskNanoUsdPerHour * hours / 1000
		plan.AddressMicros = price.AddressNanoUsdPerHour * hours / 1000
		plan.PricesDate = price.TableDate
		plan.MonthlyMicros = plan.ShapeMicros + plan.DiskMicros + plan.BootDiskMicros + plan.AddressMicros + plan.EgressMicros
		plan.Currency = "USD"
		plan.PricedMillis = now.UnixMilli()
	}
	planned := &sidecarCloudPlanned{
		args:     &sidecar.CloudPlanArgs{Cloud: answered.Cloud, Kind: answered.Kind, Shape: answered.Shape, Region: answered.Region, DataDiskGiB: answered.DataDiskGiB},
		name:     spec.Name,
		services: spec.Services.getAll(), store: spec.Store, monthlyMicros: plan.MonthlyMicros,
		expiresAt: now.Add(self.settings.PlanLifetime), madeAt: now,
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, errSidecarCloudClosed
	}
	for id, open := range self.plans {
		if !now.Before(open.expiresAt) {
			delete(self.plans, id)
		}
	}
	for self.settings.PlanMaxCount <= len(self.plans) {
		var oldest sidecar.Id
		var oldestAt time.Time
		for id, open := range self.plans {
			if oldestAt.IsZero() || open.madeAt.Before(oldestAt) {
				oldest, oldestAt = id, open.madeAt
			}
		}
		delete(self.plans, oldest)
	}
	self.plans[planId] = planned
	return plan, nil
}

// The person's act on a plan the app showed (see the file header). The listener hears each step on a Go thread of
// its own; a create the Sidecar's Close ends tells it nothing more.
func (self *SidecarCloudSetup) Create(planId *Id, listener SidecarCloudListener) {
	trace(func() {
		planned, err := self.takePlan(planId)
		self.listenForCreate(sidecar.NewId(), planned, listener, err)
	})
}

// Reattaches to a stack by the id Create first reported. Only a stopped create needs another confirmed call.
func (self *SidecarCloudSetup) Resume(resourceId *Id, listener SidecarCloudListener) {
	trace(func() {
		stackId, err := sidecarCloudStackId(resourceId)
		self.listenForCreate(stackId, nil, listener, err)
	})
}

// Runs one listener until its last callback or Close. Each callback receives its own copy.
func (self *SidecarCloudSetup) listenForCreate(stackId sidecar.Id, planned *sidecarCloudPlanned, listener SidecarCloudListener, err error) {
	tell := func(resource *SidecarCloudResource) {
		if listener != nil {
			// The app may still hold this step when a later refusal updates the resource.
			step := *resource
			step.ResourceId = cloneId(resource.ResourceId)
			step.SidecarId = cloneId(resource.SidecarId)
			step.EnclaveId = cloneId(resource.EnclaveId)
			listener.CloudProgress(&step)
		}
	}
	if err != nil {
		go connect.HandleError(func() {
			tell(sidecarCloudFailed(&SidecarCloudResource{State: sidecarCloudStateFailed}, err))
		})
		return
	}
	ctx, cancel := context.WithCancel(self.actCtx(listener))
	create := &sidecarCloudCreate{cancel: cancel}
	opened := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return false
		}
		self.creates[create] = true
		return true
	}()
	if !opened {
		cancel()
		go connect.HandleError(func() {
			tell(sidecarCloudFailed(&SidecarCloudResource{ResourceId: sidecarIdOfValue(stackId)}, errSidecarCloudClosed))
		})
		return
	}
	self.running.Add(1)
	go connect.HandleError(func() {
		defer self.running.Done()
		defer func() {
			cancel()
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			delete(self.creates, create)
		}()
		self.runCreate(ctx, stackId, planned, func(resource *SidecarCloudResource) {
			if ctx.Err() == nil {
				tell(resource)
			}
		})
	})
}

// The open plan planId names, taken, so a second Create of it is refused.
func (self *SidecarCloudSetup) takePlan(planId *Id) (*sidecarCloudPlanned, error) {
	if planId == nil {
		return nil, errSidecarCloudRequest
	}
	id := sidecar.Id(planId.id)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	planned := self.plans[id]
	delete(self.plans, id)
	if planned == nil || !self.now().Before(planned.expiresAt) {
		return nil, errSidecarCloudPlanUnknown
	}
	return planned, nil
}

// The resource a plan would make, before its record.
func sidecarCloudPlannedResource(planned *sidecarCloudPlanned) *SidecarCloudResource {
	return &SidecarCloudResource{
		Cloud: planned.args.Cloud, Region: planned.args.Region, Kind: planned.args.Kind, Size: planned.args.Shape,
		DiskByteCount: planned.args.DataDiskGiB << 30, State: sidecarCloudStateCreating, Step: sidecarCloudSteps[0],
		HoldsStore: planned.store, MonthlyMicros: planned.monthlyMicros,
	}
}

// resource as failed with err's code and text.
func sidecarCloudFailed(resource *SidecarCloudResource, err error) *SidecarCloudResource {
	resource.State = sidecarCloudStateFailed
	resource.Code = sidecarCloudCodeOf(err)
	resource.Message = err.Error()
	return resource
}

// The app's resource from a stack's record and its VM's state.
func sidecarCloudResourceOf(status *sidecar.CloudStackStatus) *SidecarCloudResource {
	record := status.Record
	if record == nil {
		resource := &SidecarCloudResource{ResourceId: sidecarIdOfValue(status.StackId), State: sidecarCloudStateDeleted}
		if status.Code != "" {
			resource.State, resource.Code, resource.Message = sidecarCloudStateFailed, status.Code, status.Message
		}
		return resource
	}
	resource := &SidecarCloudResource{
		ResourceId: sidecarIdOfValue(record.StackId), Cloud: record.Cloud, Region: record.Region, Kind: record.Kind,
		Size: record.Shape, DiskByteCount: record.DataDiskGiB << 30, HoldsStore: record.Store,
		Label: string(status.Label), Holder: status.Holder, UpdateOffered: status.Update,
	}
	if place := cmp.Or(record.Resources, record.Planned); place != nil {
		resource.Account = place.Account
	}
	if record.SidecarId != nil {
		resource.SidecarId = sidecarIdOfValue(*record.SidecarId)
	}
	if record.EnclaveId != nil {
		resource.EnclaveId = sidecarIdOfValue(*record.EnclaveId)
	}
	done := slices.Index(sidecarCloudSteps, record.Step)
	switch {
	case done < len(sidecarCloudSteps)-1:
		resource.State, resource.Step = sidecarCloudStateCreating, sidecarCloudSteps[done+1]
	case status.Vm == nil:
		resource.State = sidecarCloudStateRunning
	case status.Vm.State == "gone":
		resource.State = sidecarCloudStateDeleted
	default:
		resource.State, resource.Reason = status.Vm.State, status.Vm.Reason
	}
	if status.Code != "" {
		resource.Code, resource.Message = status.Code, status.Message
		// a refused restart or image update leaves the machine it was to replace, which keeps its own state; a machine
		// the cloud did not answer for has none
		if resource.State == sidecarCloudStateCreating || status.Vm == nil || status.Vm.State == "" {
			resource.State = sidecarCloudStateFailed
		}
	}
	return resource
}

// One stack's record and VM state from either backend.
func (self *SidecarCloudSetup) status(ctx context.Context, stackId sidecar.Id) (*sidecar.CloudStackStatus, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	var status *sidecar.CloudStackStatus
	if remote != nil {
		status = &sidecar.CloudStackStatus{}
		params := &sidecarControlCloudStackParams{Network: sidecarSupportNetwork(remote), StackId: &stackId}
		if err := remote.call(ctx, sidecarControlMethodCloudStatus, params, false, status); err != nil {
			return nil, err
		}
	} else if status, err = wizard.Status(ctx, stackId); err != nil {
		return nil, err
	}
	if status == nil || status.Record == nil || status.Record.StackId != stackId ||
		(status.StackId != (sidecar.Id{}) && status.StackId != stackId) {
		return nil, fmt.Errorf("%w: the wizard answered another stack", sidecar.ErrCloud)
	}
	return status, nil
}

// One stack's state: CL10's read (see the file header).
func (self *SidecarCloudSetup) Resource(resourceId *Id, callback SidecarCloudResourceCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarCloudResource, error) {
			stackId, err := sidecarCloudStackId(resourceId)
			if err != nil {
				return nil, err
			}
			status, err := self.status(self.ctx(), stackId)
			if err != nil {
				return nil, err
			}
			return sidecarCloudResourceOf(status), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Every credential on this device, including the id of a deleted stack and the code for a failed read.
func (self *SidecarCloudSetup) Status(callback SidecarCloudResourceListCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarCloudResourceList, error) {
			statuses, err := self.statuses(self.ctx())
			if err != nil {
				return nil, err
			}
			list := NewSidecarCloudResourceList()
			for _, status := range statuses {
				list.Add(sidecarCloudResourceOf(status))
			}
			return list, nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Every credential's stack from either backend, refused whole where one is not of its form.
func (self *SidecarCloudSetup) statuses(ctx context.Context) ([]*sidecar.CloudStackStatus, error) {
	return self.statusesOf(ctx, false)
}

// Those alone that were never finished, with unfinishedOnly. That asks no cloud, so a page can each time it opens. A
// daemon that is older answers every stack, which its own Unfinished then sorts out.
func (self *SidecarCloudSetup) statusesOf(ctx context.Context, unfinishedOnly bool) ([]*sidecar.CloudStackStatus, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	var statuses []*sidecar.CloudStackStatus
	if remote != nil {
		params := &sidecarControlCloudStackParams{Network: sidecarSupportNetwork(remote), UnfinishedOnly: unfinishedOnly}
		err = remote.call(ctx, sidecarControlMethodCloudStacks, params, false, &statuses)
	} else if unfinishedOnly {
		statuses, err = wizard.UnfinishedStacks(ctx)
	} else {
		statuses, err = wizard.Stacks(ctx)
	}
	if err != nil {
		return nil, err
	}
	for _, status := range statuses {
		if status == nil || status.StackId == (sidecar.Id{}) ||
			(status.Record == nil && !status.Deleted && status.Code == "") ||
			(status.Record != nil && (status.Deleted || status.StackId != status.Record.StackId)) {
			return nil, fmt.Errorf("%w: the wizard answered an invalid stack", sidecar.ErrCloud)
		}
	}
	return statuses, nil
}

// Runs one of the person's acts on a stack, local or confirmed on the daemon on a session of its own, and answers its
// result. A request check fails before either backend is asked.
func (self *SidecarCloudSetup) act(resourceId *Id, check error, callback SidecarResultCallback, local func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error, remoteCall func(network string, stackId sidecar.Id) (string, any)) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			if check != nil {
				return sidecarCloudResultOf("", check), nil
			}
			stackId, err := sidecarCloudStackId(resourceId)
			if err != nil {
				return sidecarCloudResultOf("", err), nil
			}
			wizard, remote, err := self.backend()
			if err != nil {
				return sidecarCloudResultOf("", err), nil
			}
			if remote != nil {
				method, params := remoteCall(sidecarSupportNetwork(remote), stackId)
				var reply json.RawMessage
				return sidecarCloudResultOf("", sidecarCloudCall(self.ctx(), remote, self.settings.ActCallTimeout, method, params, true, &reply)), nil
			}
			return sidecarCloudResultOf("", local(self.actCtx(callback), wizard, stackId)), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Moves the stack's enclave to the newest image, make before break: the person's act. It answers once the update has
// begun, and Resume follows it; the enclave runs on until its successor is verified and admitted, and as it was where
// that is refused. CLOUD_SIGN_IN asks for SignInTo first, since the kept credential makes no VM; CLOUD_NOT_OFFERED where this cloud or kind has no such move.
func (self *SidecarCloudSetup) Update(resourceId *Id, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		_, err := wizard.BeginUpdate(ctx, stackId)
		return err
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudUpdate, &sidecarControlCloudStackParams{Network: network, StackId: &stackId}
	})
}

// Starts the stack's VM: the person's act, as a start bills their account. An enclave's is its next incarnation: it
// answers once that has begun, and Resume follows it; one that runs is left alone.
func (self *SidecarCloudSetup) Start(resourceId *Id, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		return wizard.Start(ctx, stackId)
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudStart, &sidecarControlCloudStackParams{Network: network, StackId: &stackId}
	})
}

// Stops the stack's VM: the person's act; a store holder's devices then work from their caches and write queues
// (§11.11). An enclave's incarnation is revoked first, so its next start is another; CLOUD_REVOKE_FIRST where this device
// cannot revoke it. One that holds the network's store is stopped as it is, and the store is closed until its next start,
// which an Owner's device confirms (sidecar_storage_enclave_view_controller.go).
func (self *SidecarCloudSetup) Stop(resourceId *Id, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		return wizard.Stop(ctx, stackId)
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudStop, &sidecarControlCloudStackParams{Network: network, StackId: &stackId}
	})
}

// Moves the stack to another of its kind's sizes, priced first by Plan, and grows its disk to diskByteCount, 0 keeping
// it: the person's act.
func (self *SidecarCloudSetup) Resize(resourceId *Id, size string, diskByteCount int64, callback SidecarResultCallback) {
	diskGiB, check := sidecarCloudDiskGiB(diskByteCount)
	if size == "" {
		check = errSidecarCloudRequest
	}
	self.act(resourceId, check, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		_, err := wizard.Resize(ctx, stackId, size, diskGiB)
		return err
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudResize, &sidecarControlCloudResizeParams{Network: network, StackId: stackId, Shape: size, DataDiskGiB: diskGiB}
	})
}

// Deletes the stack: its sidecar revoked first (CLOUD_REVOKE_FIRST until it is), then its resources; CLOUD_HOLDS_STORE
// while it holds the network's store, unless withStore, the person's explicit "Delete the store too" after the app
// offered Storage().Export and the move through the migration wizard.
func (self *SidecarCloudSetup) Delete(resourceId *Id, withStore bool, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		return wizard.Delete(ctx, stackId, withStore)
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudDelete, &sidecarControlCloudDeleteParams{Network: network, StackId: stackId, DeleteStore: withStore}
	})
}

// Takes a stack off the network's record that the person deleted in the cloud's own console, where the cloud lets this
// device in no more (CLOUD_ACCESS_REMOVED). Where it still does, this deletes as Delete does.
func (self *SidecarCloudSetup) DeleteRemoved(resourceId *Id, withStore bool, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		return wizard.DeleteRemoved(ctx, stackId, withStore)
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudDelete, &sidecarControlCloudDeleteParams{Network: network, StackId: stackId, DeleteStore: withStore, Removed: true}
	})
}

// Takes a stack off the list that only a removed device wrote down (CLOUD_UNCHECKED). It touches no cloud: a server that
// still runs goes on costing money there. One with a record that counts is refused.
func (self *SidecarCloudSetup) Forget(resourceId *Id, callback SidecarResultCallback) {
	self.act(resourceId, nil, callback, func(ctx context.Context, wizard *sidecar.CloudWizard, stackId sidecar.Id) error {
		return wizard.Forget(ctx, stackId)
	}, func(network string, stackId sidecar.Id) (string, any) {
		return sidecarControlMethodCloudForget, &sidecarControlCloudStackParams{Network: network, StackId: &stackId}
	})
}

// Ends every running create at the Sidecar's Close; a create asked after it is refused.
func (self *SidecarCloudSetup) close() {
	creates := func() []*sidecarCloudCreate {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		self.wizard = nil
		clear(self.plans)
		clear(self.pickers)
		creates := []*sidecarCloudCreate{}
		for create := range self.creates {
			creates = append(creates, create)
		}
		clear(self.creates)
		return creates
	}()
	for _, create := range creates {
		create.cancel()
	}
}
