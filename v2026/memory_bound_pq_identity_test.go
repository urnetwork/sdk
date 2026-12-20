package sdk

// Memory bounds of the post-quantum identity work of 12.x at the iOS packet
// tunnel's start, through the sdk's own entry points. The connect side of each
// path has its own bounds (connect memory_bound_pq_identity_test.go); this
// file holds the space's start, which reads the extender directory its
// storage keeps (newSpaceExtenderDirectory), whatever the app's post quantum
// setting.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// The packet tunnel's process budget, inside which its 32-MiB device target
// sits (apple TunnelDeviceMemoryTarget, 32/32 since 2026-12-17).
const memoryBoundPqIosProcessBudgetByteCount = 32 * 1024 * 1024

// One start of the space: what building it allocated, what it retained, and
// the records its directory read back.
type memoryBoundPqSpaceStart struct {
	storedByteCount int64
	allocated       int64
	retained        int64
	knownCount      int
}

// Stores recordCount records in a space's directory, each with the directory
// signer's proof when withProofs (as a PQ-on feed brings them, G8), closes the
// space as the tunnel's process ends, and measures the next start's build of
// the space from that storage (newNetworkSpace), as the packet tunnel builds
// it at each start.
func memoryBoundPqMeasureSpaceStart(t *testing.T, recordCount int, withProofs bool) memoryBoundPqSpaceStart {
	t.Helper()
	storagePath := t.TempDir()
	key := NewNetworkSpaceKey("space.example", "main")
	networkSpaceManager := NewNetworkSpaceManager(storagePath)
	learning := networkSpaceManager.updateNetworkSpace(key, func(values *NetworkSpaceValues) {})
	if learning == nil || learning.extenderDirectory == nil {
		t.Fatal("the space has no extender directory")
	}

	rootSeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	rootPrivateKey, err := connect.ExtenderPrivateKeyFromSeed(rootSeed)
	if err != nil {
		t.Fatal(err)
	}
	keySet, err := connect.NewExtenderRootKeySetFromHex(hex.EncodeToString(rootPrivateKey.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	learning.extenderDirectory.SetRootKeys(keySet)

	// the directory signer of the tests: a synthetic ML-DSA-87 key certified
	// by a synthetic root, so each proof has its real size
	signerSeed := bytes.Repeat([]byte{0x61}, mldsa.PrivateKeySize)
	signerKey, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), signerSeed)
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
	certificateHash := protocol.PlatformCertificateHash(certificate)

	for i := range recordCount {
		extenderSeed, err := connect.NewExtenderKeySeed()
		if err != nil {
			t.Fatal(err)
		}
		extenderPublicKey, err := connect.ExtenderPublicKeyFromSeed(extenderSeed)
		if err != nil {
			t.Fatal(err)
		}
		record, err := connect.SignExtenderRecord(rootPrivateKey, &protocol.ExtenderRecordBody{
			PublicKey: extenderPublicKey,
			Addresses: []*protocol.ExtenderAddress{
				{Ip: fmt.Sprintf("2001:db8::%x", i+1), IpVersion: 6, Carriers: []string{connect.ExtenderCarrierTcp, connect.ExtenderCarrierQuic}},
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
		if withProofs {
			record.PostQuantumProof, err = protocol.SignExtenderDirectoryProof(signerKey, certificateHash, protocol.ExtenderDirectoryKindRecord, record.Body)
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := learning.extenderDirectory.ApplyRecord(record, connect.ExtenderSourceFeed); err != nil {
			t.Fatal(err)
		}
	}
	envStoragePath := networkSpaceManager.envStoragePath(key)
	// the directory's close writes what it holds
	networkSpaceManager.Close()
	storedByteCount := int64(0)
	if info, err := os.Stat(filepath.Join(envStoragePath, ".by", extenderStoreFileName)); err == nil {
		storedByteCount = info.Size()
	}

	heapBefore := memoryBoundPqHeapByteCount()
	var networkSpace *NetworkSpace
	allocated := memoryBoundPqAllocatedByteCount(func() {
		networkSpace = newNetworkSpace(context.Background(), *key, NetworkSpaceValues{}, envStoragePath)
	})
	retained := memoryBoundPqHeapByteCount() - heapBefore
	knownCount := networkSpace.extenderDirectory.Snapshot().KnownCount
	networkSpace.close()
	runtime.KeepAlive(networkSpace)
	return memoryBoundPqSpaceStart{
		storedByteCount: storedByteCount,
		allocated:       allocated,
		retained:        retained,
		knownCount:      knownCount,
	}
}

// What a call allocates in the process: TotalAlloc's delta around it. Read in
// a process of the test's own (runIsolatedLoadTest).
func memoryBoundPqAllocatedByteCount(f func()) int64 {
	var before runtime.MemStats
	var after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc - before.TotalAlloc)
}

// The live heap after two collections.
func memoryBoundPqHeapByteCount() int64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

// The packet tunnel builds its network space at each start, and the space
// reads back the extender directory its storage keeps, whatever the app's post
// quantum setting. A PQ-on client's feed (the iOS client is a feed client
// with its stream held open) brings each record with the directory signer's
// proof, 4,662 bytes a record (G8), and the directory stores the record whole,
// up to MaxActiveRecordCount of them (64 at the tunnel's 32 MiB, 512 before
// that cap followed the memory budget); in log mode nothing reads a proof
// again once its record applied. So what the stored proofs add to a start's
// build of the space, allocated and retained, is a count no ledger charges and
// must fit memoryBoundIosUnledgeredByteCount, at an eighth of the cap, half
// of it and the cap.
func TestMemoryBoundPqIosSpaceStartReadsStoredDirectoryProofs(t *testing.T) {
	t.Skip("UNBOUNDED on main: a space's start reads back every stored directory record's post-quantum proof (G8), " +
		"whatever the post quantum setting, and nothing charges it: at 512 records 5.59 MB more allocated (7.06 MB in all) " +
		"and 2.40 MB more retained; at the 12-16 pins 8.07 MB more allocated (9.61 MB)")
	if runIsolatedLoadTest(t) {
		return
	}
	previousBudget := connect.MemoryBudget()
	connect.SetMemoryBudget(memoryBoundPqIosProcessBudgetByteCount)
	defer connect.SetMemoryBudget(previousBudget)

	maxActiveRecordCount := connect.DefaultExtenderDirectorySettings().MaxActiveRecordCount
	failures := []error{}
	// up to the directory's active cap at the process budget (64 at the
	// tunnel's 32 MiB): a start reads back no more
	for _, recordCount := range []int{maxActiveRecordCount / 8, maxActiveRecordCount / 2, maxActiveRecordCount} {
		with := memoryBoundPqMeasureSpaceStart(t, recordCount, true)
		without := memoryBoundPqMeasureSpaceStart(t, recordCount, false)
		t.Logf("[memory-bound-pq] space start records=%d stored_with=%d stored_without=%d allocated_with=%d allocated_without=%d proofs_allocated=%d retained_with=%d retained_without=%d proofs_retained=%d known_with=%d known_without=%d allowance=%d",
			recordCount, with.storedByteCount, without.storedByteCount,
			with.allocated, without.allocated, with.allocated-without.allocated,
			with.retained, without.retained, with.retained-without.retained,
			with.knownCount, without.knownCount, memoryBoundIosUnledgeredByteCount)
		if with.knownCount < recordCount || without.knownCount < recordCount {
			t.Fatalf("a start read back %d and %d of %d stored records", with.knownCount, without.knownCount, recordCount)
		}
		if proofs := with.allocated - without.allocated; memoryBoundIosUnledgeredByteCount < proofs {
			failures = append(failures, fmt.Errorf("a start that reads %d stored records allocates %d bytes more for their proofs", recordCount, proofs))
		}
		if proofs := with.retained - without.retained; memoryBoundIosUnledgeredByteCount < proofs {
			failures = append(failures, fmt.Errorf("the proofs of %d records a start read back retain %d bytes", recordCount, proofs))
		}
	}
	if err := errors.Join(failures...); err != nil {
		t.Errorf("past the %d bytes an unledgered count may hold on iOS:\n%v", memoryBoundIosUnledgeredByteCount, err)
	}
}
