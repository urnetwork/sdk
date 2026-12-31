//go:build !ios_extension && !js

// The calendar selection tests use the same in-memory approvals backend as the desktop tests.
package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The hash a test's daemon names a request by.
const testShownSha256 = "5b0c1f7d9e2a4c6885b1d3f7a9c0e2468ace13579bdf02468ace13579bdf0246"

// A test's backend: the items it holds, and the decisions it took.
type testApprovalsBackend struct {
	stateLock sync.Mutex
	items     []*SidecarApprovalItem
	decided   []string
	// each decision's selection, nil for none
	selections [][]uint32
	// the sources no read reaches now
	unread []sidecarApprovalSource
	// whose items a read answers, what a read answers in place of them, and what comes in the middle of one
	of      sidecarApprovalsReader
	err     error
	midRead func()
	// what comes once a read has been answered whole
	afterRead func()
	answered  bool
	// the previews each read asked for
	previews []bool
	// the member's devices, nil where they can't be read
	listed []*SidecarDevice
	// what the read of the agents' requests met
	requestsErr error
	// what a revocation answers, nil for a refusal
	revoked *sidecarRevokeOutcome
	// the proposals that this device's act leaves waiting for others
	opens []*SidecarApprovalItem
}

func (self *testApprovalsBackend) set(items ...*SidecarApprovalItem) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.items = items
}

func (self *testApprovalsBackend) reader() sidecarApprovalsReader {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	of := self.of
	if self.afterRead != nil && self.answered {
		// this look is the read's last, and finds nothing yet
		self.afterRead()
		self.afterRead = nil
	}
	self.answered = false
	return of
}

func (self *testApprovalsBackend) pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.previews = append(self.previews, preview)
	if self.err != nil {
		return nil, self.err
	}
	if self.midRead != nil {
		defer self.midRead()
	}
	self.answered = true
	items := []*SidecarApprovalItem{}
	for _, item := range self.items {
		if slices.Contains(self.unread, item.source) {
			continue
		}
		copied := *item
		items = append(items, &copied)
	}
	return &sidecarApprovalsPending{items: items, unread: slices.Clone(self.unread), requestsErr: self.requestsErr}, nil
}

func (self *testApprovalsBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.decided = append(self.decided, item.ApprovalId.String()+" "+decision)
	self.selections = append(self.selections, selected)
	self.items = slices.DeleteFunc(self.items, func(each *SidecarApprovalItem) bool { return each.ApprovalId.Cmp(item.ApprovalId) == 0 })
	self.items = append(self.items, self.opens...)
	return "", nil
}

func (self *testApprovalsBackend) devices(ctx context.Context) ([]*SidecarDevice, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.listed == nil {
		return nil, sidecar.ErrSidecarDevicesPrecondition
	}
	return slices.Clone(self.listed), nil
}

func (self *testApprovalsBackend) openAdmission(ctx context.Context, sidecarId sidecar.Id, memberId sidecar.Id) (sidecar.Id, error) {
	return sidecar.Id{}, errSidecarApprovalUnknown
}

func (self *testApprovalsBackend) nameDevice(ctx context.Context, sidecarId sidecar.Id, name string) (string, error) {
	return "", sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) previewRevoke(ctx context.Context, sidecarId sidecar.Id, reason string, lostAt time.Time, sinceN uint64) (*SidecarRevokePlan, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) previewAlarm(ctx context.Context, approvalId sidecar.Id) (*SidecarRevokePlan, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice, signer SidecarPresenceSigner) (*sidecarRevokeOutcome, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.revoked != nil {
		self.items = append(self.items, self.opens...)
		return self.revoked, nil
	}
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

// One call of a callback, answered.
func awaitTestApprovalsResult(t *testing.T, call func(callback SidecarResultCallback)) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	call(callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		t.Fatal("the call never answered")
		return nil
	}
}
