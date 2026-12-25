//go:build !ios_extension && !js

package sdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/zk/vole"
)

// A phone's proof takes four threads at most and a small device's one, a processor stays free for the app, and what a
// phone's proof keeps holds a mail's largest part.
func TestSmtpProofTakesWhatTheHostClassAllows(t *testing.T) {
	const largestPartRowByteCount = 2_100_000 * 143 / 8
	for _, vector := range []struct {
		class        string
		cpuWorkers   map[int]int
		rowByteCount int64
	}{
		{class: SidecarHostClassIos, cpuWorkers: map[int]int{0: 1, 1: 1, 2: 1, 4: 3, 6: 4, 8: 4}, rowByteCount: 40 << 20},
		{class: SidecarHostClassAndroid, cpuWorkers: map[int]int{0: 1, 1: 1, 2: 1, 4: 3, 6: 4, 8: 4}, rowByteCount: 40 << 20},
		{class: SidecarHostClassDesktop, cpuWorkers: map[int]int{0: 1, 1: 1, 2: 1, 4: 3, 8: 7, 24: 8}, rowByteCount: vole.DefaultProveSettings().RowMemoryMaxByteCount},
	} {
		hostClass, err := sidecarHostClassOf(vector.class)
		if err != nil {
			t.Fatal(err)
		}
		for cpuCount, workers := range vector.cpuWorkers {
			settings := hostClass.proofSettings(cpuCount)
			if settings.Workers != workers || settings.RowMemoryMaxByteCount != vector.rowByteCount || settings.RowMemoryMaxByteCount < largestPartRowByteCount {
				t.Errorf("%s with %d processors: %d workers, %d bytes of rows", vector.class, cpuCount, settings.Workers, settings.RowMemoryMaxByteCount)
			}
		}
	}
}

// Every app's own host gets the prover, each of its class, so no kind of device only queues its mail to addresses outside.
func TestEveryLocalSidecarProvesItsOwnMail(t *testing.T) {
	for _, class := range []string{SidecarHostClassIos, SidecarHostClassAndroid, SidecarHostClassDesktop} {
		t.Run(class, func(t *testing.T) {
			var prover sidecar.SmtpProver
			newTestSidecarWorld(t).openWith(t, &SidecarSettings{Instance: "default", Components: NewStringList(), HostClass: class}, &sidecarLocalOptions{
				adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
					prover = settings.Connect.SmtpProver
				},
			})
			if prover == nil || len(prover.KeySet()) == 0 {
				t.Fatal("no prover that is ready to use")
			}
		})
	}
}

// The proof is in every app's own library and in no other build: the network extension runs in a memory budget that no
// proof fits, a browser's extension and ur.io's program for the VPN send no mail.
func TestOnlyTheAppBuildsLinkTheMailProof(t *testing.T) {
	const prover = "github.com/urnetwork/sidecar/smtpproof"
	apps := 0
	for _, leg := range messagingBoundaryLegs {
		isGomobile, isCgo := strings.HasPrefix(leg.name, "gomobile "), strings.HasPrefix(leg.name, "cgo ")
		if !isGomobile && !isCgo {
			continue
		}
		wanted := !strings.Contains(leg.name, "extension")
		if wanted {
			apps++
		}
		leg.test = false
		packages, _ := messagingBoundaryLegPackages(t, ".", leg)
		if linked := slices.Contains(packages, prover); linked != wanted {
			t.Errorf("%s links the mail's proof %t, want %t", leg.name, linked, wanted)
		}
	}
	if apps == 0 {
		t.Fatal("no app's build was checked")
	}
}
