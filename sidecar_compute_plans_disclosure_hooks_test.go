//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The disclosure of an enclave's provider is the signed-in member's own, with
// nothing for the app to say of who that is, in the locale that it set once.
func TestSidecarComputeDisclosureIsTheSignedInMembers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	backTestTeamEnrolledApi(t, api, jwt)
	installTestPersonalDisclosurePolicy(t, owner.local.Core(), "enclave:hippius")
	owner.local.SetDisclosureLocale("de")
	source := newSidecarComputePlansCoreSource(owner.local, api)

	var disclosure *sidecarComputeDisclosure
	for attempt := 1; ; attempt++ {
		read, err := source.disclosure(ctx, "hippius", 1)
		if err == nil {
			disclosure = read
			break
		}
		if attempt == testTeamEnrolledReadAttempts ||
			(!errors.Is(err, errSidecarDisclosureSignInChanged) && !errors.Is(err, sidecar.ErrMemberTeamScopeRefused)) {
			t.Fatalf("the member could not read the disclosure of the start: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(testTeamEnrolledReadPause):
		}
	}
	connect.AssertEqual(t, []any{disclosure.id, disclosure.version}, []any{"enclave:hippius", int64(1)})
	// there is no German text, and the person reads one locale whole
	connect.AssertEqual(t, disclosure.origin.(*sidecarComputeDisclosureReview).locale, "en")
	connect.AssertEqual(t, source.markDisclosure(ctx, disclosure, false), nil)

	// another version is not the one the start names
	_, err := source.disclosure(ctx, "hippius", 2)
	connect.AssertEqual(t, errors.Is(err, sidecar.ErrDisclosureChanged), true)
	// nobody signed in to the app
	_, err = newSidecarComputePlansCoreSource(owner.local, nil).disclosure(ctx, "hippius", 1)
	connect.AssertEqual(t, errors.Is(err, errSidecarDisclosureSignInChanged), true)
	// signed out since the sheet opened: what it read is nobody's to acknowledge
	api.SetByJwt("")
	_, err = source.disclosure(ctx, "hippius", 1)
	connect.AssertEqual(t, errors.Is(err, errSidecarDisclosureSignInChanged), true)
	connect.AssertNotEqual(t, source.markDisclosure(ctx, disclosure, true), nil)
}
