//go:build js && wasm && sidecar_page

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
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
	status, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), Urls: testPageServiceUrls(), MemberDevice: true})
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
	databaseName := indexedDbNetworkName(worker.databaseNamePrefix, networkId)
	for key := range testDatabaseRecords(testFakeIndexedDb(t), databaseName) {
		if strings.Contains(key, "/support-log/") {
			t.Fatal("an unenrolled worker persisted a support record")
		}
	}
}

// A clock that advances only when the test moves it. The explicit close drives the final writer flush.
type pageSupportTestClock struct {
	unixSeconds atomic.Int64
}

func (self *pageSupportTestClock) Now() time.Time { return time.Unix(self.unixSeconds.Load(), 0) }

func (self *pageSupportTestClock) After(time.Duration) <-chan time.Time { return nil }

func (self *pageSupportTestClock) AfterFunc(time.Duration, func()) func() bool {
	return func() bool { return false }
}

func TestPageSupportWriterDeletesExpiredSingletonFromIndexedDbOnReopen(t *testing.T) {
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
		if request.URL.Hostname() != "api.pagetest.example" {
			return nil, fmt.Errorf("unexpected fixture service")
		}
		status, body := http.StatusNotFound, `{}`
		if request.Method == http.MethodPost && request.URL.Path == "/sidecar/bind" {
			status, body = http.StatusOK, `{"generation":1}`
		}
		return &http.Response{
			StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	worker := testPageWorker(t)
	networkId, clientId := sidecar.NewId(), sidecar.NewId()
	testOpenNetwork(t, worker, networkId)
	network := worker.current()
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

	// Exercise the lifecycle against the same sealed IndexedDB store the verified member channel supplies.
	// The test supplies the attachment directly so it can advance only the ring's clock.
	clock := &pageSupportTestClock{}
	clock.unixSeconds.Store(now.Unix())
	settings := sidecar.DefaultSupportSettings()
	settings.RingMaxAge, settings.SegmentMaxAge = time.Hour, time.Minute
	openLog := func() *sidecar.MemberPageSupportLog {
		t.Helper()
		log := sidecar.NewMemberPageSupportLog(settings, clock)
		t.Cleanup(log.Close)
		attach := log.PrepareAttach(network.local.LocalStore())
		if attach == nil {
			t.Fatal("the enrolled fixture has no open keychain")
		}
		attach()
		return log
	}
	countSegments := func() int {
		count := 0
		databaseName := indexedDbNetworkName(worker.databaseNamePrefix, networkId)
		for key := range testDatabaseRecords(testFakeIndexedDb(t), databaseName) {
			if strings.Contains(key, "/support-log/") {
				count++
			}
		}
		return count
	}
	log := openLog()
	log.Writer().Event(sidecar.SupportLogCodeAppPageApprovalDecided)
	log.Close()
	if count := countSegments(); count != 1 {
		t.Fatalf("the fixture persisted %d sealed segments", count)
	}
	clock.unixSeconds.Add(int64((settings.RingMaxAge + settings.SegmentMaxAge) / time.Second))
	openLog().Close()
	if count := countSegments(); count != 0 {
		t.Fatalf("reopening the ring left %d expired records at rest in IndexedDB", count)
	}
}
