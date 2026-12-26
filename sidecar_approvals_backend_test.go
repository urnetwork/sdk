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

// A test's backend: the items it holds, and the decisions it took.
type testApprovalsBackend struct {
	stateLock sync.Mutex
	items     []*SidecarApprovalItem
	decided   []string
	// each decision's selection, nil for none
	selections [][]uint32
	// the previews each read asked for
	previews []bool
	// the member's devices, nil where they can't be read
	listed []*SidecarDevice
	// what the read of the agents' requests met
	requestsErr error
}

func (self *testApprovalsBackend) set(items ...*SidecarApprovalItem) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.items = items
}

func (self *testApprovalsBackend) pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.previews = append(self.previews, preview)
	items := []*SidecarApprovalItem{}
	for _, item := range self.items {
		copied := *item
		items = append(items, &copied)
	}
	return &sidecarApprovalsPending{items: items, requestsErr: self.requestsErr}, nil
}

func (self *testApprovalsBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.decided = append(self.decided, item.ApprovalId.String()+" "+decision)
	self.selections = append(self.selections, selected)
	self.items = slices.DeleteFunc(self.items, func(each *SidecarApprovalItem) bool { return each.ApprovalId.Cmp(item.ApprovalId) == 0 })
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

func (self *testApprovalsBackend) previewRevoke(ctx context.Context, sidecarId sidecar.Id, reason string, lostAt time.Time, sinceN uint64) (*SidecarRevokePlan, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice, signer SidecarPresenceSigner) (*sidecarRevokeOutcome, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) previewAlarm(ctx context.Context, approvalId sidecar.Id) (*SidecarRevokePlan, error) {
	return nil, sidecar.ErrSidecarDevicesPrecondition
}

func (self *testApprovalsBackend) revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error) {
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
