//go:build js && wasm && sidecar_page

// A page whose network has a label knows its mail domain once it is enrolled, from api alone, with a dns block that answers
// no page. test/sidecarwasm_network_label.test.ts builds and runs it.

package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

func TestPageKnowsItsNetworksMailDomain(t *testing.T) {
	installTestPageWebSocket(t)
	list, err := sidecar.SidecarHostListV1()
	if err != nil {
		t.Fatal(err)
	}
	networkId := sidecar.NewId()
	installTestPageTlsGroupMint(t, networkId)
	labelReads := &atomic.Int32{}
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), testPageServiceUrls().Dns) {
			// what a browser's fetch answers where a service names no origin
			return nil, fmt.Errorf("net/http: fetch() failed: TypeError: Failed to fetch")
		}
		status, body := http.StatusNotFound, "{}"
		switch r.URL.Path {
		case "/sidecar/bind":
			status, body = http.StatusOK, `{"generation":1}`
		case "/sidecar/label":
			labelReads.Add(1)
			status, body = http.StatusOK, fmt.Sprintf(`{"network_id":%q,"label":"a7q2m9x4k1","alias":"team-live"}`, networkId)
		}
		header := http.Header{"Content-Type": {"application/json"}, sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, networkId)
	if reply := testPageReply(t, worker, `{"op":"enroll","id":"e","code":"one-time"}`); !reply.Ok {
		t.Fatalf("enroll: %+v", reply)
	}
	waitTestPageIdentity(t, worker.current())
	mail, err := worker.current().local.Mail()
	if err != nil {
		t.Fatal(err)
	}
	want := "team-live." + list.UserRoot
	deadline := time.Now().Add(testPageConnectTimeout)
	for {
		domain, _ := mail.ReceiverDomain("smtp/25/mx")
		if domain == want {
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the page's mail domain is %q, want %q; the label was read %d times", domain, want, labelReads.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
