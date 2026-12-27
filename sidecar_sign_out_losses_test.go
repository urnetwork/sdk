//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// A sign-out goes by the review that the person saw, by a newer one only where it takes no more than that one, and never
// over and over.
func TestSidecarSignOutAsShown(t *testing.T) {
	stale, done := &SidecarResult{Code: SidecarSignOutChanged}, &SidecarResult{Ok: true}
	inbox := sidecarInboxKeysLosses{{KindId: SidecarInboxKindGroup, RepoId: "a", KeysId: SidecarInboxKeysNobody}}
	unread := errors.New("unread")
	for _, row := range []struct {
		name  string
		shown *sidecarSignOutLosses
		// what the next looks find, the last one from then on
		reads   []*sidecarSignOutLosses
		readErr error
		// the sign-outs refused as changed
		stales int
		// the reviews it was asked by, and how it ended
		reviews []string
		want    *SidecarResult
		took    time.Duration
	}{
		{name: "as it was shown", shown: &sidecarSignOutLosses{review: "1", inboxes: inbox}, reviews: []string{"1"}, want: done},
		{name: "nothing was read", reviews: []string{""}, want: done},
		{name: "less goes", shown: &sidecarSignOutLosses{review: "1", waiting: true, repoIds: []string{"r"}, inboxes: inbox},
			reads: []*sidecarSignOutLosses{{review: "2"}}, stales: 1, reviews: []string{"1", "2"}, want: done},
		{name: "another inbox", shown: &sidecarSignOutLosses{review: "1"},
			reads: []*sidecarSignOutLosses{{review: "2", inboxes: inbox}}, stales: 1, reviews: []string{"1"}, want: stale},
		{name: "another only copy", shown: &sidecarSignOutLosses{review: "1", repoIds: []string{"r"}},
			reads: []*sidecarSignOutLosses{{review: "2", repoIds: []string{"r", "s"}}}, stales: 1, reviews: []string{"1"}, want: stale},
		{name: "it can't be told any more", shown: &sidecarSignOutLosses{review: "1"},
			reads: []*sidecarSignOutLosses{{}}, stales: 1, reviews: []string{"1"}, want: stale},
		{name: "it can be told now", shown: &sidecarSignOutLosses{},
			reads: []*sidecarSignOutLosses{{review: "2"}}, stales: 1, reviews: []string{"", "2"}, want: done},
		{name: "a change that is sent", shown: &sidecarSignOutLosses{review: "1"},
			reads: []*sidecarSignOutLosses{{review: "2", waiting: true}, {review: "1"}}, stales: 1, reviews: []string{"1", "1"}, want: done, took: sidecarSignOutSendPoll},
		{name: "a change that stays", shown: &sidecarSignOutLosses{review: "1"},
			reads: []*sidecarSignOutLosses{{review: "2", waiting: true}}, stales: 1, reviews: []string{"1"}, want: stale, took: sidecarSignOutSendTimeout},
		{name: "ever another one", shown: &sidecarSignOutLosses{review: "1"},
			reads: []*sidecarSignOutLosses{{review: "2"}}, stales: 9, reviews: []string{"1", "2", "2"}, want: stale},
		{name: "a look that fails", shown: &sidecarSignOutLosses{review: "1"}, readErr: unread, stales: 1, reviews: []string{"1"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began, reviews := time.Now(), []string{}
				result, err := sidecarSignOutAsShown(t.Context(), row.shown, func(ctx context.Context) (*sidecarSignOutLosses, error) {
					if row.readErr != nil {
						return nil, row.readErr
					}
					now := row.reads[0]
					if 1 < len(row.reads) {
						row.reads = row.reads[1:]
					}
					return now, nil
				}, func(ctx context.Context, review string) (*SidecarResult, error) {
					reviews = append(reviews, review)
					if len(reviews) <= row.stales {
						return stale, nil
					}
					return done, nil
				})
				if result != row.want || !errors.Is(err, row.readErr) || !slices.Equal(reviews, row.reviews) || time.Since(began) != row.took {
					t.Errorf("%+v, %v by %q after %s", result, err, reviews, time.Since(began))
				}
			})
		})
	}
}
