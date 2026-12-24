package sdk

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// Every provider of a space attests its own pings (connect/GEOMAP.md §2.5,
// B5): of several providing devices in one space, each appears in the ping
// reports, under its own client id and signed with its own client key. Before,
// a space held one attestor, the last provider's, and the others were never
// pinged at all, so the operator could never place them.

// The ping reports the providers' reporters posted.
type testAttestedPingPosts struct {
	stateLock sync.Mutex
	reports   []*connect.ExtenderPingReport
	monitor   *connect.Monitor
}

// Keeps one batch.
func (self *testAttestedPingPosts) post(
	ctx context.Context,
	args *connect.ExtenderPingReportArgs,
) (*connect.ExtenderPingReportResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reports = append(self.reports, args.Pings...)
	self.monitor.NotifyAll()
	return &connect.ExtenderPingReportResult{Accepted: len(args.Pings)}, nil
}

// Waits until every one of the client ids has a report toward the target key,
// and returns every report toward it; fails the test at the deadline with the
// pingers that did report.
func (self *testAttestedPingPosts) waitForPingers(
	t *testing.T,
	targetPublicKeyHex string,
	clientIds ...connect.Id,
) []*connect.ExtenderPingReport {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		posted := self.monitor.NotifyChannel()
		reports := func() []*connect.ExtenderPingReport {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return slices.DeleteFunc(slices.Clone(self.reports), func(report *connect.ExtenderPingReport) bool {
				return report.TargetExtenderPublicKeyHex != targetPublicKeyHex
			})
		}()
		pingers := map[string]bool{}
		for _, report := range reports {
			pingers[report.PingerClientId] = true
		}
		if !slices.ContainsFunc(clientIds, func(clientId connect.Id) bool { return !pingers[clientId.String()] }) {
			return reports
		}
		select {
		case <-posted:
		case <-deadline:
			t.Fatalf("the reports toward the extender came from %v, expected every provider %v", pingers, clientIds)
		}
	}
}

// A space on a synthetic host whose network client probes every v4 candidate
// and has each probe that carries an attestor attested and co-signed, the
// claim signed by that attestor as a real probe signs it, and the root key its
// records verify under.
func testAttestingProbeSpace(t *testing.T) (*NetworkSpace, ed25519.PrivateKey) {
	t.Helper()
	SetExtenderNetworkClientEnabled(true)
	extenderNetworkClientConfigure = func(settings *connect.ExtenderNetworkClientSettings) {
		testConfigureInProcessExtenderNetworkClient(settings)
		settings.IpVersionSupported = func(ipVersion int) bool { return ipVersion == 4 }
		settings.ProbeWindowCount = 16
		settings.ProbeLatency = func(
			ctx context.Context,
			extenderConfig *connect.ExtenderConfig,
			attestor *connect.ExtenderProbeAttestor,
		) (*connect.ExtenderLatencyProbe, error) {
			probe := &connect.ExtenderLatencyProbe{
				Rtt:      20 * time.Millisecond,
				Response: &protocol.ExtenderResponse{PublicKey: slices.Clone(extenderConfig.PublicKey)},
			}
			if attestor == nil || len(extenderConfig.PublicKey) == 0 {
				return probe, nil
			}
			nonce, err := connect.NewExtenderProbeNonce()
			if err != nil {
				return nil, err
			}
			attestation := &protocol.ExtenderProbeAttestation{
				ExtenderPublicKey: slices.Clone(extenderConfig.PublicKey),
				ProbeClientId:     attestor.ClientId.Bytes(),
				ProbeNonce:        nonce,
				RttMs:             20,
				TimestampMs:       uint64(time.Now().UnixMilli()),
			}
			if err := connect.SignExtenderProbeAttestation(attestor, attestation); err != nil {
				return nil, err
			}
			probe.Attested = true
			probe.Attestation = attestation
			probe.Outcome = connect.ExtenderPingCosigned
			probe.Cosigned = true
			probe.Verdict = &protocol.ExtenderProbeVerdict{Accepted: true, Cosignature: make([]byte, 64)}
			return probe, nil
		}
	}
	t.Cleanup(func() {
		SetExtenderNetworkClientEnabled(false)
		extenderNetworkClientConfigure = nil
	})

	_, rootPrivateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	storagePath, err := os.MkdirTemp("", "test_attesting_probe")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(storagePath) })
	networkSpaceManager := NewNetworkSpaceManager(storagePath)
	t.Cleanup(networkSpaceManager.Close)
	networkSpace := networkSpaceManager.updateNetworkSpace(
		NewNetworkSpaceKey("space.example", "main"),
		func(values *NetworkSpaceValues) {
			values.ExtenderRootPublicKeys = []string{hex.EncodeToString(rootPrivateKey.Public().(ed25519.PublicKey))}
		},
	)
	if networkSpace.getExtenderNetworkClient() == nil {
		t.Fatal("the space ran no extender network client")
	}
	return networkSpace, rootPrivateKey
}

// Two providing devices in one space both appear in the ping reports of an
// extender measured after both provide, each under its own client id and
// signed with its own client key.
func TestDeviceLocalEveryProviderInOneSpaceReportsItsOwnPings(t *testing.T) {
	networkSpace, rootPrivateKey := testAttestingProbeSpace(t)
	posts := &testAttestedPingPosts{monitor: connect.NewMonitor()}

	clientPublicKeys := map[string]ed25519.PublicKey{}
	newProvider := func() connect.Id {
		t.Helper()
		settings := testExtenderStatusDeviceSettings()
		settings.AllowProvider = true
		settings.providerPingReporterSettings = func(settings *connect.ExtenderPingReporterSettings) {
			settings.Post = posts.post
			settings.MaxBatchCount = 1
			settings.FlushTimeout = 10 * time.Millisecond
		}
		clientId := connect.NewId()
		deviceLocal, err := newDeviceLocalWithOverrides(
			networkSpace, "", "", "", "", NewId(), settings, clientId,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = deviceLocal.CloseAndWait(context.Background())
		})
		deviceLocal.SetProvideMode(ProvideModeNetwork)
		provider := func() *deviceLocalProvider {
			deviceLocal.stateLock.Lock()
			defer deviceLocal.stateLock.Unlock()
			return deviceLocal.provider
		}()
		clientPublicKeys[clientId.String()] = provider.Client().ClientKeyManager().PublicKey()
		return clientId
	}
	firstClientId := newProvider()
	secondClientId := newProvider()

	// an extender the space learns of once both provide, measured by the
	// pass of a client that starts with both installed
	testApplyProbeAttestorRecord(t, networkSpace, rootPrivateKey, "192.0.2.31")
	testReplaceProbeAttestorClient(t, networkSpace, "192.0.2.95")
	var targetPublicKeyHex string
	for _, candidate := range networkSpace.extenderDirectory.Candidates(4, 64) {
		if candidate.Ip.String() == "192.0.2.31" {
			targetPublicKeyHex = hex.EncodeToString(candidate.PublicKey)
		}
	}
	if targetPublicKeyHex == "" {
		t.Fatal("the extender is not a candidate")
	}

	reports := posts.waitForPingers(t, targetPublicKeyHex, firstClientId, secondClientId)
	for _, report := range reports {
		attestation, err := report.Proto()
		if err != nil {
			t.Fatal(err)
		}
		publicKey, ok := clientPublicKeys[report.PingerClientId]
		if !ok {
			t.Fatalf("a report names %s, which is no provider of the space", report.PingerClientId)
		}
		if !connect.VerifyExtenderProbeAttestation(publicKey, attestation) {
			t.Fatalf("the report of %s is not signed with its own client key", report.PingerClientId)
		}
	}
}
