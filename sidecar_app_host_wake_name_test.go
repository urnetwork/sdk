//go:build !ios_extension && !js && !ios && !android

package sdk

// The news about the network's name in what a wake tells of.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Each piece of news is told once, two at a time are one notice that says the same, and a notice goes once its news is over.
// An answer that didn't come ends nothing.
func TestSidecarAppToldRecordOfTheName(t *testing.T) {
	found := func(record *sidecarAppToldRecord, wanted sidecarAppNotifications, ids []string) ([]*SidecarWakeNotice, []string, *sidecarAppToldRecord) {
		notices, ended, next := record.found(testAppInstance, &sidecarAppWaiting{nameIds: ids}, wanted, time.Now())
		return notices, ended, testAppShown(next, notices)
	}
	record := &sidecarAppToldRecord{}
	notices, _, _ := found(record, sidecarAppNotifications{approvals: true, mail: true, finishes: true}, []string{"notice:one:pending"})
	connect.AssertEqual(t, len(notices), 0)

	notices, ended, record := found(record, testAppAllWanted, []string{"notice:one:pending"})
	connect.AssertEqual(t, len(notices), 1)
	pending := notices[0]
	connect.AssertEqual(t, []any{pending.KindId, pending.TargetId, pending.Link, pending.Count}, []any{"network_name", "", "network_name", 1})
	connect.AssertEqual(t, len(ended), 0)
	notices, ended, record = found(record, testAppAllWanted, []string{"notice:one:pending"})
	connect.AssertEqual(t, len(notices)+len(ended), 0)
	notices, ended, record = found(record, testAppAllWanted, nil)
	connect.AssertEqual(t, len(notices)+len(ended), 0)

	// the claim went on, and a case waits for an answer
	notices, ended, record = found(record, testAppAllWanted, []string{"notice:one:paused", "case:two:open"})
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, []any{notices[0].TargetId, notices[0].Link, notices[0].Count, len(notices[0].members)}, []any{"", "network_name", 1, 2})
	connect.AssertEqual(t, slices.Contains(ended, pending.Key), true)
	both := notices[0].Key
	notices, ended, record = found(record, testAppAllWanted, []string{"case:two:open"})
	connect.AssertEqual(t, len(notices), 0)
	connect.AssertEqual(t, slices.Contains(ended, both), false)
	_, ended, record = found(record, testAppAllWanted, []string{})
	connect.AssertEqual(t, slices.Contains(ended, both), true)
	connect.AssertEqual(t, len(record.Names)+len(record.Many), 0)
}

// The name is asked about once in a wake for the core or in an app's own look, and in no other. What was found stands for all
// of the wake's reads.
func TestSidecarAppHostAsksAboutTheNameOnceAWake(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(&SidecarNotificationsAllowed{Security: true})
		results, _ := host.wake(SidecarWakeClassCore)
		role := host.opened("online", "")
		role.held(true)
		role.waits(nil)
		testAppAfter(sidecarAppWakeReadAgain)
		role.waits(&sidecarAppWaiting{nameIds: []string{"notice:one:pending"}})
		for range sidecarAppWakeReadCount - 1 {
			testAppAfter(sidecarAppWakeReadAgain)
			role.waits(testAppApprovals())
		}
		var asked []bool
		role.platform.set(func() { asked = slices.Clone(role.namesAsked) })
		connect.AssertEqual(t, asked[:3], []bool{true, true, false})
		role.finishClose()
		connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, results)), []string{"network_name "})

		results, _ = host.wake(SidecarWakeClassEvs)
		role = host.opened("online", "")
		role.held(true)
		for range sidecarAppWakeReadCount {
			role.waits(testAppApprovals("one"))
			testAppAfter(sidecarAppWakeReadAgain)
		}
		role.platform.set(func() { asked = slices.Clone(role.namesAsked) })
		connect.AssertEqual(t, slices.Contains(asked, true), false)
		role.finishClose()
		testAppWakeResult(t, results)
	})
}

type testAppNameSource func(ctx context.Context) ([]string, error)

func (self testAppNameSource) sidecarNameNoticeIds(ctx context.Context) ([]string, error) {
	return self(ctx)
}

// Nothing new is an answer, and no answer is none.
func TestSidecarAppReadsTheNameBesideTheRest(t *testing.T) {
	read := func(source sidecarAppNameSource) []string { return sidecarAppReadName(t.Context(), source)() }
	connect.AssertEqual(t, read(testAppNameSource(func(context.Context) ([]string, error) { return nil, nil })), []string{})
	connect.AssertEqual(t, read(testAppNameSource(func(context.Context) ([]string, error) { return []string{"one"}, nil })), []string{"one"})
	connect.AssertEqual(t, read(testAppNameSource(func(context.Context) ([]string, error) { return []string{"one"}, errors.New("no answer") })) == nil, true)
	connect.AssertEqual(t, (&sidecarAppLocal{}).readName(t.Context())() == nil, true)
}
