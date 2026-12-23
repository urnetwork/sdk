//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A member's connections and calendar links read through both backends over one core.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// An enrolled member with no connection, no link and no policy gets the same verified empty lists from both, and the same
// refusals: no policy to show a disclosure from, and another member's links.
func TestSidecarMemberReadsAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, slices.Concat(sidecar.DaemonConnectionMethods(), sidecar.DaemonCalendarMethods()))
	memberId := world.owner.memberId.String()
	answerKVs := map[string]string{}
	for name, view := range map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote} {
		connections, calendar := view.Connections(), view.Calendar()
		testUntilSettled(t, ctx, []error{sidecar.ErrConnectionRefused}, func() error {
			answer, err := connections.List()
			answerKVs[name] = answer
			return err
		})
		if answerKVs[name] != "[]" {
			t.Errorf("%s: the connections: %s", name, answerKVs[name])
		}
		testUntilSettled(t, ctx, []error{sidecar.ErrConnectionRefused}, func() error {
			answer, err := connections.Services()
			if err == nil && answer != "[]" {
				t.Errorf("%s: the services with no policy: %q", name, answer)
			}
			return err
		})
		testUntilSettled(t, ctx, []error{sidecar.ErrConnectionRefused}, func() error {
			answer, err := connections.ServicesWithDisclosures("fr")
			if errors.Is(err, sidecar.ErrConnectionRefused) {
				return err
			}
			if answer != "" || !errors.Is(err, sidecar.ErrComputePolicyUnread) && !errors.Is(err, sidecar.ErrComputeDisclosurePolicyUnavailable) {
				t.Errorf("%s: disclosures with no policy: %q, %v", name, answer, err)
			}
			return nil
		})
		// a lock another task holds refuses for that instant
		testUntilSettled(t, ctx, []error{errSidecarCalendarRequest}, func() error {
			answer, err := calendar.LinksForMember(memberId)
			if err == nil && answer == `{"refusal":{"code":"refused"}}` {
				return errSidecarCalendarRequest
			}
			if answer != "[]" {
				t.Errorf("%s: the member's links: %s", name, answer)
			}
			return err
		})
		if answer, err := calendar.LinksForMember(sidecar.NewId().String()); err != nil || answer != `{"refusal":{"code":"refused"}}` {
			t.Errorf("%s: another member's links: %q, %v", name, answer, err)
		}
	}
}
