//go:build js && wasm && sidecar_page

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"path"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
)

func TestPageSupportWriterStaysLocalAndDeferredUntilVerifiedAdmission(t *testing.T) {
	legacyWorker := testPageWorker(t)
	testOpenNetwork(t, legacyWorker, sidecar.NewId())
	if legacyWorker.current().settings.SupportLog != nil {
		t.Fatal("the legacy page installed a support writer")
	}

	worker := testPageWorker(t)
	networkId := sidecar.NewId()
	status, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: true})
	if err != nil || !status.MemberDevice {
		t.Fatalf("protected worker open: %+v %v", status, err)
	}
	network := worker.current()
	writer := network.settings.SupportLog
	if writer == nil || network.supportLog == nil {
		t.Fatal("the protected page did not install its local writer")
	}
	if reflect.TypeOf(writer).NumMethod() != 1 {
		t.Fatal("the injected writer exposes a lifecycle or read capability")
	}
	if reply := testPageReply(t, worker, `{"op":"approvals_pending","id":"pending"}`); reply.Ok {
		t.Fatal("an unenrolled worker got an approval channel")
	}
	writer.Event(sidecar.SupportLogCodeAppPageApprovalDecided)
	for _, requestJson := range []string{`{"op":"support_logs","id":"logs"}`, `{"op":"support_export","id":"export"}`} {
		if reply := testPageReply(t, worker, requestJson); reply.Ok || reply.Code != sidecarworker.CodeUnknownOperation {
			t.Fatalf("the Worker exposes a support ring operation: %+v", reply)
		}
	}
	if err := worker.close(t.Context()); err != nil {
		t.Fatal(err)
	}
	databaseName := indexedDbMemberName(worker.databaseNamePrefix, networkId, testMemberId)
	for key := range testDatabaseRecords(testFakeIndexedDb(t), databaseName) {
		if strings.Contains(key, "/support-log/") {
			t.Fatal("an unenrolled worker persisted a support record")
		}
	}
}

// A clock that advances only when the test moves it and can wake the writer on demand.
type pageSupportTestClock struct {
	unixSeconds atomic.Int64
	waiting     chan struct{}
	ticks       chan time.Time
}

func (self *pageSupportTestClock) Now() time.Time { return time.Unix(self.unixSeconds.Load(), 0) }

func (self *pageSupportTestClock) After(time.Duration) <-chan time.Time {
	select {
	case self.waiting <- struct{}{}:
	default:
	}
	return self.ticks
}

func (self *pageSupportTestClock) AfterFunc(time.Duration, func()) func() bool {
	return func() bool { return false }
}

// The tests use a local enrollment fixture and the real sealed IndexedDB backend.
func testEnrolledPageSupportStore(t *testing.T) (*pageNetwork, string) {
	t.Helper()
	return testEnrolledPage(t, &pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls()}, nil)
}

// A page Worker that opened config and enrolled there, beside a fake api that answers the enrollment's bind and what
// answer gives, 404 for the rest; answer may be nil. With the name of the network's database.
func testEnrolledPage(t *testing.T, config *pageOpenConfig, answer func(request *http.Request) (string, bool)) (*pageNetwork, string) {
	t.Helper()
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Hostname() != "api.pagetest.example" {
			return nil, fmt.Errorf("unexpected fixture service")
		}
		status, body := http.StatusNotFound, `{}`
		if request.Method == http.MethodPost && request.URL.Path == "/sidecar/bind" {
			status, body = http.StatusOK, `{"generation":1}`
		} else if answer != nil {
			if answered, ok := answer(request); ok {
				status, body = http.StatusOK, answered
			}
		}
		// every answer names the group of the connection, as the lb's do, so the page's TLS group gate opens its keychain
		header := http.Header{"Content-Type": {"application/json"}, sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	if config.MemberId == "" {
		config.MemberId = testMemberId.String()
	}
	worker := testPageWorker(t)
	networkId, err := sidecar.ParseId(config.NetworkId)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.open(config); err != nil {
		t.Fatal(err)
	}
	network, clientId := worker.current(), sidecar.NewId()
	now := time.Now()
	claims := fmt.Sprintf(`{"network_id":%q,"client_id":%q,"device_id":%q,"iat":%d,"exp":%d,"strict_exp":true,"admin_refused":true,"declares_no_egress":true}`,
		networkId, clientId, sidecar.NewId(), now.Unix(), now.Add(7*24*time.Hour).Unix())
	encode := base64.RawURLEncoding.EncodeToString
	token := encode([]byte(`{"alg":"RS256"}`)) + "." + encode([]byte(claims)) + ".YQ"
	if err := network.local.EnrollPageClient(t.Context(), networkId, false, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
		return &sidecar.SidecarAuthClientResult{
			ClientId: clientId, ByClientJwt: token, AdminRefused: true, StrictExp: true, DeclaresNoEgress: true,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return network, indexedDbMemberName(worker.databaseNamePrefix, networkId, testMemberId)
}

func testPageSupportSegmentKeys(t *testing.T, databaseName string) []string {
	t.Helper()
	var keys []string
	for key := range testDatabaseRecords(testFakeIndexedDb(t), databaseName) {
		if strings.Contains(key, "/support-log/") && strings.HasSuffix(key, ".seg") {
			keys = append(keys, key)
		}
	}
	return keys
}

func TestPageSupportWriterDeletesExpiredSingletonFromIndexedDbOnReopen(t *testing.T) {
	network, databaseName := testEnrolledPageSupportStore(t)
	store := network.local.LocalStore()
	// Exercise the lifecycle against the same sealed IndexedDB store the verified member channel supplies.
	// The test supplies the attachment directly so it can advance only the ring's clock.
	clock := &pageSupportTestClock{}
	clock.unixSeconds.Store(time.Now().Unix())
	settings := sidecar.DefaultSupportSettings()
	settings.RingMaxAge, settings.SegmentMaxAge = time.Hour, time.Minute
	openLog := func() *sidecar.MemberPageSupportLog {
		t.Helper()
		log := sidecar.NewMemberPageSupportLog(settings, clock)
		t.Cleanup(log.Close)
		attach := log.PrepareAttach(store)
		if attach == nil {
			t.Fatal("the enrolled fixture has no open keychain")
		}
		attach()
		return log
	}
	log := openLog()
	log.Writer().Event(sidecar.SupportLogCodeAppPageApprovalDecided)
	log.Close()
	if count := len(testPageSupportSegmentKeys(t, databaseName)); count != 1 {
		t.Fatalf("the fixture persisted %d sealed segments", count)
	}
	clock.unixSeconds.Add(int64((settings.RingMaxAge + settings.SegmentMaxAge) / time.Second))
	openLog().Close()
	if count := len(testPageSupportSegmentKeys(t, databaseName)); count != 0 {
		t.Fatalf("reopening the ring left %d expired records at rest in IndexedDB", count)
	}
}

func TestPageSupportWriterDropsExpiredQueuedEventsBeforeSealingInIndexedDb(t *testing.T) {
	network, databaseName := testEnrolledPageSupportStore(t)
	store := network.local.LocalStore()
	clock := &pageSupportTestClock{waiting: make(chan struct{}, 1), ticks: make(chan time.Time, 1)}
	clock.unixSeconds.Store(time.Now().Unix())
	settings := sidecar.DefaultSupportSettings()
	settings.RingMaxAge = time.Hour
	log := sidecar.NewMemberPageSupportLog(settings, clock)
	t.Cleanup(log.Close)
	<-clock.waiting
	writer := log.Writer()
	writer.Event(sidecar.SupportLogCodeAppPageApprovalRefused)
	attach := log.PrepareAttach(store)
	if attach == nil {
		t.Fatal("the enrolled fixture has no open keychain")
	}
	// A malformed IndexedDB value makes the inventory fail until the fixture removes it.
	control := testFakeIndexedDb(t)
	faultPath := "net/" + network.networkId.String() + "/support-log/inventory-fault"
	control.Call("setRaw", databaseName, indexedDbFilesStore, faultPath, "temporary fixture fault")
	defer control.Call("setRaw", databaseName, indexedDbFilesStore, faultPath, js.Undefined())
	attach()
	<-clock.waiting
	if count := len(testPageSupportSegmentKeys(t, databaseName)); count != 0 {
		t.Fatal("the failed inventory attached the ring")
	}
	control.Call("setRaw", databaseName, indexedDbFilesStore, faultPath, js.Undefined())
	clock.unixSeconds.Add(int64(settings.RingMaxAge/time.Second) + 1)
	freshTime := clock.Now()
	writer.Event(sidecar.SupportLogCodeAppPageApprovalDecided)
	clock.ticks <- freshTime
	<-clock.waiting

	segmentKeys := testPageSupportSegmentKeys(t, databaseName)
	if len(segmentKeys) != 1 {
		t.Fatalf("the recovered ring wrote %d sealed segments", len(segmentKeys))
	}
	ringStore, err := store.Directory("support-log", "support-log")
	if err != nil {
		t.Fatal(err)
	}
	segment, err := sidecar.OpenSidecarStoreLog(ringStore, path.Base(segmentKeys[0]))
	if err != nil {
		t.Fatal(err)
	}
	var content []byte
	if err := segment.Read(func(_ uint64, record []byte) error {
		content = append(content, record...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body := binary.AppendUvarint(nil, uint64(freshTime.Unix()))
	body = binary.AppendUvarint(body, uint64(sidecar.SupportLogCodeAppPageApprovalDecided))
	body = append(body, 0)
	want := binary.AppendUvarint([]byte("urnetwork-support-log-v1\n"), uint64(len(body)))
	want = append(want, body...)
	want = binary.BigEndian.AppendUint32(want, crc32.ChecksumIEEE(body))
	if !bytes.Equal(content, want) {
		t.Fatal("the authenticated IndexedDB segment did not contain exactly the fresh event")
	}
}
