//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_cloud_view_source.go -- the person's own cloud over one Sidecar's
// CloudSetup(), on its core or its daemon.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type sidecarCloudCoreSource struct {
	owner *Sidecar
	// whom the view is for, whom a daemon's sign-in is held to
	memberId sidecar.Id

	stateLock sync.Mutex
	// the sign-in in ur that waits for a project, nil for none
	remoteSignIn *sidecarCloudRemoteSignIn
}

// Opens the setup of a machine in the person's own cloud, for a SidecarCloudFor*
// purpose. resourceKey is the machine an earlier setup began, "" for a new one.
// It shows nothing once the member signed in to api is not.
func (self *Sidecar) OpenCloudSetupViewController(api *Api, purposeId string, resourceKey string) *SidecarCloudSetupViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarCloudSetupViewController(
		self.Support().ctx(),
		member,
		&sidecarCloudCoreSource{owner: self, memberId: sidecarViewMemberId(member)},
		purposeId,
		resourceKey,
		defaultSidecarViewSettings(),
	)
}

// Opens the machines in the person's own cloud that this device manages.
func (self *Sidecar) OpenCloudMachinesViewController(api *Api) *SidecarCloudMachinesViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarCloudMachinesViewController(
		self.Support().ctx(),
		member,
		&sidecarCloudCoreSource{owner: self, memberId: sidecarViewMemberId(member)},
		defaultSidecarViewSettings(),
	)
}

// Opens the line that an unfinished enclave is left in the person's own cloud, for a page elsewhere.
func (self *Sidecar) OpenCloudUnfinishedViewController(api *Api) *SidecarCloudUnfinishedViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarCloudUnfinishedViewController(
		self.Support().ctx(),
		member,
		&sidecarCloudCoreSource{owner: self, memberId: sidecarViewMemberId(member)},
		defaultSidecarViewSettings(),
	)
}

func (self *sidecarCloudCoreSource) setup() (*SidecarCloudSetup, error) {
	if setup := self.owner.CloudSetup(); setup != nil {
		return setup, nil
	}
	return nil, errSidecarViewUnavailable
}

// A refusal of the cloud's as the page has words for it; any other error as it
// is.
func sidecarCloudRefusalOf(err error) error {
	switch {
	case sidecarNeedsModelTiers(err):
		return errSidecarModelTiersNeeded
	case sidecarModelTierOffRefused(err):
		return &sidecarCloudRefusal{id: SidecarCloudErrorTierOff}
	}
	if code := sidecarCloudCodeOf(err); code != "" {
		text := err.Error()
		var refused *sidecarControlError
		if errors.As(err, &refused) {
			text = refused.Message
		}
		if _, reason, ok := strings.Cut(text, code+": "); ok {
			text = reason
		}
		return &sidecarCloudRefusal{id: code, text: text}
	}
	return err
}

// Runs call, which ends with the Sidecar alone, and gives its answer up once ctx
// ends.
func sidecarCloudUntil[T any](ctx context.Context, call func() (T, error)) (answer T, err error) {
	type ended struct {
		answer T
		err    error
	}
	ends := make(chan ended, 1)
	go connect.HandleError(func() {
		answer, err := sidecarViewCall(ctx, func(context.Context) (T, error) { return call() })
		ends <- ended{answer, sidecarCloudRefusalOf(err)}
	})
	select {
	case <-ctx.Done():
		return answer, ctx.Err()
	case end := <-ends:
		return end.answer, end.err
	}
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) reading(ctx context.Context) (*sidecarCloudSetupReading, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	data, err := sidecarCloudUntil(ctx, setup.clouds)
	if err != nil {
		return nil, sidecarCloudReadErr(err)
	}
	offers := []*sidecar.CloudOffer{}
	if err := json.Unmarshal(data, &offers); err != nil {
		return nil, err
	}
	reading := &sidecarCloudSetupReading{unhosted: true}
	takesStore := false
	for _, offer := range offers {
		if offer == nil {
			return nil, errSidecarCloudListed
		}
		reading.listed = append(reading.listed, sidecarCloudListed{
			cloudId: offer.Cloud, kindIds: offer.Kinds, kindRegionIds: offer.KindRegions, sizeIds: offer.Shapes, signsIn: offer.SignIn,
		})
		takesStore = takesStore || offer.Store
	}
	// a store that does not say who holds it is given no other holder, nor is one whose files can't move there: the core says
	// so with the clouds (sidecar.CloudOffer.Store), and one that doesn't know the question says no
	status := self.owner.cloudStoreStatus(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if status != nil {
		reading.unhosted = status.Mode != SidecarStorageStoreHosted
		reading.canHoldStore = takesStore && status.Mode == SidecarStorageStoreIsland
		reading.storeByteCount = status.StoreByteCount
	}
	return reading, nil
}

// See sidecarCloudSetupViewSource. Amazon's console answers by a link that opens
// the app, which ur's loopback cannot take.
func (self *sidecarCloudCoreSource) signInCloudIds() []string {
	if _, _, ok := self.signInRemote(); ok {
		return []string{SidecarCloudGoogle}
	}
	if self.owner.cloudSignInHost() != nil {
		return []string{SidecarCloudAmazon, SidecarCloudGoogle}
	}
	return nil
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) signIn(ctx context.Context, paged func(open func() bool, opened bool)) (*sidecarCloudSignIn, error) {
	listed, err := self.projects(ctx, paged)
	if err != nil {
		return nil, err
	}
	signIn := &sidecarCloudSignIn{id: listed.SignInId.String()}
	for _, project := range listed.Projects {
		if project == nil || project.Id == "" {
			continue
		}
		signIn.projects = append(signIn.projects, &SidecarCloudProject{
			Id:         project.Id,
			Name:       sidecarShownName(project.Name),
			BillingOff: project.BillingEnabled != nil && !*project.BillingEnabled,
		})
	}
	return signIn, nil
}

func (self *sidecarCloudCoreSource) projects(ctx context.Context, paged func(open func() bool, opened bool)) (*sidecarCloudProjects, error) {
	if remote, opener, ok := self.signInRemote(); ok {
		return self.projectsRemote(ctx, remote, opener, paged)
	}
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	return sidecarCloudUntil(ctx, func() (*sidecarCloudProjects, error) {
		projects, err := setup.projects(ctx)
		if err == errSidecarCloudSignInLeft {
			err = errSidecarCloudLeft
		}
		return projects, err
	})
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) pickProject(ctx context.Context, signInId string, projectId string) (string, error) {
	if signIn := self.takeRemoteSignIn(signInId); signIn != nil {
		return self.pickProjectRemote(ctx, signIn, projectId)
	}
	return self.result(ctx, func(setup *SidecarCloudSetup, callback SidecarResultCallback) {
		id, _ := ParseId(signInId)
		setup.SignInProject(id, projectId, callback)
	})
}

// Runs one act of CloudSetup() to its answer.
func (self *sidecarCloudCoreSource) result(ctx context.Context, act func(setup *SidecarCloudSetup, callback SidecarResultCallback)) (string, error) {
	setup, err := self.setup()
	if err != nil {
		return "", err
	}
	answers := make(sidecarViewAnswers, 1)
	act(setup, &sidecarCloudViewAnswers{sidecarViewAnswers: answers, sent: ctx})
	result, err := answers.wait(ctx)
	switch {
	case err != nil:
		return "", err
	case result.Ok:
		return result.Value, nil
	case result.Message == errSidecarCloudSignInLeft.Error():
		return "", errSidecarCloudLeft
	case strings.HasPrefix(result.Code, "CLOUD_"):
		_, reason, _ := strings.Cut(result.Message, result.Code+": ")
		return "", &sidecarCloudRefusal{id: result.Code, text: reason}
	case result.Code == SidecarSaveNoKey || result.Code == SidecarSaveNotConfirmed:
		return "", &sidecarCloudRefusal{id: result.Code}
	}
	return "", errors.New(result.Message)
}

// The answers to an act of a view's, with the context that it was sent on.
type sidecarCloudViewAnswers struct {
	sidecarViewAnswers
	sent context.Context
}

func (self *sidecarCloudViewAnswers) sentOn() context.Context {
	return self.sent
}

func sidecarCloudSpecOf(choice SidecarCloudChoice, services []string) *SidecarCloudSpec {
	spec := &SidecarCloudSpec{
		Cloud: choice.CloudId, Kind: choice.KindId, Store: choice.StoreOn, Services: NewStringList(),
		Region: choice.RegionId, Size: choice.SizeId, DiskByteCount: choice.DiskGib << 30,
	}
	spec.Services.addAll(services...)
	return spec
}

// See sidecarCloudSetupViewSource. The core or the app's daemon compares AWS's
// enclaves, each from the device it runs on. ur.io's page reads the prices alone, of
// every machine.
func (self *sidecarCloudCoreSource) compares(choice SidecarCloudChoice) bool {
	core, remote := self.owner.viewBackends()
	if !sidecarCloudCompares {
		return core != nil && choice.SizeId != ""
	}
	return (core != nil || remote != nil) && choice.CloudId == SidecarCloudAmazon && sidecarCloudIsEnclave(choice.KindId) && choice.SizeId != ""
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) regions(ctx context.Context, choice SidecarCloudChoice, regionIds []string) ([]*SidecarCloudRegion, error) {
	if !sidecarCloudCompares {
		return self.regionPrices(ctx, choice, regionIds)
	}
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	choice.RegionId, choice.StoreOn = "", false
	spec := sidecarCloudSpecOf(choice, nil)
	data, err := sidecarCloudUntil(ctx, func() ([]byte, error) { return setup.regionPrices(*spec) })
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorUnsupported}
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errSidecarViewUnavailable
	}
	offers := []sidecar.CloudRegionOffer{}
	if err := json.Unmarshal(data, &offers); err != nil {
		return nil, err
	}
	regions := []*SidecarCloudRegion{}
	for _, offer := range offers {
		if math.MaxInt64 < offer.HourNanoUsd {
			return nil, errSidecarViewUnavailable
		}
		regions = append(regions, &SidecarCloudRegion{
			Id: offer.Region, HourNanoUsd: int64(offer.HourNanoUsd), RoundTripMicros: offer.RoundTripMicros, Preferred: offer.Preferred,
		})
	}
	return regions, nil
}

// How many regions are priced beside each other.
const sidecarCloudPricedAtOnce = 4

// The hours of a month in a price: the clouds' own basis for one, as in the core.
const sidecarCloudMonthHours = 730

// What choice costs in each of regionIds, by the same read as the price of the one that is chosen. A region that has none
// keeps 0. The error where none has one.
func (self *sidecarCloudCoreSource) regionPrices(ctx context.Context, choice SidecarCloudChoice, regionIds []string) ([]*SidecarCloudRegion, error) {
	regions := make([]*SidecarCloudRegion, len(regionIds))
	errs := make([]error, len(regionIds))
	slots := make(chan struct{}, sidecarCloudPricedAtOnce)
	done := sync.WaitGroup{}
	for i, id := range regionIds {
		regions[i] = &SidecarCloudRegion{Id: id}
		done.Add(1)
		slots <- struct{}{}
		go connect.HandleError(func() {
			defer done.Done()
			defer func() { <-slots }()
			there := choice
			there.RegionId = id
			priced, err := self.price(ctx, there, nil)
			if err != nil {
				errs[i] = err
				return
			}
			regions[i].HourNanoUsd = (priced.price.MonthlyMicros*1000 + sidecarCloudMonthHours - 1) / sidecarCloudMonthHours
		})
	}
	done.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(regions, func(region *SidecarCloudRegion) bool { return region.HourNanoUsd != 0 }) {
		return regions, nil
	}
	return nil, cmp.Or(errors.Join(errs...), error(errSidecarViewUnavailable))
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) price(ctx context.Context, choice SidecarCloudChoice, services []string) (*sidecarCloudPriced, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	plan, err := sidecarCloudUntil(ctx, func() (*SidecarCloudPlan, error) { return setup.plan(sidecarCloudSpecOf(choice, services)) })
	if err != nil {
		return nil, err
	}
	if plan.Spec.DiskByteCount != choice.DiskGib<<30 {
		return nil, errors.New("cloud setup: the price is of another disk")
	}
	return &sidecarCloudPriced{
		planId: plan.PlanId.String(),
		price: SidecarCloudPrice{
			MonthlyMicros: plan.MonthlyMicros, MachineMicros: plan.ShapeMicros, DiskMicros: plan.DiskMicros,
			MachineName: plan.MachineType, ConfidentialId: plan.Confidential, PricedAtMillis: plan.PricedMillis,
		},
	}, nil
}

// Hears one making, whose last machine closes ended.
type sidecarCloudMaking struct {
	// the context that the view sent it on
	sent      context.Context
	tell      func(machine *SidecarCloudMachine)
	ended     chan struct{}
	endedOnce sync.Once
}

func (self *sidecarCloudMaking) sentOn() context.Context {
	return self.sent
}

func (self *sidecarCloudMaking) CloudProgress(resource *SidecarCloudResource) {
	self.tell(sidecarCloudMachineOf(resource))
	if resource.State != sidecarCloudStateCreating {
		self.endedOnce.Do(func() { close(self.ended) })
	}
}

// Follows a making until its last machine, or until ctx ends, which leaves the
// making as it is.
func (self *sidecarCloudCoreSource) making(ctx context.Context, key string, tell func(machine *SidecarCloudMachine), begin func(setup *SidecarCloudSetup, id *Id, listener SidecarCloudListener)) error {
	setup, err := self.setup()
	if err != nil {
		return err
	}
	id, err := ParseId(key)
	if err != nil {
		return &sidecarCloudRefusal{id: sidecar.CloudCodeInvalid}
	}
	making := &sidecarCloudMaking{tell: tell, ended: make(chan struct{}), sent: ctx}
	begin(setup, id, making)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-making.ended:
		return nil
	}
}

// See sidecarModelTiersNeed.
func (self *sidecarCloudCoreSource) askModelTiers(ctx context.Context) error {
	return (&sidecarModelTiersOwner{owner: self.owner}).askModelTiers(ctx)
}

// See sidecarModelTiersNeed.
func (self *sidecarCloudCoreSource) waitModelTiers(ctx context.Context) (bool, error) {
	return (&sidecarModelTiersOwner{owner: self.owner}).waitModelTiers(ctx)
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) create(ctx context.Context, planId string, tell func(machine *SidecarCloudMachine)) error {
	return self.making(ctx, planId, tell, (*SidecarCloudSetup).Create)
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) resume(ctx context.Context, key string, tell func(machine *SidecarCloudMachine)) error {
	return self.making(ctx, key, tell, (*SidecarCloudSetup).Resume)
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) remove(ctx context.Context, key string) error {
	return self.actOn(ctx, key, func(setup *SidecarCloudSetup, id *Id, callback SidecarResultCallback) {
		setup.Delete(id, false, callback)
	})
}

// Runs one act on a machine to its answer.
func (self *sidecarCloudCoreSource) actOn(ctx context.Context, key string, act func(setup *SidecarCloudSetup, id *Id, callback SidecarResultCallback)) error {
	_, err := self.result(ctx, func(setup *SidecarCloudSetup, callback SidecarResultCallback) {
		id, _ := ParseId(key)
		act(setup, id, callback)
	})
	return err
}

func sidecarCloudMachineOf(resource *SidecarCloudResource) *SidecarCloudMachine {
	machine := &SidecarCloudMachine{
		CloudId: resource.Cloud, AccountName: resource.Account, RegionId: resource.Region, KindId: resource.Kind, SizeId: resource.Size,
		DiskByteCount: resource.DiskByteCount, StateId: resource.State, StepId: resource.Step, ReasonText: sidecarShownText(resource.Reason),
		HoldsStore: resource.HoldsStore, MonthlyMicros: resource.MonthlyMicros, ErrorId: resource.Code,
	}
	if resource.ResourceId != nil {
		machine.Key = resource.ResourceId.String()
	}
	if resource.SidecarId != nil {
		machine.SidecarId = resource.SidecarId.String()
	}
	if resource.Message != "" {
		machine.ErrorText = strings.TrimPrefix(sidecarShownText(resource.Message), resource.Code+": ")
	}
	return machine
}

func sidecarCloudMachineOfStatus(status *sidecar.CloudStackStatus) *SidecarCloudMachine {
	machine := sidecarCloudMachineOf(sidecarCloudResourceOf(status))
	if status.Unfinished {
		machine.IsUnfinished, machine.StateId = true, SidecarCloudMachineFailed
	}
	if record := status.Record; record != nil && sidecarCloudIsEnclave(record.Kind) {
		machine.ConfidentialId = sidecar.CloudEnclaveMachine(record.Cloud, record.MachineType)
		machine.TierId, machine.TierOff = sidecarModelTierIdOf(status.Tier), status.TierOff
	}
	if claim := status.Claim; claim != nil && status.Record == nil {
		machine.StateId, machine.ErrorId, machine.IsUnchecked = SidecarCloudMachineFailed, SidecarCloudErrorUnchecked, true
		machine.ByDeviceId, machine.ByTimeMillis, machine.ByDeviceRemoved = sidecarIdOfValue(claim.SidecarId).String(), claim.TimeMillis, claim.Removed
		machine.ConsoleUrl = claim.ConsoleUrl
		if record := claim.Record; record != nil {
			machine.CloudId, machine.RegionId, machine.KindId = sidecarShownText(record.Cloud), sidecarShownText(record.Region), sidecarShownText(record.Kind)
			if record.Resources != nil {
				machine.AccountName = sidecarShownText(record.Resources.Account)
			}
		}
	}
	return machine
}

// Names the removed devices that wrote the unchecked ones of machines.
func (self *sidecarCloudCoreSource) nameUnchecked(machines []*SidecarCloudMachine) {
	if !slices.ContainsFunc(machines, func(machine *SidecarCloudMachine) bool { return machine.IsUnchecked }) {
		return
	}
	names := (&sidecarNetworkMember{owner: self.owner}).deviceNames()
	for _, machine := range machines {
		if machine.IsUnchecked {
			machine.ByDeviceName = names[machine.ByDeviceId]
		}
	}
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) machines(ctx context.Context) ([]*SidecarCloudMachine, error) {
	return self.machinesOf(ctx, false)
}

// See sidecarCloudUnfinishedViewSource.
func (self *sidecarCloudCoreSource) unfinished(ctx context.Context) ([]*SidecarCloudMachine, error) {
	return self.machinesOf(ctx, true)
}

func (self *sidecarCloudCoreSource) machinesOf(ctx context.Context, unfinishedOnly bool) ([]*SidecarCloudMachine, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	statuses, err := setup.statusesOf(ctx, unfinishedOnly)
	if err != nil {
		return nil, sidecarCloudReadErr(sidecarCloudRefusalOf(err))
	}
	machines := []*SidecarCloudMachine{}
	for _, status := range statuses {
		if !unfinishedOnly || status.Unfinished {
			machines = append(machines, sidecarCloudMachineOfStatus(status))
		}
	}
	self.nameUnchecked(machines)
	return machines, nil
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) machine(ctx context.Context, key string) (*SidecarCloudMachine, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	id, err := sidecar.ParseId(key)
	if err != nil {
		return nil, &sidecarReadError{id: sidecar.CloudCodeInvalid}
	}
	status, err := setup.status(ctx, id)
	if err != nil && sidecarCloudCodeOf(err) == SidecarCloudErrorUnchecked {
		// it has no record to answer: the list alone says what is known of it
		machines, err := self.machines(ctx)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(machines, func(machine *SidecarCloudMachine) bool { return machine.Key == key }); 0 <= i {
			return machines[i], nil
		}
		return nil, &sidecarCloudRefusal{id: SidecarCloudErrorUnchecked}
	}
	if err != nil {
		return nil, sidecarCloudRefusalOf(err)
	}
	return sidecarCloudMachineOfStatus(status), nil
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error {
	if remote, opener, ok := self.signInRemote(); ok {
		stackId, err := sidecar.ParseId(key)
		if err != nil {
			return &sidecarCloudRefusal{id: sidecar.CloudCodeInvalid}
		}
		return self.signInToRemote(ctx, remote, opener, stackId, paged)
	}
	stackId, err := sidecar.ParseId(key)
	if err != nil {
		return &sidecarCloudRefusal{id: sidecar.CloudCodeInvalid}
	}
	setup, err := self.setup()
	if err != nil {
		return err
	}
	_, err = sidecarCloudUntil(ctx, func() (string, error) {
		account, err := setup.signIn(ctx, &sidecar.CloudSignInBeginArgs{StackId: stackId})
		if err == errSidecarCloudSignInLeft {
			err = errSidecarCloudLeft
		}
		return account, err
	})
	return err
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) start(ctx context.Context, key string) error {
	return self.actOn(ctx, key, (*SidecarCloudSetup).Start)
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) stop(ctx context.Context, key string) error {
	return self.actOn(ctx, key, (*SidecarCloudSetup).Stop)
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) resize(ctx context.Context, key string, sizeId string, diskGib int64) error {
	return self.actOn(ctx, key, func(setup *SidecarCloudSetup, id *Id, callback SidecarResultCallback) {
		setup.Resize(id, sizeId, diskGib<<30, callback)
	})
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) delete(ctx context.Context, key string, withStore bool) error {
	return self.actOn(ctx, key, func(setup *SidecarCloudSetup, id *Id, callback SidecarResultCallback) {
		setup.Delete(id, withStore, callback)
	})
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) deleteRemoved(ctx context.Context, key string, withStore bool) error {
	return self.actOn(ctx, key, func(setup *SidecarCloudSetup, id *Id, callback SidecarResultCallback) {
		setup.DeleteRemoved(id, withStore, callback)
	})
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) forget(ctx context.Context, key string) error {
	return self.actOn(ctx, key, (*SidecarCloudSetup).Forget)
}
