package sdk

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// The rows of the extender status. The status is read on every change of the
// directory, up to once a second while extenders are dialed, by the space for
// its listeners and by the app again, so a read makes no text that an earlier
// one made: the encoded key of an extender, the text of its address and its
// color are made once and kept with it (connect
// net_extender_directory_snapshot_test.go).

// A space of a directory without a store and nothing else, so nothing beside a
// test's own calls reads the directory or saves it.
func newExtenderStatusRowsSpace(t *testing.T) *NetworkSpace {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	directory := newSpaceExtenderDirectory(ctx, NewNetworkSpaceKey("space.example", "main"), &NetworkSpaceValues{}, nil, connect.NewNoopLogger())
	t.Cleanup(func() {
		directory.Close()
		cancel()
	})
	return &NetworkSpace{
		ctx:                           ctx,
		extenderDirectory:             directory,
		extenderNodeMonitor:           connect.NewMonitor(),
		extenderStatusChangeListeners: connect.NewCallbackList[ExtenderStatusChangeListener](),
	}
}

// Signs the records of a test's directory.
type extenderStatusRowsSigner struct {
	rootPrivateKey ed25519.PrivateKey
}

func newExtenderStatusRowsSigner(t *testing.T, directory *connect.ExtenderDirectory) *extenderStatusRowsSigner {
	t.Helper()
	rootSeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	rootPrivateKey, err := connect.ExtenderPrivateKeyFromSeed(rootSeed)
	if err != nil {
		t.Fatal(err)
	}
	directory.SetRootKeys(connect.NewExtenderRootKeySet(rootPrivateKey.Public().(ed25519.PublicKey)))
	return &extenderStatusRowsSigner{rootPrivateKey: rootPrivateKey}
}

func newExtenderStatusRowsKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	seed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := connect.ExtenderPublicKeyFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	return publicKey
}

// Applies one record of publicKey, issued at issueTime, for each of ips.
func (self *extenderStatusRowsSigner) apply(
	t *testing.T,
	directory *connect.ExtenderDirectory,
	publicKey ed25519.PublicKey,
	issueTime time.Time,
	carriers []string,
	ips ...string,
) {
	t.Helper()
	addresses := []*protocol.ExtenderAddress{}
	for _, ip := range ips {
		ipVersion := uint32(4)
		if netip.MustParseAddr(ip).Is6() {
			ipVersion = 6
		}
		addresses = append(addresses, &protocol.ExtenderAddress{Ip: ip, IpVersion: ipVersion, Carriers: carriers})
	}
	record, err := connect.SignExtenderRecord(self.rootPrivateKey, &protocol.ExtenderRecordBody{
		PublicKey:    publicKey,
		Addresses:    addresses,
		TcpPort:      443,
		UdpPort:      443,
		CountryCode:  "us",
		IssueTimeMs:  uint64(issueTime.UnixMilli()),
		ExpireTimeMs: uint64(issueTime.Add(24 * time.Hour).UnixMilli()),
		NetworkHost:  "space.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := directory.ApplyRecord(record, connect.ExtenderSourceFeed); err != nil || !changed {
		t.Fatalf("a record of %v: applied %t, %v", ips, changed, err)
	}
}

// Fills the directory with count extenders, half of each family, each with a
// key of its own.
func (self *extenderStatusRowsSigner) applyMany(t *testing.T, directory *connect.ExtenderDirectory, count int) {
	t.Helper()
	carriers := []string{connect.ExtenderCarrierTcp, connect.ExtenderCarrierQuic, connect.ExtenderCarrierDns}
	for i := range count {
		ip := fmt.Sprintf("192.0.2.%d", i/2+1)
		if i%2 == 1 {
			ip = fmt.Sprintf("2001:db8:%x::%x", i, i)
		}
		self.apply(t, directory, newExtenderStatusRowsKey(t), time.Now(), carriers, ip)
	}
}

// 200 extenders and 50 reads without a change: each read answers the texts of
// the first one, not copies made again. The first status is held throughout, so
// a text made again is never at its address.
func TestExtenderStatusMakesTheTextsOfARowOnce(t *testing.T) {
	const count = 200
	const readCount = 50
	_, networkSpace := testExtenderStatusSpace(t)
	signer := newExtenderStatusRowsSigner(t, networkSpace.extenderDirectory)
	signer.applyMany(t, networkSpace.extenderDirectory, count)

	first := networkSpace.GetExtenderStatus()
	if first.Extenders.Len() != count {
		t.Fatalf("%d rows, expected %d", first.Extenders.Len(), count)
	}
	madeAgainCounts := map[string]int{}
	compare := func(name string, text string, firstText string) {
		if text != firstText || text == "" {
			t.Fatalf("the %s is %q, and was %q", name, text, firstText)
		}
		if unsafe.StringData(text) != unsafe.StringData(firstText) {
			madeAgainCounts[name] += 1
		}
	}
	for range readCount - 1 {
		status := networkSpace.GetExtenderStatus()
		for i, extenderInfo := range status.Extenders.getAll() {
			firstInfo := first.Extenders.Get(i)
			compare("id", extenderInfo.Id, firstInfo.Id)
			compare("ip", extenderInfo.Ip, firstInfo.Ip)
			compare("color", extenderInfo.ColorHex, firstInfo.ColorHex)
		}
	}
	for name, madeAgainCount := range madeAgainCounts {
		t.Errorf("%d reads of %d extenders made the %s of a row again %d times", readCount, count, name, madeAgainCount)
	}
}

// What one read allocates, in objects: for each extender the snapshot's copies
// of its key and of its carriers, and for the whole at most what an empty
// status and the lists take. Judged without -race, whose instrumentation
// allocates beside the read.
func TestExtenderStatusReadAllocatesTwoObjectsForEachExtender(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	read := func(count int) float64 {
		networkSpace := newExtenderStatusRowsSpace(t)
		signer := newExtenderStatusRowsSigner(t, networkSpace.extenderDirectory)
		signer.applyMany(t, networkSpace.extenderDirectory, count)
		networkSpace.GetExtenderStatus()
		return testing.AllocsPerRun(50, func() {
			networkSpace.GetExtenderStatus()
		})
	}
	empty := read(0)
	// the snapshot's entries and their list, the rows and theirs, and the
	// joined carriers
	const listCount = 5
	for _, count := range []int{50, 200, 400} {
		allocations := read(count)
		t.Logf("%d extenders: %.0f objects a read, and %.0f with none", count, allocations, empty)
		if bound := empty + listCount + float64(2*count); bound < allocations {
			t.Errorf("a read of %d extenders makes %.0f objects, more than %.0f", count, allocations, bound)
		}
	}
}

// The rows as they were read before the texts were kept with the extenders:
// each text made from the directory's entry, in the order of the text of the
// address.
func extenderStatusRowsMadeAgain(directory *connect.ExtenderDirectory) []ExtenderInfo {
	entries := directory.Snapshot().Entries
	slices.SortFunc(entries, func(a *connect.ExtenderDirectoryEntry, b *connect.ExtenderDirectoryEntry) int {
		return strings.Compare(a.Ip.String(), b.Ip.String())
	})
	extenderInfos := []ExtenderInfo{}
	for _, entry := range entries {
		ip := entry.Ip.String()
		extenderInfo := ExtenderInfo{
			Ip:              ip,
			IpVersion:       entry.IpVersion,
			ColorHex:        GetExtenderColorHex(ip),
			Carriers:        strings.Join(entry.Carriers, ","),
			CountryCode:     entry.CountryCode,
			State:           entry.State,
			Source:          entry.Source,
			LastSuccessTime: extenderStatusTimeMs(entry.LastSuccessTime),
			LastFailureTime: extenderStatusTimeMs(entry.LastFailureTime),
			SuccessCount:    entry.SuccessCount,
			FailureCount:    entry.FailureCount,
			InUse:           entry.InUse,
			ExpireTime:      extenderStatusTimeMs(entry.ExpireTime),
		}
		if 0 < len(entry.PublicKey) {
			extenderInfo.Id = base58Encode(entry.PublicKey)
		}
		extenderInfos = append(extenderInfos, extenderInfo)
	}
	return extenderInfos
}

func extenderStatusRows(status *ExtenderStatus) []ExtenderInfo {
	extenderInfos := []ExtenderInfo{}
	for _, extenderInfo := range status.Extenders.getAll() {
		extenderInfos = append(extenderInfos, *extenderInfo)
	}
	return extenderInfos
}

// The order, the contents and the change notices are what they were: one notice
// one epoch after each change, with the state at its time, for extenders of
// each family, addresses that begin the same, with and without a key, and ones
// that come, change and go. Reads in between tell nobody, and no reader's
// status is another's. The bubble's clock is the only one.
func TestExtenderStatusOrderContentsAndNotices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		networkSpace := newExtenderStatusRowsSpace(t)
		directory := networkSpace.extenderDirectory
		signer := newExtenderStatusRowsSigner(t, directory)
		type notice struct {
			time   time.Time
			status *ExtenderStatus
			rows   []ExtenderInfo
			// what the app reads again when it is told
			readRows []ExtenderInfo
		}
		notices := []notice{}
		networkSpace.startExtenderStatusWatch()
		sub := networkSpace.AddExtenderStatusChangeListener(extenderStatusChangeListenerFunc(func(status *ExtenderStatus) {
			notices = append(notices, notice{
				time:     time.Now(),
				status:   status,
				rows:     extenderStatusRows(status),
				readRows: extenderStatusRows(networkSpace.GetExtenderStatus()),
			})
		}))
		defer sub.Close()
		synctest.Wait()

		step := func(name string, change func(), expectedIps ...string) {
			t.Helper()
			noticeCount := len(notices)
			changeTime := time.Now()
			change()
			time.Sleep(10 * extenderStatusEpoch)
			synctest.Wait()
			if len(notices) != noticeCount+1 {
				t.Fatalf("%s: %d notices, expected one", name, len(notices)-noticeCount)
			}
			told := notices[noticeCount]
			if delay := told.time.Sub(changeTime); delay != extenderStatusEpoch {
				t.Errorf("%s: told after %s, expected %s", name, delay, extenderStatusEpoch)
			}
			ips := []string{}
			for _, extenderInfo := range told.rows {
				ips = append(ips, extenderInfo.Ip)
			}
			if !slices.Equal(ips, expectedIps) {
				t.Errorf("%s: the order is %v, expected %v", name, ips, expectedIps)
			}
			if !slices.Equal(told.rows, told.readRows) {
				t.Errorf("%s: a read of the change answers\n%+v\nand its notice\n%+v", name, told.readRows, told.rows)
			}
			rows := extenderStatusRowsMadeAgain(directory)
			if !slices.Equal(told.rows, rows) {
				t.Errorf("%s: the rows are\n%+v\nand were\n%+v", name, told.rows, rows)
			}
			if told.status.KnownCount != len(rows) {
				t.Errorf("%s: %d known, expected %d", name, told.status.KnownCount, len(rows))
			}

			for range 50 {
				if readRows := extenderStatusRows(networkSpace.GetExtenderStatus()); !slices.Equal(readRows, rows) {
					t.Fatalf("%s: a later read answers\n%+v\nand the first\n%+v", name, readRows, rows)
				}
			}
			time.Sleep(10 * extenderStatusEpoch)
			synctest.Wait()
			if len(notices) != noticeCount+1 {
				t.Fatalf("%s: 50 reads told %d changes", name, len(notices)-noticeCount-1)
			}
		}

		carriers := []string{connect.ExtenderCarrierTcp, connect.ExtenderCarrierQuic}
		bothKey, singleKey := newExtenderStatusRowsKey(t), newExtenderStatusRowsKey(t)
		step("without keys", func() {
			for _, ip := range []string{"192.0.2.2", "2001:db8::2", "192.0.2.100", "192.0.2.1", "2001:db8:1::1", "192.0.2.10", "2001:db8::10", "2001:db8::1"} {
				directory.AddBootstrap(netip.MustParseAddr(ip), connect.ExtenderSourceDns)
			}
		}, "192.0.2.1", "192.0.2.10", "192.0.2.100", "192.0.2.2", "2001:db8:1::1", "2001:db8::1", "2001:db8::10", "2001:db8::2")
		knownIps := []string{"192.0.2.1", "192.0.2.10", "192.0.2.100", "192.0.2.11", "192.0.2.2", "2001:db8:1::1", "2001:db8::1", "2001:db8::10", "2001:db8::2"}
		step("with keys", func() {
			signer.apply(t, directory, bothKey, time.Now(), carriers, "192.0.2.10", "2001:db8::10")
			signer.apply(t, directory, singleKey, time.Now(), nil, "192.0.2.11")
		}, knownIps...)
		step("other carriers", func() {
			signer.apply(t, directory, bothKey, time.Now(), []string{connect.ExtenderCarrierDns}, "192.0.2.10", "2001:db8::10")
		}, knownIps...)
		step("an address of another key", func() {
			signer.apply(t, directory, singleKey, time.Now(), carriers, "192.0.2.11", "2001:db8::10")
		}, knownIps...)
		step("dials", func() {
			directory.RecordSuccess(netip.MustParseAddr("192.0.2.10"), connect.ExtenderConnectModeTcpTls)
			directory.RecordFailure(netip.MustParseAddr("192.0.2.2"), connect.ExtenderConnectModeTcpTls)
			directory.SetInUse(netip.MustParseAddr("192.0.2.10"), 1)
		}, knownIps...)
		step("a revocation", func() {
			revocation, err := connect.SignExtenderRevocation(signer.rootPrivateKey, &protocol.ExtenderRevocationBody{
				PublicKey:   bothKey,
				IssueTimeMs: uint64(time.Now().UnixMilli()),
				NetworkHost: "space.example",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := directory.ApplyRevocation(revocation); err != nil {
				t.Fatal(err)
			}
		}, knownIps...)
		step("all gone", func() {
			directory.Reset(directory.RootKeys())
		})
		step("one came back", func() {
			signer.apply(t, directory, singleKey, time.Now(), carriers, "192.0.2.11")
		}, "192.0.2.11")

		// a status is its reader's own
		rows := extenderStatusRowsMadeAgain(directory)
		own := networkSpace.GetExtenderStatus()
		*own.Extenders.Get(0) = ExtenderInfo{Ip: "203.0.113.1"}
		own.Extenders.Add(&ExtenderInfo{})
		if readRows := extenderStatusRows(networkSpace.GetExtenderStatus()); !slices.Equal(readRows, rows) {
			t.Errorf("what a reader wrote to its status reached another one: %+v", readRows)
		}
		for i, told := range notices {
			if told.status.Extenders.Len() != len(told.rows) || !slices.Equal(extenderStatusRows(told.status), told.rows) {
				t.Errorf("the status of notice %d changed after it was told", i)
			}
		}
	})
}
