package sdk

// A space's start reads back the extender directory its storage keeps
// (newSpaceExtenderDirectory), whatever the app's post quantum setting. Once
// a record's post-quantum proof (G8) is checked, the directory holds and
// stores the record without it (owner decision 2026-12-17, connect
// net_extender_directory.go), and the start drops the proofs an earlier build
// stored as it reads them.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// The packet tunnel's process budget (apple TunnelDeviceMemoryTarget, 32/32
// since 2026-12-17).
const testProofDropIosProcessBudgetByteCount = 32 * 1024 * 1024

// What the proofs may add to a start that reads records whose proofs were
// dropped, or an envelope with proofs past the read of its larger file: the
// collector's noise around a heap delta and the decode's scratch buffer. A
// proof is 4,662 bytes, so 14 proofs held, or read past, are over it.
const testProofDropSpaceSlackByteCount = 64 * 1024

// The directory signer of the tests: a synthetic ML-DSA-87 key certified by a
// synthetic root, so each proof has its real size, and the root the
// directory's records are signed by.
type testProofDropSigner struct {
	rootPrivateKey  ed25519.PrivateKey
	rootKeySet      *connect.ExtenderRootKeySet
	signerKey       *mldsa.PrivateKey
	certificateHash [protocol.PlatformCertificateHashSize]byte
}

func newTestProofDropSigner(t *testing.T) *testProofDropSigner {
	t.Helper()
	rootSeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	rootPrivateKey, err := connect.ExtenderPrivateKeyFromSeed(rootSeed)
	if err != nil {
		t.Fatal(err)
	}
	rootKeySet, err := connect.NewExtenderRootKeySetFromHex(hex.EncodeToString(rootPrivateKey.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	signerKey, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), bytes.Repeat([]byte{0x61}, mldsa.PrivateKeySize))
	if err != nil {
		t.Fatal(err)
	}
	certificateRootKey, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), bytes.Repeat([]byte{0x01}, mldsa.PrivateKeySize))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	certificate, err := protocol.SignPlatformCertificate(certificateRootKey, &protocol.PlatformCertificate{
		Serial:    [protocol.PlatformCertificateSerialSize]byte{0x5a},
		Purpose:   protocol.PlatformKeyPurposeExtenderDirectory,
		NotBefore: now.Add(-1 * time.Hour),
		NotAfter:  now.Add(71 * time.Hour),
		Names:     []string{protocol.PlatformKeyPurposeName(protocol.PlatformKeyPurposeExtenderDirectory)},
		KeyKind:   protocol.PlatformKeyKindMlDsa87,
		PublicKey: signerKey.PublicKey().Bytes(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testProofDropSigner{
		rootPrivateKey:  rootPrivateKey,
		rootKeySet:      rootKeySet,
		signerKey:       signerKey,
		certificateHash: protocol.PlatformCertificateHash(certificate),
	}
}

// One record of the space's network host at the index's address, with the
// directory signer's proof when withProof, and its key.
func (self *testProofDropSigner) record(t *testing.T, index int, withProof bool) (*protocol.ExtenderRecord, []byte) {
	t.Helper()
	extenderSeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	extenderPublicKey, err := connect.ExtenderPublicKeyFromSeed(extenderSeed)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	record, err := connect.SignExtenderRecord(self.rootPrivateKey, &protocol.ExtenderRecordBody{
		PublicKey: extenderPublicKey,
		Addresses: []*protocol.ExtenderAddress{
			{Ip: testProofDropSpaceIp(index), IpVersion: 6, Carriers: []string{connect.ExtenderCarrierTcp, connect.ExtenderCarrierQuic}},
		},
		TcpPort:      443,
		UdpPort:      443,
		IssueTimeMs:  uint64(now.UnixMilli()),
		ExpireTimeMs: uint64(now.Add(24 * time.Hour).UnixMilli()),
		NetworkHost:  "space.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	if withProof {
		record.PostQuantumProof, err = protocol.SignExtenderDirectoryProof(self.signerKey, self.certificateHash, protocol.ExtenderDirectoryKindRecord, record.Body)
		if err != nil {
			t.Fatal(err)
		}
	}
	return record, extenderPublicKey
}

func testProofDropSpaceIp(index int) string {
	return fmt.Sprintf("2001:db8::%x", index+1)
}

// The envelope of the directory's store as every build writes it (connect
// extenderDirectoryStoreState): what a build before the fix stored of the
// records a PQ-on feed brought, each verbatim.
type testProofDropEnvelope struct {
	Version   int                           `json:"version"`
	Records   []*testProofDropEnvelopeEntry `json:"records"`
	Addresses []*testProofDropEnvelopeIp    `json:"addresses"`
}

type testProofDropEnvelopeEntry struct {
	PublicKey string `json:"public_key"`
	Record    []byte `json:"record,omitempty"`
}

type testProofDropEnvelopeIp struct {
	Ip        string `json:"ip"`
	Source    string `json:"source,omitempty"`
	PublicKey string `json:"public_key,omitempty"`
	AddTimeMs int64  `json:"add_time_ms,omitempty"`
}

// One start of the space from its storage: what building it allocated and
// retained, the records its directory read back, and the store before and
// after the space closed.
type testProofDropSpaceStart struct {
	storedByteCount int
	allocated       int64
	retained        int64
	knownCount      int
	closedByteCount int
}

// A space's storage, its key, and the path of its directory's store.
func newTestProofDropSpaceStorage(t *testing.T) (*NetworkSpaceManager, *NetworkSpaceKey, *NetworkSpace) {
	t.Helper()
	key := NewNetworkSpaceKey("space.example", "main")
	networkSpaceManager := NewNetworkSpaceManager(t.TempDir())
	learning := networkSpaceManager.updateNetworkSpace(key, func(values *NetworkSpaceValues) {})
	if learning == nil || learning.extenderDirectory == nil {
		t.Fatal("the space has no extender directory")
	}
	return networkSpaceManager, key, learning
}

func testProofDropStorePath(envStoragePath string) string {
	return filepath.Join(envStoragePath, ".by", extenderStoreFileName)
}

func testProofDropFileByteCount(path string) int {
	if info, err := os.Stat(path); err == nil {
		return int(info.Size())
	}
	return 0
}

// Measures the next start's build of the space (newNetworkSpace) from the
// storage at envStoragePath, as the packet tunnel builds it at each start, in
// the test's own process, and closes it as the process ends.
func testProofDropMeasureStart(t *testing.T, key *NetworkSpaceKey, envStoragePath string) testProofDropSpaceStart {
	t.Helper()
	storePath := testProofDropStorePath(envStoragePath)
	start := testProofDropSpaceStart{storedByteCount: testProofDropFileByteCount(storePath)}
	heapBefore := testProofDropSpaceHeapByteCount()
	var networkSpace *NetworkSpace
	start.allocated = testProofDropSpaceAllocatedByteCount(func() {
		networkSpace = newNetworkSpace(context.Background(), *key, NetworkSpaceValues{}, envStoragePath)
	})
	start.retained = testProofDropSpaceHeapByteCount() - heapBefore
	start.knownCount = networkSpace.extenderDirectory.Snapshot().KnownCount
	networkSpace.close()
	runtime.KeepAlive(networkSpace)
	start.closedByteCount = testProofDropFileByteCount(storePath)
	return start
}

// Applies recordCount records to a space's directory, each with its proof
// when withProofs (as a PQ-on feed brings them, G8), closes the space, and
// measures the next start.
func testProofDropAppliedStart(t *testing.T, signer *testProofDropSigner, recordCount int, withProofs bool) testProofDropSpaceStart {
	t.Helper()
	networkSpaceManager, key, learning := newTestProofDropSpaceStorage(t)
	learning.extenderDirectory.SetRootKeys(signer.rootKeySet)
	for i := range recordCount {
		record, _ := signer.record(t, i, withProofs)
		if _, err := learning.extenderDirectory.ApplyRecord(record, connect.ExtenderSourceFeed); err != nil {
			t.Fatal(err)
		}
	}
	envStoragePath := networkSpaceManager.envStoragePath(key)
	// the directory's close writes what it holds
	networkSpaceManager.Close()
	return testProofDropMeasureStart(t, key, envStoragePath)
}

// Writes the envelope a build before the fix stored of recordCount records,
// each with its proof when withProofs, into a space's storage, and measures
// the next start.
func testProofDropEarlierBuildStart(t *testing.T, signer *testProofDropSigner, recordCount int, withProofs bool) testProofDropSpaceStart {
	t.Helper()
	networkSpaceManager, key, _ := newTestProofDropSpaceStorage(t)
	envStoragePath := networkSpaceManager.envStoragePath(key)
	networkSpaceManager.Close()

	envelope := &testProofDropEnvelope{Version: 1, Records: []*testProofDropEnvelopeEntry{}, Addresses: []*testProofDropEnvelopeIp{}}
	for i := range recordCount {
		record, publicKey := signer.record(t, i, withProofs)
		recordBytes, err := proto.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		envelope.Records = append(envelope.Records, &testProofDropEnvelopeEntry{
			PublicKey: hex.EncodeToString(publicKey),
			Record:    recordBytes,
		})
		envelope.Addresses = append(envelope.Addresses, &testProofDropEnvelopeIp{
			Ip:        testProofDropSpaceIp(i),
			Source:    connect.ExtenderSourceFeed,
			PublicKey: hex.EncodeToString(publicKey),
			AddTimeMs: time.Now().UnixMilli(),
		})
	}
	envelopeBytes, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testProofDropStorePath(envStoragePath), envelopeBytes, 0600); err != nil {
		t.Fatal(err)
	}
	return testProofDropMeasureStart(t, key, envStoragePath)
}

// What a call allocates in the process: TotalAlloc's delta around it. Read in
// a process of the test's own (runIsolatedLoadTest).
func testProofDropSpaceAllocatedByteCount(f func()) int64 {
	var before runtime.MemStats
	var after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc - before.TotalAlloc)
}

// The live heap after two collections.
func testProofDropSpaceHeapByteCount() int64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

// The packet tunnel builds its network space at each start, and the space
// reads back the extender directory its storage keeps, whatever the app's post
// quantum setting. A PQ-on client's feed (the iOS client is a feed client with
// its stream held open) brings each record with the directory signer's proof,
// 4,662 bytes a record (G8), up to MaxActiveRecordCount records (512 before
// that cap followed the memory budget, 64 now at the tunnel's 32 MiB); on main
// before the fix a start at 512 records allocated 5.6 MB more for them and
// retained 2.4 MB more. At an eighth of the cap, half of it and the cap:
//   - a start from records the space applied with their proofs stores,
//     allocates and retains what it does for the records without them;
//   - a start from the envelope an earlier build stored with the proofs
//     retains what it does from the envelope without them, and allocates what
//     that start allocates plus the read of the larger file, once;
//   - and the space's close writes the envelope without the proofs.
func TestMemoryBoundIosSpaceStartHoldsNoStoredPostQuantumProof(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	previousBudget := connect.MemoryBudget()
	connect.SetMemoryBudget(testProofDropIosProcessBudgetByteCount)
	defer connect.SetMemoryBudget(previousBudget)

	signer := newTestProofDropSigner(t)
	// a first start sets up what the process keeps for its life whichever
	// start runs first, so the starts below measure the spaces alone
	testProofDropAppliedStart(t, signer, 8, true)
	failures := []error{}
	// up to the directory's active cap at the process budget, which the
	// budget sets (64 at the iOS tunnel's 32 MiB): a start reads back no more
	maxRecordCount := connect.DefaultExtenderDirectorySettings().MaxActiveRecordCount
	for _, recordCount := range []int{maxRecordCount / 8, maxRecordCount / 2, maxRecordCount} {
		appliedWith := testProofDropAppliedStart(t, signer, recordCount, true)
		appliedWithout := testProofDropAppliedStart(t, signer, recordCount, false)
		earlierWith := testProofDropEarlierBuildStart(t, signer, recordCount, true)
		earlierWithout := testProofDropEarlierBuildStart(t, signer, recordCount, false)
		t.Logf("[proof-drop] space start records=%d applied: stored_with=%d stored_without=%d allocated_with=%d allocated_without=%d retained_with=%d retained_without=%d; earlier build: stored_with=%d stored_without=%d allocated_with=%d allocated_without=%d retained_with=%d retained_without=%d closed_with=%d closed_without=%d",
			recordCount,
			appliedWith.storedByteCount, appliedWithout.storedByteCount,
			appliedWith.allocated, appliedWithout.allocated,
			appliedWith.retained, appliedWithout.retained,
			earlierWith.storedByteCount, earlierWithout.storedByteCount,
			earlierWith.allocated, earlierWithout.allocated,
			earlierWith.retained, earlierWithout.retained,
			earlierWith.closedByteCount, earlierWithout.closedByteCount)
		for _, start := range []testProofDropSpaceStart{appliedWith, appliedWithout, earlierWith, earlierWithout} {
			if start.knownCount < recordCount {
				t.Fatalf("%d records: a start read back %d of them", recordCount, start.knownCount)
			}
		}
		if extra := appliedWith.storedByteCount - appliedWithout.storedByteCount; testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records applied: the store is %d bytes larger with their proofs", recordCount, extra))
		}
		if extra := appliedWith.allocated - appliedWithout.allocated; testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records applied: a start allocates %d bytes more for their proofs", recordCount, extra))
		}
		if extra := appliedWith.retained - appliedWithout.retained; testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records applied: a start retains %d bytes more for their proofs", recordCount, extra))
		}
		if extra := earlierWith.retained - earlierWithout.retained; testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records an earlier build stored: a start retains %d bytes more for their proofs", recordCount, extra))
		}
		// the race detector's sync.Pool drops a quarter of what is put back,
		// so a race build's load allocates the decode's scratch buffer for a
		// quarter of the records: the byte bound holds only without it
		if extra, read := earlierWith.allocated-earlierWithout.allocated, int64(earlierWith.storedByteCount-earlierWithout.storedByteCount); !raceEnabled && read+testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records an earlier build stored: a start allocates %d bytes more for their proofs, %d past the read of the larger file", recordCount, extra, extra-read))
		}
		if extra := earlierWith.closedByteCount - earlierWithout.storedByteCount; testProofDropSpaceSlackByteCount < extra {
			failures = append(failures, fmt.Errorf("%d records an earlier build stored: the close left a store of %d bytes, %d more than without the proofs", recordCount, earlierWith.closedByteCount, extra))
		}
	}
	if err := errors.Join(failures...); err != nil {
		t.Errorf("a space's start keeps the stored proofs:\n%v", err)
	}
}
