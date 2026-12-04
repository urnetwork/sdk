//go:build js && wasm && sidecar_page

package main

import (
	"strings"
	"testing"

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
	if writer == nil || writer != network.supportLog {
		t.Fatal("the protected page did not install its local writer")
	}
	if _, ok := writer.(*sidecar.SupportLog); ok {
		t.Fatal("the protected page writer can supply a SupportClient bundle")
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
