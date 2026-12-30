//go:build !ios_extension && !js

package sdk

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// A daemon that lists the disclosures of a device that may still start: then it can't say whose they are to acknowledge.
type testBridgeDisclosureDaemon struct {
	*testDisclosureDaemon
	// where the start is while the acknowledgments don't read
	unread bool
	start  string
}

func (self *testBridgeDisclosureDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.testDisclosureDaemon.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if list, ok := result.(*sidecar.ComputeDisclosureList); ok && self.unread {
		list.Start = self.start
		for _, view := range list.Disclosures {
			view.Scope, view.Acknowledged = "", 0
			view.Covered = !view.Asks
		}
	}
	return nil
}

func (self *testBridgeDisclosureDaemon) set(unread bool, start string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.unread, self.start = unread, start
}

// The network's lists of a test, with what publishing them tells read from a daemon.
type testBridgeDaemonSource struct {
	*testBridgeSource
	core *sidecarBridgeCoreSource
}

func (self *testBridgeDaemonSource) disclosure(ctx context.Context) (*SidecarDisclosureText, bool, error) {
	return self.core.disclosure(ctx)
}

func (self *testBridgeDaemonSource) openDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.core.openDisclosure(ctx, text)
}

func (self *testBridgeDaemonSource) acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.core.acknowledgeDisclosure(ctx, text)
}

// testSdkDisclosurePolicy with what Bridge tells others.
func testBridgeDisclosurePolicy() *sidecar.ComputePolicy {
	policy := testSdkDisclosurePolicy()
	policy.Disclosures = append(policy.Disclosures, &sidecar.ComputePolicyDisclosure{
		Id: SidecarBridgeDisclosureId, Version: 1, GraceDays: 14, SinceMs: 1796083200000, Locales: []*sidecar.ComputePolicyDisclosureText{
			{Locale: "en", Summary: "Every device sees them.", Exposed: []string{"Its ports."}, Private: []string{"What they serve."}},
		},
	})
	return policy
}

// Bridge over a daemon whose policy is policy, as it is once the person opened it.
func openTestBridgeDaemonView(t *testing.T, ownerCtx context.Context, policy *sidecar.ComputePolicy, start func(daemon *testBridgeDisclosureDaemon)) (*testBridgeDisclosureDaemon, *SidecarBridgeViewController) {
	t.Helper()
	daemon := &testBridgeDisclosureDaemon{testDisclosureDaemon: newTestDisclosureDaemon(t, &testSdkDisclosureSource{policy: policy})}
	start(daemon)
	source := &testBridgeDaemonSource{testBridgeSource: newTestBridgeSource(testBridgeList(testBridgeOwn(""))), core: &sidecarBridgeCoreSource{owner: newTestDisclosureSidecar(daemon)}}
	view := newSidecarBridgeViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarBridgeSettings())
	view.Start()
	synctest.Wait()
	return daemon, view
}

// While the device still starts, as right after a pairing, its daemon can't say whose the text is to acknowledge. The
// page goes on loading then, says that it can't read it once the start is held up, and never that it is an Owner's or
// Admin's. It reads again by itself, and the person accepts the text over the daemon.
func TestSidecarBridgeWaitsForWhoseTheTextIs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		daemon, view := openTestBridgeDaemonView(t, ownerCtx, testBridgeDisclosurePolicy(), func(daemon *testBridgeDisclosureDaemon) {
			daemon.set(true, sidecar.DaemonStartRuns)
		})
		requireState := func(step string, want string) *SidecarBridgeLive {
			t.Helper()
			live := view.GetSnapshot().Live
			if live.StateId != want {
				t.Fatalf("%s: %+v, want %s", step, live, want)
			}
			return live
		}
		requireState("the device starts", SidecarBridgeLiveLoading)
		daemon.set(true, sidecar.DaemonStartWaits)
		time.Sleep(sidecarViewStartInterval)
		synctest.Wait()
		requireState("the start is held up", SidecarBridgeLiveUnknown)
		daemon.set(false, "")
		time.Sleep(sidecarViewStartWaitsInterval)
		synctest.Wait()
		live := requireState("the device stands", SidecarBridgeLiveReview)
		view.OpenDisclosure(live.Disclosure.Version)
		synctest.Wait()
		if live = requireState("all of it is open", SidecarBridgeLiveReview); !live.CanAcknowledge {
			t.Fatalf("opened: %+v", live)
		}
		view.AcknowledgeDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		requireState("accepted", SidecarBridgeLiveOn)
		if acknowledged, opened := daemon.recorded(); acknowledged[SidecarBridgeDisclosureId] != 1 || opened[SidecarBridgeDisclosureId] != 1 {
			t.Fatalf("the daemon has %v accepted and %v opened", acknowledged, opened)
		}
	})
}

// A device without a policy, or whose policy lacks the text, says that it can't be read. So does one that stands and whose
// acknowledgments don't read. None of them is loading for good.
func TestSidecarBridgeSaysThatTheTextCantBeRead(t *testing.T) {
	for _, test := range []struct {
		name   string
		policy *sidecar.ComputePolicy
		unread bool
	}{
		{name: "no policy"},
		{name: "a policy without the text", policy: testSdkDisclosurePolicy()},
		{name: "acknowledgments that don't read", policy: testBridgeDisclosurePolicy(), unread: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				_, view := openTestBridgeDaemonView(t, ownerCtx, test.policy, func(daemon *testBridgeDisclosureDaemon) { daemon.set(test.unread, "") })
				if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveUnknown || live.Disclosure != nil {
					t.Fatalf("what the page tells others: %+v", live)
				}
			})
		})
	}
}
