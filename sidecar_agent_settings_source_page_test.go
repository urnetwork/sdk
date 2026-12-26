//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testAgentSettingsPageThreads struct {
	weekly   *sidecar.ThreadWeekly
	policies []sidecar.ThreadFinishPolicy
	// one that ended on another device, which this one hears of as it settles
	endedElsewhere string
	origins        []sidecar.SidecarActOrigin
}

func (self *testAgentSettingsPageThreads) ThreadReview(ctx context.Context) (*sidecar.ThreadReview, error) {
	return &sidecar.ThreadReview{Cursor: "1", Weekly: self.weekly}, nil
}

func (self *testAgentSettingsPageThreads) SetThreadWeekly(weekly *sidecar.ThreadWeekly, act sidecar.SidecarActOrigin) error {
	self.weekly, self.origins = weekly, append(self.origins, act)
	return nil
}

func (self *testAgentSettingsPageThreads) SettleThreadFinishes(ctx context.Context) error {
	return self.end(self.endedElsewhere)
}

func (self *testAgentSettingsPageThreads) ThreadFinishPolicies() ([]sidecar.ThreadFinishPolicy, error) {
	return slices.Clone(self.policies), nil
}

func (self *testAgentSettingsPageThreads) RevokeThreadFinish(policy sidecar.ThreadFinishPolicy, origin sidecar.SidecarActOrigin) error {
	self.origins = append(self.origins, origin)
	if !slices.Contains(self.policies, policy) {
		return sidecar.ErrThreadReviewChanged
	}
	return self.end(policy.ApprovalId)
}

func (self *testAgentSettingsPageThreads) end(approvalId string) error {
	for i, policy := range self.policies {
		if approvalId != "" && policy.ApprovalId == approvalId {
			self.policies[i].Standing, self.policies[i].ApprovalId, self.policies[i].AllowedMs = false, "", 0
		}
	}
	return nil
}

func newTestAgentSettingsPageSource(threads *testAgentSettingsPageThreads) *sidecarAgentSettingsPageSource {
	return &sidecarAgentSettingsPageSource{
		threads: func() (sidecarAgentSettingsPageThreads, error) {
			if threads == nil {
				return nil, &sidecarReadError{state: SidecarReadUnavailable}
			}
			return threads, nil
		},
		watch: func(changed func(review *sidecar.ThreadReview)) Sub {
			changed(nil)
			if threads != nil {
				review, _ := threads.ThreadReview(context.Background())
				changed(review)
			}
			return newSub(func() {})
		},
	}
}

// A browser turns its own weekly digest on and off, and writes over no other choice than the one that was shown.
func TestSidecarAgentSettingsPageSetsTheWeeklyDigest(t *testing.T) {
	ctx := t.Context()
	threads := &testAgentSettingsPageThreads{}
	source := newTestAgentSettingsPageSource(threads)
	off, err := source.digest(ctx)
	if err != nil || *off != (sidecarAgentDigest{}) {
		t.Fatalf("at first %+v, %v", off, err)
	}
	monday := sidecarAgentDigest{on: true, day: 1, hour: 9, minute: 30}
	if err := source.setDigest(ctx, *off, monday); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, sidecar.ThreadWeekly{Day: 1, Hour: 9, Minute: 30}, *threads.weekly)
	connect.AssertEqual(t, []sidecar.SidecarActOrigin{sidecar.SidecarActConfirmed}, threads.origins)
	heard := []sidecarAgentDigest{}
	failed := 0
	source.listen(func(digest *sidecarAgentDigest, err error) {
		if err != nil {
			failed += 1
			return
		}
		heard = append(heard, *digest)
	})
	connect.AssertEqual(t, []sidecarAgentDigest{monday}, heard)
	connect.AssertEqual(t, 1, failed)

	var refused *sidecarAgentSettingsError
	if err := source.setDigest(ctx, *off, sidecarAgentDigest{on: true, day: 2}); !errors.As(err, &refused) || refused.id != SidecarAgentErrorChanged {
		t.Fatalf("a choice that was not shown is written over: %v", err)
	}
	if err := source.setDigest(ctx, monday, sidecarAgentDigest{}); err != nil || threads.weekly != nil {
		t.Fatalf("still on %+v, %v", threads.weekly, err)
	}
}

// What a person allowed on this browser is listed whole and taken back exactly, and what ended on another device is not
// listed as standing.
func TestSidecarAgentSettingsPageTakesBackAStandingApproval(t *testing.T) {
	ctx := t.Context()
	standing := func(repository string, approvalId string) sidecar.ThreadFinishPolicy {
		return sidecar.ThreadFinishPolicy{
			Repository: repository, Target: "main", Remote: "origin", Destination: "https://git.example/" + repository,
			Practice: sidecar.ThreadFinishMerge, Standing: true, ApprovalId: approvalId, AllowedMs: 7,
		}
	}
	threads := &testAgentSettingsPageThreads{policies: []sidecar.ThreadFinishPolicy{standing("one", "a1"), standing("two", "a2"), standing("three", "a3")}, endedElsewhere: "a3"}
	source := newTestAgentSettingsPageSource(threads)
	approvals, err := source.approvals(ctx)
	if err != nil || len(approvals) != 3 || !approvals[0].standing || !approvals[1].standing || approvals[2].standing {
		t.Fatalf("%+v, %v", approvals, err)
	}
	if err := source.revoke(ctx, approvals[0]); err != nil {
		t.Fatal(err)
	}
	now, err := source.approvals(ctx)
	if err != nil || len(now) != 3 || now[0].standing || !now[1].standing || now[0].practice != sidecar.ThreadFinishMerge {
		t.Fatalf("after it was taken back %+v, %v", now, err)
	}
	// it is gone, and another yes would be another one
	var refused *sidecarAgentSettingsError
	for _, approval := range []sidecarAgentApproval{approvals[0], now[0]} {
		if err := source.revoke(ctx, approval); !errors.As(err, &refused) || refused.id != SidecarAgentErrorChanged {
			t.Fatalf("one that doesn't stand is taken back: %v", err)
		}
	}
	connect.AssertEqual(t, []sidecar.SidecarActOrigin{sidecar.SidecarActConfirmed}, threads.origins)

	// one that can't be shown is no list without it
	threads.policies = append(threads.policies, standing("fo\nur", "a4"))
	if now, err := source.approvals(ctx); err == nil {
		t.Fatalf("an approval that nobody sees: %+v", now)
	}
}

// A page with no harness says so of each part, and has no folder at all.
func TestSidecarAgentSettingsPageWithoutAHarness(t *testing.T) {
	ctx := t.Context()
	source := newTestAgentSettingsPageSource(nil)
	unavailable := func(what string, err error) {
		t.Helper()
		var read *sidecarReadError
		if !errors.As(err, &read) || read.state != SidecarReadUnavailable {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err := source.digest(ctx)
	unavailable("the digest", err)
	unavailable("its switch", source.setDigest(ctx, sidecarAgentDigest{}, sidecarAgentDigest{on: true}))
	_, err = source.approvals(ctx)
	unavailable("the approvals", err)
	unavailable("taking back", source.revoke(ctx, sidecarAgentApproval{standing: true}))
	source.listen(func(digest *sidecarAgentDigest, err error) { unavailable("what is heard", err) })
	_, err = newTestAgentSettingsPageSource(&testAgentSettingsPageThreads{}).folders(ctx)
	unavailable("the folders", err)
}
