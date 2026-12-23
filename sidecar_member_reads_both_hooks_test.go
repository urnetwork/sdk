//go:build sidecar_testhooks && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The signed catalogue of connected services through both backends over one core.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarConnectionServicesAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	release := newTestSidecarConnectionsRelease(t)
	installed := make(chan struct{}, 1)
	sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name string, key string) {
		if name == "acl_engine.install.after" {
			select {
			case installed <- struct{}{}:
			default:
			}
		}
	}})
	t.Cleanup(func() { sidecar.SetTestHooks(nil) })
	owner := newTestTeamEnrolledOwnerWith(t, ctx, nil, func(settings *sidecar.SidecarSettings) {
		attest := sidecar.DefaultAttestSettings()
		attest.SetTestReleaseForTest(release.releaseKeys, false, release.document, release.signature)
		settings.Attest = attest
	})
	remote, backend := newTestDaemonPair(t, owner.local.Core(), sidecar.DaemonConnectionMethods())
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func(connections *SidecarConnections) (string, error){
		"Services": (*SidecarConnections).Services,
		"ServicesWithDisclosures": func(connections *SidecarConnections) (string, error) {
			return connections.ServicesWithDisclosures("fr-CA")
		},
	} {
		answers := []string{}
		for _, view := range []*Sidecar{owner.local, remote} {
			for {
				answer, _, err := readTestSidecarConnectionsEnrolled(ctx, func() (string, error) { return read(view.Connections()) })
				if err == nil {
					answers = append(answers, answer)
					break
				}
				if !errors.Is(err, sidecar.ErrComputePolicyUnread) {
					t.Fatalf("%s: %v", name, err)
				}
				// the engine has yet to install the policy: its next install wakes this read
				select {
				case <-installed:
				case <-ctx.Done():
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
		if !strings.Contains(answers[0], `"google"`) || answers[0] != answers[1] {
			t.Errorf("%s differ:\nlocal  %s\ndaemon %s", name, answers[0], answers[1])
		}
	}
}
