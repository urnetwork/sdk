package sdk

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/netip"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// A directory over the sdk's store saves a counter change by streaming, so the
// save allocates what it streams through -- the addresses and one write
// buffer -- and not the envelope, which a save through Save holds whole. The
// records are sized by their post-quantum proofs, about 5 KB each in a
// directory that keeps them, an extender's (connect KeepPostQuantumProofs);
// here 64 KB each, so an envelope held whole could not stay under the margin.
func TestExtenderStoreCounterSaveAllocatesWhatItStreams(t *testing.T) {
	const recordCount = 16
	const proofByteCount = 64 * 1024
	// the margin of one counter save: in connect, the address copies and
	// their json, the identities' index and one 4 KB write buffer, about 11 KB
	// for 16 addresses; here, the temporary file's name, handle, stat, sync
	// and rename and the storage directory's listing for stale temporary
	// files; and the bubble's timers. None of it grows with the records,
	// whose envelope here is over 1.3 MB.
	const counterSaveByteCount = 128 * 1024
	const networkHost = "space.example"
	synctest.Test(t, func(t *testing.T) {
		localState := newLocalState(context.Background(), t.TempDir())
		t.Cleanup(localState.Close)
		rootSeed, err := connect.NewExtenderKeySeed()
		if err != nil {
			t.Fatal(err)
		}
		rootPrivateKey, err := connect.ExtenderPrivateKeyFromSeed(rootSeed)
		if err != nil {
			t.Fatal(err)
		}
		settings := connect.DefaultExtenderDirectorySettings()
		settings.NetworkHosts = []string{networkHost}
		settings.Store = newLocalStateExtenderStore(localState)
		// an extender's directory, which holds and stores the proofs its feed
		// serves
		settings.KeepPostQuantumProofs = true
		ctx, cancel := context.WithCancel(context.Background())
		directory := connect.NewExtenderDirectory(ctx, settings)
		t.Cleanup(func() {
			directory.Close()
			cancel()
		})
		directory.SetRootKeys(connect.NewExtenderRootKeySet(rootPrivateKey.Public().(ed25519.PublicKey)))

		ips := []netip.Addr{}
		for i := range recordCount {
			extenderSeed, err := connect.NewExtenderKeySeed()
			if err != nil {
				t.Fatal(err)
			}
			extenderPublicKey, err := connect.ExtenderPublicKeyFromSeed(extenderSeed)
			if err != nil {
				t.Fatal(err)
			}
			ip := netip.MustParseAddr(fmt.Sprintf("192.0.2.%d", 10+i))
			record, err := connect.SignExtenderRecord(rootPrivateKey, &protocol.ExtenderRecordBody{
				PublicKey: extenderPublicKey,
				Addresses: []*protocol.ExtenderAddress{{
					Ip:        ip.String(),
					IpVersion: 4,
					Carriers:  []string{connect.ExtenderCarrierTcp},
				}},
				TcpPort:      443,
				IssueTimeMs:  uint64(time.Now().UnixMilli()),
				ExpireTimeMs: uint64(time.Now().Add(24 * time.Hour).UnixMilli()),
				NetworkHost:  networkHost,
			})
			if err != nil {
				t.Fatal(err)
			}
			// the root signature covers the body alone, and no post-quantum
			// policy is set, so the proof is carried and stored unchecked
			record.PostQuantumProof = make([]byte, proofByteCount)
			if _, err := directory.ApplyRecord(record, connect.ExtenderSourceFeed); err != nil {
				t.Fatal(err)
			}
			ips = append(ips, ip)
		}
		// the records' save, which encodes each of them once
		time.Sleep(settings.SaveTimeout)
		synctest.Wait()
		stateBytes, err := localState.getExtenders()
		if err != nil {
			t.Fatal(err)
		}
		if len(stateBytes) < recordCount*proofByteCount {
			t.Fatalf("the envelope is %d bytes, expected every record's", len(stateBytes))
		}

		// one counter change, written one counter save timeout later
		directory.RecordSuccess(ips[0], connect.ExtenderConnectModeTcpTls)
		var before runtime.MemStats
		var after runtime.MemStats
		runtime.ReadMemStats(&before)
		time.Sleep(settings.CounterSaveTimeout)
		synctest.Wait()
		runtime.ReadMemStats(&after)
		allocated := after.TotalAlloc - before.TotalAlloc
		t.Logf("a counter save of a %d byte envelope allocated %d bytes", len(stateBytes), allocated)
		if counterSaveByteCount <= allocated {
			t.Fatalf(
				"a counter save of a %d byte envelope allocated %d bytes, expected under %d",
				len(stateBytes),
				allocated,
				counterSaveByteCount,
			)
		}

		// and what it streamed is the whole envelope, with the change
		stateBytes, err = localState.getExtenders()
		if err != nil {
			t.Fatal(err)
		}
		state := &struct {
			Addresses []struct {
				Ip           string `json:"ip"`
				SuccessCount int    `json:"success_count"`
			} `json:"addresses"`
		}{}
		if err := json.Unmarshal(stateBytes, state); err != nil {
			t.Fatal(err)
		}
		successCount := -1
		for _, address := range state.Addresses {
			if address.Ip == ips[0].String() {
				successCount = address.SuccessCount
			}
		}
		if len(state.Addresses) != recordCount || successCount != 1 {
			t.Fatalf("stored %d addresses and a success count of %d, expected %d and 1", len(state.Addresses), successCount, recordCount)
		}
	})
}
