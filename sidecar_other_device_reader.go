//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/urnetwork/sidecar"
)

var errSidecarOtherDeviceUnavailable = errors.New("the opening member's device review is unavailable")

// SidecarOtherDeviceReader owns one app opening and the enrollment of its Core, or of the daemon it is attached to.
// Closing it retires its inventory and every preview from that opening.
type SidecarOtherDeviceReader struct {
	signIn   *sidecarDisclosureSignIn
	getEpoch uint64
	post     apiHttpPostInstallation
	scope    *sidecar.MemberDeviceScope
	// in place of scope where the daemon holds the opening
	remote          *sidecarRemoteReview
	actingSidecarId sidecar.Id
	ctx             context.Context
	stop            context.CancelFunc
	readTimeout     time.Duration
	// how often watch samples for a permanent change (sidecarApprovalsSettings.OtherDeviceWatchInterval)
	watchInterval time.Duration
	// how often watch asks the daemon that holds the opening (sidecarApprovalsSettings.OtherDeviceRemoteWatchInterval)
	remoteWatchInterval time.Duration
}

// OpenOtherDeviceReader opens a Settings reader on the app's opening Api
// and the exact network, member and sidecar the app expects.
func (self *Sidecar) OpenOtherDeviceReader(api *Api, expectedNetworkId, expectedMemberId, expectedSidecarId string) (*SidecarOtherDeviceReader, error) {
	return traceWithReturnError(func() (*SidecarOtherDeviceReader, error) {
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		sidecarId, sidecarErr := sidecar.ParseId(expectedSidecarId)
		if networkErr != nil || memberErr != nil || sidecarErr != nil ||
			networkId == (sidecar.Id{}) || memberId == (sidecar.Id{}) || sidecarId == (sidecar.Id{}) ||
			!self.stateLock.TryLock() {
			return nil, errSidecarOtherDeviceUnavailable
		}
		local, remote, settings, closed := self.local, self.remote, self.approvalsSettings, self.closed
		self.stateLock.Unlock()
		if closed || local == nil && remote == nil {
			return nil, errSidecarOtherDeviceUnavailable
		}
		signIn := captureSidecarDisclosureSignIn(self, local, api, networkId, memberId)
		if signIn == nil || signIn.daemon != nil && signIn.daemon.sidecar != sidecarId {
			return nil, errSidecarOtherDeviceUnavailable
		}
		if settings == nil {
			settings = defaultSidecarApprovalsSettings()
		}
		// an unwatched reader could not end while its review is idle
		if settings.OtherDeviceWatchInterval <= 0 || settings.OtherDeviceRemoteWatchInterval <= 0 {
			return nil, errSidecarOtherDeviceUnavailable
		}
		reader := &SidecarOtherDeviceReader{
			signIn: signIn, readTimeout: settings.ReadTimeout,
			watchInterval: settings.OtherDeviceWatchInterval, remoteWatchInterval: settings.OtherDeviceRemoteWatchInterval,
		}
		if err := signIn.withCurrent(func() error {
			reader.getEpoch = api.httpGetRawGeneration
			reader.post = api.captureHttpPostInstallationWithLock()
			return nil
		}); err != nil {
			return nil, errSidecarOtherDeviceUnavailable
		}
		reader.start()
		ctx, cancel := context.WithTimeout(reader.ctx, reader.readTimeout)
		defer cancel()
		if signIn.daemon != nil {
			if err := reader.openRemote(ctx); err != nil {
				reader.Close()
				return nil, err
			}
			go reader.watch()
			return reader, nil
		}
		scope, err := local.CaptureMemberDeviceScope(ctx, networkId, memberId, sidecarId)
		if err != nil || ctx.Err() != nil || !reader.publish(func() bool { return !scope.Retired() }) {
			reader.Close()
			return nil, sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
		}
		reader.scope = scope
		go reader.watch()
		return reader, nil
	})
}

// Opens the review in the daemon.
func (self *SidecarOtherDeviceReader) openRemote(ctx context.Context) error {
	reply := &sidecar.MemberReviewDevicesReply{}
	opened, err := openSidecarRemoteReview(ctx, self.signIn, sidecar.DaemonMethodMemberReviewDevices, &sidecar.MemberReviewOpenParams{}, reply)
	if err != nil {
		if errors.Is(err, errSidecarRemoteNoMethod) || !sidecarRemoteRefused(err) && !errors.Is(err, errSidecarDisclosureSignInChanged) {
			return err
		}
		if errors.Is(err, errSidecarDisclosureSignInChanged) {
			return errSidecarOtherDeviceUnavailable
		}
		return sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
	}
	opened.reviewId = reply.Review
	if reply.ActingSidecarId != self.signIn.daemon.sidecar || !self.publish(func() bool { return true }) {
		return errSidecarOtherDeviceUnavailable
	}
	self.remote, self.actingSidecarId = opened, reply.ActingSidecarId
	return nil
}

func (self *SidecarOtherDeviceReader) start() {
	ctx, stopSignIn := self.signIn.callContext()
	self.ctx = ctx
	stopStore := func() bool { return false }
	if store := self.signIn.store; store != nil {
		stopStore = context.AfterFunc(store.ctx, stopSignIn)
		if store.ctx.Err() != nil {
			stopSignIn()
		}
	}
	self.stop = func() {
		stopStore()
		stopSignIn()
	}
}

// Close ends this opening. A new review needs a fresh reader.
func (self *SidecarOtherDeviceReader) Close() {
	if self != nil && self.stop != nil {
		self.stop()
	}
}

// SidecarOtherDeviceInvalidationListener observes the permanent end of a reader.
// The notification can arrive on a Go thread.
type SidecarOtherDeviceInvalidationListener interface {
	OtherDeviceReaderInvalidated()
}

// AddInvalidationListener fires once, including for an already ended reader.
func (self *SidecarOtherDeviceReader) AddInvalidationListener(listener SidecarOtherDeviceInvalidationListener) Sub {
	if listener == nil {
		return newSub(func() {})
	}
	var ctx context.Context
	if self == nil || self.ctx == nil {
		ended, cancel := context.WithCancel(context.Background())
		cancel()
		ctx = ended
	} else {
		ctx = self.ctx
	}
	stop := context.AfterFunc(ctx, func() { trace(listener.OtherDeviceReaderInvalidated) })
	return newSub(func() { stop() })
}

func (self *SidecarOtherDeviceReader) watch() {
	defer self.Close()
	tick := time.NewTicker(self.watchInterval)
	defer tick.Stop()
	var remote <-chan time.Time
	if self.remote != nil {
		remoteTick := time.NewTicker(self.remoteWatchInterval)
		defer remoteTick.Stop()
		remote = remoteTick.C
	}
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-tick.C:
			if !self.IsActive() {
				return
			}
		case <-remote:
			if self.remote.ended(self.ctx) {
				return
			}
		}
	}
}

// IsActive checks for a permanent change of the app or enrolled actor. A reader
// can remain active while its verified source is temporarily unavailable.
func (self *SidecarOtherDeviceReader) IsActive() bool {
	if self == nil || self.ctx == nil || self.ctx.Err() != nil {
		return false
	}
	if self.signInEnded() || self.remote == nil && self.scope.Retired() {
		self.Close()
		return false
	}
	return self.ctx.Err() == nil
}

// Samples permanent sign-in and installation changes. The publication guard
// separately refuses any read that overlaps an occupied proof lock.
func (self *SidecarOtherDeviceReader) signInEnded() bool {
	signIn := self.signIn
	api := signIn.api
	if !api.authMutationLock.TryLock() {
		return false
	}
	defer api.authMutationLock.Unlock()
	if store := signIn.store; store != nil && store.authStateLock.TryLock() {
		ended := !store.networkCredentialStampCurrentWithLock(signIn.storeStamp)
		store.authStateLock.Unlock()
		if ended {
			return true
		}
	}
	if api.mutex.TryLock() {
		ended := !signIn.signedInWithApiLock() || api.deviceAuthGeneration != signIn.deviceEpoch ||
			!self.transportCurrentWithLock()
		api.mutex.Unlock()
		if ended {
			return true
		}
	}
	owner := signIn.owner
	if !owner.stateLock.TryLock() {
		return false
	}
	defer owner.stateLock.Unlock()
	return !signIn.sidecarCurrentWithLock()
}

func (self *SidecarOtherDeviceReader) transportCurrentWithLock() bool {
	api := self.signIn.api
	return api.httpGetRawGeneration == self.getEpoch && api.httpPostInstallationCurrentWithLock(self.post)
}

// Checks the opening sign-in and transports through the Core publication barrier.
func (self *SidecarOtherDeviceReader) publish(coreCurrent func() bool) bool {
	return self.signIn.withCurrent(func() error {
		if self.ctx.Err() != nil || !self.transportCurrentWithLock() || !coreCurrent() {
			return errSidecarOtherDeviceUnavailable
		}
		return self.ctx.Err()
	}) == nil
}

// GetActingSidecarId identifies the current-device marker in this opening.
func (self *SidecarOtherDeviceReader) GetActingSidecarId() *Id {
	if self == nil || self.scope == nil && self.remote == nil {
		return nil
	}
	if self.remote != nil {
		return sidecarIdOfValue(self.actingSidecarId)
	}
	return sidecarIdOfValue(self.scope.ActingSidecarId())
}

// SidecarOtherDeviceInventory is the opaque provenance of this opening's device
// list, including when only the current device is present.
type SidecarOtherDeviceInventory struct {
	reader    *SidecarOtherDeviceReader
	inventory *sidecar.MemberDeviceInventory
	// in place of inventory where the daemon holds it
	remote  *sidecarRemoteReview
	devices []*SidecarDevice
}

// GetDevices reads the current member's verified inventory on the caller's thread.
func (self *SidecarOtherDeviceReader) GetDevices() (*SidecarOtherDeviceInventory, error) {
	return traceWithReturnError(func() (*SidecarOtherDeviceInventory, error) {
		if !self.IsActive() || !self.publish(func() bool { return true }) {
			return nil, errSidecarOtherDeviceUnavailable
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.readTimeout)
		defer cancel()
		if self.remote != nil {
			return self.remoteDevices(ctx)
		}
		inventory, err := self.scope.Devices(ctx)
		if err != nil || ctx.Err() != nil || !self.publish(inventory.Current) {
			return nil, sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
		}
		return &SidecarOtherDeviceInventory{reader: self, inventory: inventory}, nil
	})
}

// member.review.devices.list's reply.
type sidecarControlReviewDevicesListReply struct {
	Review sidecar.Id `json:"review"`
	sidecarControlDevicesListReply
}

func (self *SidecarOtherDeviceReader) remoteDevices(ctx context.Context) (*SidecarOtherDeviceInventory, error) {
	reply := &sidecarControlReviewDevicesListReply{}
	params := &sidecar.MemberReviewParams{Network: self.signIn.daemon.network.String(), Review: self.remote.reviewId}
	if err := self.remote.read(ctx, sidecar.DaemonMethodMemberReviewDevicesList, params, reply, errSidecarOtherDeviceUnavailable); err != nil {
		return nil, err
	}
	if !self.publish(func() bool { return true }) {
		return nil, errSidecarOtherDeviceUnavailable
	}
	return &SidecarOtherDeviceInventory{
		reader: self, remote: self.remote.derived(reply.Review), devices: sidecarDevicesOfControl(reply.Devices),
	}, nil
}

// Whether a review the daemon holds still stands for this reader.
func (self *SidecarOtherDeviceReader) remoteCurrent(review *sidecarRemoteReview) error {
	ctx, cancel := context.WithTimeout(self.ctx, self.readTimeout)
	defer cancel()
	if err := review.current(ctx, errSidecarOtherDeviceUnavailable); err != nil {
		return err
	}
	if !self.publish(func() bool { return true }) {
		return errSidecarOtherDeviceUnavailable
	}
	return nil
}

// GetDevices projects the captured inventory if its source is still current.
func (self *SidecarOtherDeviceInventory) GetDevices() (*SidecarDeviceList, error) {
	return traceWithReturnError(func() (*SidecarDeviceList, error) {
		if self == nil || self.inventory == nil && self.remote == nil {
			return nil, errSidecarOtherDeviceUnavailable
		}
		list := NewSidecarDeviceList()
		if self.remote != nil {
			for _, device := range self.devices {
				copied := *device
				list.Add(&copied)
			}
			if err := self.reader.remoteCurrent(self.remote); err != nil {
				return nil, err
			}
			return list, nil
		}
		for _, row := range self.inventory.Devices() {
			list.Add(&SidecarDevice{
				SidecarId:        sidecarIdOfValue(row.SidecarId),
				Name:             row.Name,
				This:             row.This,
				ReadOnly:         row.ReadOnly,
				Ephemeral:        row.Ephemeral,
				CanApprove:       row.CanApprove,
				State:            row.State,
				RevokeReason:     row.RevokeReason,
				AdmittedMillis:   sidecarMillisOf(row.AdmittedAt),
				LastChangeMillis: sidecarMillisOf(row.LastChange),

				KeepsFilesFromMillis: sidecarMillisOf(row.KeepsFilesFrom),
				LetIn:                sidecarDeviceLetInOf(row.LetIn),
			})
		}
		if !self.reader.publish(self.inventory.Current) {
			return nil, errSidecarOtherDeviceUnavailable
		}
		return list, nil
	})
}

// SidecarOtherDeviceReview owns the exact native preview, its acting enrollment
// and the target admission. Keep this handle with the plan displayed to the user.
type SidecarOtherDeviceReview struct {
	reader *SidecarOtherDeviceReader
	review *sidecar.MemberDeviceReview
	// in place of review where the daemon holds it
	remote *sidecarRemoteReview
	reply  *sidecarControlDevicesPreviewReply
}

// PreviewRevokeDevice reads a plan or a typed refusal for the selected offer.
func (self *SidecarOtherDeviceReader) PreviewRevokeDevice(inventory *SidecarOtherDeviceInventory, targetId *Id,
	reason string, lostAtMillis, sinceN int64) (*SidecarOtherDeviceReview, error) {
	return traceWithReturnError(func() (*SidecarOtherDeviceReview, error) {
		if inventory == nil || inventory.reader != self || targetId == nil || targetId.id == ([16]byte{}) ||
			lostAtMillis < 0 || sinceN < 0 {
			return nil, errSidecarApprovalsArgument
		}
		if !self.IsActive() || !self.publish(func() bool { return true }) {
			return nil, errSidecarOtherDeviceUnavailable
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.readTimeout)
		defer cancel()
		if self.remote != nil {
			return self.remotePreview(ctx, inventory, targetId, reason, lostAtMillis, sinceN)
		}
		lostAt := time.Time{}
		if lostAtMillis != 0 {
			lostAt = time.UnixMilli(lostAtMillis)
		}
		review, err := inventory.inventory.PreviewRevoke(ctx, sidecar.Id(targetId.id), reason, lostAt, uint64(sinceN))
		if err != nil || ctx.Err() != nil || !self.publish(review.Current) {
			return nil, sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
		}
		return &SidecarOtherDeviceReview{reader: self, review: review}, nil
	})
}

// member.review.devices.preview's reply.
type sidecarControlReviewDevicesPreviewReply struct {
	Review sidecar.Id `json:"review"`
	sidecarControlDevicesPreviewReply
}

func (self *SidecarOtherDeviceReader) remotePreview(ctx context.Context, inventory *SidecarOtherDeviceInventory, targetId *Id,
	reason string, lostAtMillis, sinceN int64) (*SidecarOtherDeviceReview, error) {
	reply := &sidecarControlReviewDevicesPreviewReply{}
	params := &sidecar.MemberReviewDevicesPreviewParams{
		Network: self.signIn.daemon.network.String(), Review: inventory.remote.reviewId, SidecarId: sidecar.Id(targetId.id),
		Reason: reason, LostAtMs: lostAtMillis, SinceN: uint64(sinceN),
	}
	if err := inventory.remote.read(ctx, sidecar.DaemonMethodMemberReviewDevicesPreview, params, reply, errSidecarOtherDeviceUnavailable); err != nil {
		return nil, err
	}
	if !self.publish(func() bool { return true }) {
		return nil, errSidecarOtherDeviceUnavailable
	}
	return &SidecarOtherDeviceReview{
		reader: self, remote: self.remote.derived(reply.Review), reply: &reply.sidecarControlDevicesPreviewReply,
	}, nil
}

func (self *SidecarOtherDeviceReview) remotePlan() (*SidecarRevokePlan, error) {
	plan, err := sidecarRevokePlanOfControl(self.reply)
	var refusal *sidecarDeviceRefusalError
	if errors.As(err, &refusal) {
		plan, err = sidecarRevokeRefusalOf(err), nil
	}
	if err != nil || plan.ParksSelfPosition < 0 || plan.SinceN < 0 {
		return nil, sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
	}
	if err := self.reader.remoteCurrent(self.remote); err != nil {
		return nil, err
	}
	return plan, nil
}

// GetPlan returns the exact plan or typed refusal when its read can still be
// published. Its fields are copies of the original native review.
func (self *SidecarOtherDeviceReview) GetPlan() (*SidecarRevokePlan, error) {
	return traceWithReturnError(func() (*SidecarRevokePlan, error) {
		if self != nil && self.remote != nil {
			return self.remotePlan()
		}
		if self == nil || self.review == nil {
			return nil, errSidecarOtherDeviceUnavailable
		}
		plan, err := self.review.Plan()
		if errors.Is(err, sidecar.ErrMemberDeviceScopeUnavailable) {
			return nil, sidecarFixedError(errSidecarOtherDeviceUnavailable, err)
		}
		var answer *SidecarRevokePlan
		if err != nil {
			answer = sidecarRevokeRefusalOf(err)
			if answer.ParksSelfPosition < 0 {
				return nil, errSidecarOtherDeviceUnavailable
			}
		} else {
			answer = sidecarOtherDevicePlanOf(plan)
		}
		if answer == nil || !self.reader.publish(self.review.Current) {
			return nil, errSidecarOtherDeviceUnavailable
		}
		return answer, nil
	})
}

func sidecarOtherDevicePlanOf(plan *sidecar.DeviceRevokePlan) *SidecarRevokePlan {
	if plan.SinceN > math.MaxInt64 || plan.Signatures > math.MaxInt32 {
		return nil
	}
	bound := &SidecarRevokePlan{
		PlanId:      sidecarIdOfValue(plan.PlanId),
		SidecarId:   sidecarIdOfValue(plan.SidecarId),
		Name:        plan.Name,
		Reason:      plan.Reason,
		SinceN:      int64(plan.SinceN),
		SinceMillis: sidecarMillisOf(plan.SinceTime),
		Items:       NewSidecarRevokeItemList(),
		Signatures:  int32(plan.Signatures),
		Presence:    plan.Presence,
	}
	if plan.Loses != nil {
		if plan.Loses.KeepsFromN > math.MaxInt64 {
			return nil
		}
		bound.setLoses(plan.Loses)
	}
	for _, item := range plan.Items {
		if item.Position > math.MaxInt64 {
			return nil
		}
		bound.Items.Add(&SidecarRevokeItem{
			Effect: item.Effect, Kind: item.Kind, Name: item.Name,
			Id: item.Id, Position: int64(item.Position),
		})
	}
	return bound
}
