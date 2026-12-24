//go:build sidecar_testhooks && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The disclosures and automatic approvals through both backends over one core that holds a signed synthetic policy.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarDisclosureReviewsAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testMemberReviewMethods())
	core := world.owner.local.Core()
	installTestPersonalDisclosurePolicy(t, core, "approvals:auto")
	identity := core.Identity()
	networkId, memberId := identity.NetworkId.String(), world.owner.memberId.String()
	unsettled := []error{errSidecarDisclosureSignInChanged, sidecar.ErrMemberTeamScopeRefused, sidecar.ErrMemberReviewChanged,
		sidecar.ErrSafetyApprovalSettingsChanged}

	views := map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote}
	for area, read := range map[string]func(view *Sidecar) (string, error){
		"personal disclosures": func(view *Sidecar) (string, error) {
			review, err := view.OpenPersonalDisclosureReview(world.api, networkId, memberId, identity.Generation, "en")
			if err != nil {
				return "", err
			}
			return review.Disclosures()
		},
		"automatic approvals": func(view *Sidecar) (string, error) {
			review, err := view.ReviewAutoApprovalSettings(world.api, networkId, memberId, "auto", "en")
			if err != nil {
				return "", err
			}
			if settings := review.GetSettingsJson(); settings != "" {
				return settings, nil
			}
			return "", sidecar.ErrSafetyApprovalSettingsChanged
		},
	} {
		bodyKVs := map[string]string{}
		for name, view := range views {
			testUntilSettled(t, ctx, unsettled, func() error {
				body, err := read(view)
				bodyKVs[name] = body
				if area == "automatic approvals" && errors.Is(err, sidecar.ErrHarnessConfigUnavailable) {
					// this core has no file service to read the member's settings from, which both answer alike
					bodyKVs[name] = sidecar.ErrHarnessConfigUnavailable.Error()
					return nil
				}
				return err
			})
		}
		if bodyKVs["local"] == "" || bodyKVs["local"] != bodyKVs["daemon"] {
			t.Errorf("the %s differ:\nlocal  %s\ndaemon %s", area, bodyKVs["local"], bodyKVs["daemon"])
		}
	}
	for name, view := range views {
		if _, err := view.OpenPersonalDisclosureReview(world.api, networkId, memberId, identity.Generation+1, "en"); err == nil {
			t.Errorf("%s opened the disclosures of another generation", name)
		}
		if _, err := view.ReviewAutoApprovalSettings(world.api, networkId, memberId, "sometimes", "en"); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
			t.Errorf("%s reviewed a mode there is none of: %v", name, err)
		}
	}

	listener := &testDisclosuresListener{}
	sub := world.remote.AddDisclosuresListener(listener)
	defer sub.Close()
	testUntilSettled(t, ctx, unsettled, func() error {
		review, err := world.remote.OpenPersonalDisclosureReview(world.api, networkId, memberId, identity.Generation, "en")
		if err != nil {
			return err
		}
		body, err := review.Disclosures()
		if err != nil {
			return err
		}
		list := &sidecar.ComputeDisclosureList{}
		if err := json.Unmarshal([]byte(body), list); err != nil || len(list.Disclosures) == 0 {
			t.Fatalf("the daemon's list was not usable: %v", err)
		}
		view := list.Disclosures[0]
		if err := review.OpenShown(view.Id, int64(view.Version)+1, int64(view.Revision), view.Locale); !errors.Is(err, sidecar.ErrDisclosureChanged) {
			t.Fatalf("a version that was not shown: %v", err)
		}
		return review.OpenShown(view.Id, int64(view.Version), int64(view.Revision), view.Locale)
	})
	if listener.told() != 1 {
		t.Fatalf("the opened text told the listeners %d times, want one", listener.told())
	}
}
