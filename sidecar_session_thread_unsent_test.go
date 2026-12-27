//go:build !ios_extension && !js

package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A thread whose member's own answers can be read.
type testThreadWithAnswers struct {
	sidecarTestThreadSource
	stateLock sync.Mutex
	listeners []func(approvalIds []string)
	endCount  int
}

func (self *testThreadWithAnswers) unsentAnswers(changed func(approvalIds []string)) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listeners = append(self.listeners, changed)
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.endCount += 1
	}
}

// How many listeners there were, and how many are left.
func (self *testThreadWithAnswers) counts() (count int, left int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.listeners), len(self.listeners) - self.endCount
}

func (self *testThreadWithAnswers) says(approvalIds ...string) {
	self.stateLock.Lock()
	changed := self.listeners[len(self.listeners)-1]
	self.stateLock.Unlock()
	changed(approvalIds)
	sidecarViewSettle()
}

// An approval that the person answered here says so until the answer is sent, and the thread listens for it only while it
// shows and one waits.
func TestSidecarThreadSaysThatAnAnswerWaits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.exchange(0, 1)
		source := &testThreadWithAnswers{sidecarTestThreadSource: sidecarTestThreadSource{thread}}
		app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, source, sidecarTestThreadAgentId, "",
			defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil))
		requireCounts := func(what string, wantCount int, wantLeft int) {
			t.Helper()
			if count, left := source.counts(); count != wantCount || left != wantLeft {
				t.Errorf("%s: %d listeners, %d left", what, count, left)
			}
		}
		unsent := func() (approvalIds []string) {
			for _, row := range app.GetSnapshot().Waiting.getAll() {
				if row.Approval != nil && row.Approval.AnswerUnsent {
					approvalIds = append(approvalIds, row.Approval.ApprovalId)
				}
			}
			return
		}
		app.Start()
		sidecarViewSettle()
		requireCounts("nothing waits", 0, 0)

		thread.emit(`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it","evidence":["device"]}`)
		thread.emit(`{"type":"approval_pending","approvalId":"p2","kind":"send","text":"send it too","evidence":["device"]}`)
		sidecarViewSettle()
		requireCounts("two wait", 1, 1)
		if ids := unsent(); len(ids) != 0 {
			t.Errorf("nobody answered %q", ids)
		}
		source.says("p2", "another run's")
		if ids := unsent(); !slices.Equal(ids, []string{"p2"}) {
			t.Errorf("the answers that wait: %q", ids)
		}

		app.Stop()
		sidecarViewSettle()
		requireCounts("the page is away", 1, 0)
		app.Start()
		sidecarViewSettle()
		requireCounts("it is back", 2, 1)
		source.says()
		if ids := unsent(); len(ids) != 0 {
			t.Errorf("sent, and still said to wait: %q", ids)
		}

		thread.emit(`{"type":"approval_resolved","approvalId":"p2","state":"approved"}`)
		thread.emit(`{"type":"approval_resolved","approvalId":"p1","state":"denied"}`)
		sidecarViewSettle()
		requireCounts("none waits any more", 2, 0)
		app.Close()
	})
}

// The approvals' list as a thread hears it.
func TestSidecarThreadHearsOfUnsentAnswers(t *testing.T) {
	first, second := newId([16]byte(sidecar.NewId())), newId([16]byte(sidecar.NewId()))
	pending := NewSidecarApprovalList()
	pending.addAll(&SidecarApprovalItem{ApprovalId: first}, &SidecarApprovalItem{ApprovalId: second, AnswerUnsent: true}, &SidecarApprovalItem{AnswerUnsent: true})
	heard := [][]string{}
	listener := sidecarThreadUnsentListener(func(approvalIds []string) { heard = append(heard, approvalIds) })
	listener.ApprovalsChanged(nil)
	listener.ApprovalsChanged(pending)
	if len(heard) != 1 || !slices.Equal(heard[0], []string{second.String()}) {
		t.Errorf("heard %q", heard)
	}
}
