//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The create network form's network name: the name check the form draws
// (SetNetworkName, GetNetworkNameCheck, AddNetworkNameCheckListener; the rule
// is in network_name_check.go), and a one-off check of a name (NetworkCheck).
type NetworkNameValidationViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api *Api

	// device *BringYourDevice

	stateLock sync.Mutex

	isValidating bool
	networkCheck *networkCheck
	nameCheck    *networkNameCheck
}

func NewNetworkNameValidationViewController(api *Api) *NetworkNameValidationViewController {
	return newNetworkNameValidationViewController(context.Background(), api)
}

func newNetworkNameValidationViewController(ctx context.Context, api *Api) *NetworkNameValidationViewController {
	return newNetworkNameValidationViewControllerWithSettings(ctx, api, defaultNetworkNameCheckSettings(), apiNetworkNameCheckFunc(api))
}

func newNetworkNameValidationViewControllerWithSettings(
	ctx context.Context,
	api *Api,
	nameCheckSettings *networkNameCheckSettings,
	check networkNameCheckFunc,
) *NetworkNameValidationViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &NetworkNameValidationViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		api:    api,

		isValidating: false,
		networkCheck: newNetworkCheck(cancelCtx, api, defaultNetworkCheckTimeout),
		nameCheck:    newNetworkNameCheck(cancelCtx, nameCheckSettings, check),
	}
	return vc
}

func (self *NetworkNameValidationViewController) Start() {
	// FIXME
}

func (self *NetworkNameValidationViewController) Stop() {
	// FIXME
}

func (self *NetworkNameValidationViewController) Close() {
	connect.DefaultLogger().Info("[nnvvc]close")

	self.nameCheck.close()
	self.cancel()
}

// The text of the form's network name field changed, or the form set it (a
// suggested name, or "" for a form opened again). Call it on every edit: the
// check debounces, runs, times out and re-runs a failed check itself, and an
// unchanged name keeps its state.
func (self *NetworkNameValidationViewController) SetNetworkName(networkName string) {
	self.nameCheck.setNetworkName(networkName)
}

// The network name check as the form draws it now: its state, and whether the
// name may go to network create.
func (self *NetworkNameValidationViewController) GetNetworkNameCheck() *NetworkNameCheckSnapshot {
	return self.nameCheck.getSnapshot()
}

// Each later change of the network name check, coalesced, on an sdk goroutine.
// Read GetNetworkNameCheck for the state when the listener is added.
func (self *NetworkNameValidationViewController) AddNetworkNameCheckListener(listener NetworkNameCheckListener) Sub {
	return self.nameCheck.addListener(listener)
}

// One check of a name, answered to the callback when no later check was queued
// meanwhile. The create form draws GetNetworkNameCheck instead, which decides
// what a failed or unanswered check means.
func (self *NetworkNameValidationViewController) NetworkCheck(networkName string, callback NetworkCheckCallback) {
	self.networkCheck.Queue(networkName, callback)
}

type networkCheck struct {
	ctx    context.Context
	cancel context.CancelFunc

	api *Api

	timeout time.Duration

	stateLock sync.Mutex

	monitor *connect.Monitor

	updateCount int
	networkName string
	callback    NetworkCheckCallback
}

func newNetworkCheck(
	ctx context.Context,
	api *Api,
	timeout time.Duration,
) *networkCheck {
	cancelCtx, cancel := context.WithCancel(ctx)
	networkCheck := &networkCheck{
		ctx:         cancelCtx,
		cancel:      cancel,
		api:         api,
		timeout:     timeout,
		stateLock:   sync.Mutex{},
		monitor:     connect.NewMonitor(),
		updateCount: 0,
	}
	go connect.HandleError(networkCheck.run)
	return networkCheck
}

func (self *networkCheck) run() {
	for {
		self.stateLock.Lock()
		notify := self.monitor.NotifyChannel()
		networkName := self.networkName
		updateCount := self.updateCount
		callback := self.callback
		self.stateLock.Unlock()

		if 0 < updateCount {
			done := make(chan struct{})

			self.api.NetworkCheck(
				&NetworkCheckArgs{
					NetworkName: networkName,
				},
				connect.NewApiCallback[*NetworkCheckResult](func(result *NetworkCheckResult, err error) {
					self.stateLock.Lock()
					head := (updateCount == self.updateCount)
					self.stateLock.Unlock()
					if head {
						callback.Result(result, err)
					}
					close(done)
				}),
			)

			select {
			case <-self.ctx.Done():
				return
			case <-done:
				// continue
			case <-time.After(self.timeout):
				// continue
			}
		}

		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		}
	}
}

func (self *networkCheck) Queue(networkName string, callback NetworkCheckCallback) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.updateCount += 1
	self.networkName = networkName
	self.callback = callback
	self.monitor.NotifyAll()
}

func (self *networkCheck) Close() {
	self.cancel()
}
