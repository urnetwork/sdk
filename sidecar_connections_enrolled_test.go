//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Reads through one SidecarConnections method until its answer is not the refusal a lock busy at that instant gives (the
// core's metadata reads take no lock another call holds, oauth_daemon.go), at most testTeamEnrolledReadAttempts times,
// and answers the last reply with the number of reads it took.
func readTestSidecarConnectionsEnrolled(ctx context.Context, read func() (string, error)) (string, int, error) {
	for attempt := 1; ; attempt++ {
		data, err := read()
		if !errors.Is(err, sidecar.ErrConnectionRefused) || attempt == testTeamEnrolledReadAttempts {
			return data, attempt, err
		}
		select {
		case <-ctx.Done():
			return data, attempt, err
		case <-time.After(testTeamEnrolledReadPause):
		}
	}
}

// Fails if an answer carries a credential the enrollment used.
func requireTestSidecarConnectionsNoCredential(t *testing.T, owner *testTeamEnrolledOwner, data string) {
	t.Helper()
	for _, credential := range []string{owner.wire.authKey, owner.wire.clientJwt, teamEnrollmentEvsToken, teamEnrollmentGkmToken} {
		if strings.Contains(data, credential) {
			t.Fatal("a connections answer carried a credential of the enrollment")
		}
	}
}

// The first usable route of connected services in an app: the ordinary SDK host (iOS host class, its services an
// in-process fixture wire, no network), enrolled as a network's first Owner and reopened over that enrollment with its
// member replica standing at the enrolled pin, lists the member's connections through Connections().List(). The core
// binds the read to the verified owner, its admission and the member's consent (the genesis clause) before it reads the
// member's secret repos; a new member keeps none, so the answer is the verified empty list, never a refusal, and it
// carries nothing the enrollment used as a credential. With no signed compute policy on the device, browsing offers no
// service and no disclosure text, and the wrapper the app kept refuses once the app closes its Sidecar.
func TestSidecarConnectionsListReadsAVerifiedEnrolledOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	connections := owner.local.Connections()

	data, reads, err := readTestSidecarConnectionsEnrolled(ctx, connections.List)
	if err != nil {
		t.Fatalf("the enrolled Owner's list was refused after %d reads: %v", reads, err)
	}
	if data != "[]" {
		t.Fatalf("the enrolled Owner's list was %q, not the verified empty list", data)
	}
	requireTestSidecarConnectionsNoCredential(t, owner, data)
	t.Logf("the enrolled Owner's list answered %s after %d reads", data, reads)

	// No device was removed, so nothing is left that one could sign in to: read, and empty.
	source := &sidecarConnectionsCoreSource{owner: owner.local}
	count, reads, err := readTestSidecarConnectionsEnrolled(ctx, func() (string, error) {
		replaces, err := source.replaces(ctx)
		return strconv.Itoa(len(replaces)), err
	})
	if err != nil || count != "0" {
		t.Fatalf("what removed devices held was %s, %v after %d reads", count, err, reads)
	}

	// The policy is unread, or its verified catalogue is empty: never a service, never a default.
	services, reads, err := readTestSidecarConnectionsEnrolled(ctx, connections.Services)
	unread := errors.Is(err, sidecar.ErrComputePolicyUnread) && services == ""
	if !unread && (err != nil || services != "[]") {
		t.Fatalf("with no signed compute policy Services gave %q, %v after %d reads", services, err, reads)
	}
	// Nor is there disclosure text to show: the read refuses rather than answer an empty catalogue.
	disclosed, reads, err := readTestSidecarConnectionsEnrolled(ctx, func() (string, error) {
		return connections.ServicesWithDisclosures("fr-CA")
	})
	if disclosed != "" ||
		!(errors.Is(err, sidecar.ErrComputePolicyUnread) || errors.Is(err, sidecar.ErrComputeDisclosurePolicyUnavailable)) {
		t.Fatalf("with no signed compute policy ServicesWithDisclosures gave %q, %v after %d reads", disclosed, err, reads)
	}

	closeCtx, closeCancel := context.WithTimeout(context.Background(), testSidecarTimeout)
	defer closeCancel()
	if err := owner.local.CloseAndWait(closeCtx); err != nil {
		t.Fatal(err)
	}
	if data, err := connections.List(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("the closed Owner's retained wrapper gave %q, %v", data, err)
	}
}
