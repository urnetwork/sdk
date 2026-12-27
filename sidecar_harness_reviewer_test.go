//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A paired native account. It can change the current network before a
// response or simulate a daemon without support for a quoted edit.
type testHarnessReviewerDaemon struct {
	sidecarBackend
	t        *testing.T
	selected string
	change   bool
	old      bool
	edits    []sidecar.HarnessReviewerParams
}

func (self *testHarnessReviewerDaemon) network() string { return self.selected }

func (self *testHarnessReviewerDaemon) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	self.t.Helper()
	request, ok := params.(*sidecar.HarnessReviewerParams)
	if !ok || method != sidecar.HarnessDaemonMethodReviewer || !confirmed || request.Network != self.selected || request.Network == "" {
		self.t.Fatal("lost host binding or confirmation")
	}
	if self.old {
		return nil
	}
	if self.change {
		self.selected = "switched"
	}
	switch {
	case request.Read:
		*reply.(*sidecar.HarnessReviewers) = sidecar.HarnessReviewers{Default: sidecar.HarnessReviewer{Model: "auto", On: true}}
	case request.Template:
		if !request.Inspect || request.Program != "" || request.Agent != "" || request.Quote != "" || request.Model != "auto" {
			self.t.Fatal("template preview escaped draft scope")
		}
		*reply.(*sidecar.HarnessReviewerPreview) = sidecar.HarnessReviewerPreview{Template: self.selected != "legacy", Choice: sidecar.HarnessReviewer{On: true, Model: "auto"}, Summary: "Draft?", Quote: "draft-reviewed"}
	case request.Inspect:
		if request.Quote != "" || request.Model != "auto" || request.Agent != "" || request.Program != "notes" {
			self.t.Fatalf("bad preview %+v", request)
		}
		*reply.(*sidecar.HarnessReviewerPreview) = sidecar.HarnessReviewerPreview{Summary: "Review?", Quote: "reviewed"}
	default:
		self.edits = append(self.edits, *request)
	}
	return nil
}

func TestSidecarHarnessReviewerSettings(t *testing.T) {
	daemon := &testHarnessReviewerDaemon{t: t, selected: "private"}
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.Reviewers()
	var current sidecar.HarnessReviewers
	if err != nil || json.Unmarshal([]byte(raw), &current) != nil || !current.Default.On || current.Default.Model != "auto" {
		t.Fatalf("read %q: %v", raw, err)
	}
	raw, err = view.ReviewerPreview("", "notes", "auto")
	var preview sidecar.HarnessReviewerPreview
	if err != nil || json.Unmarshal([]byte(raw), &preview) != nil || preview.Quote != "reviewed" || preview.Summary != "Review?" {
		t.Fatalf("quote %q: %v", raw, err)
	}
	if !errors.Is(view.SetReviewer("", "notes", "auto", preview.Quote, false), sidecar.ErrHarnessReviewPersonOnly) || !errors.Is(view.SetReviewer("", "notes", "auto", "", true), errSidecarHarnessRequest) || !errors.Is(view.SetReviewer("lead", "notes", "auto", preview.Quote, true), errSidecarHarnessRequest) || len(daemon.edits) != 0 {
		t.Fatal("invalid or unconfirmed request reached the daemon")
	}
	if err := view.SetReviewer("", "notes", "auto", preview.Quote, true); err != nil {
		t.Fatal(err)
	}
	if len(daemon.edits) != 1 || daemon.edits[0].Program != "notes" || daemon.edits[0].Model != "auto" || daemon.edits[0].Quote != preview.Quote {
		t.Fatalf("wrong edit %+v", daemon.edits)
	}
	daemon.old = true
	if raw, err := view.ReviewerPreview("", "notes", "auto"); raw != "" || !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("missing quote %q: %v", raw, err)
	}
	daemon.old = false
	daemon.change = true
	if raw, err := view.ReviewerPreview("", "notes", "auto"); raw != "" || !errors.Is(err, errSidecarHarnessSearchNetworkChanged) {
		t.Fatalf("rebound quote %q: %v", raw, err)
	}
}

// Rendering T69 inside a template does not set a member preference. A
// returned quote for an unrecognized scope is not a template preview.
func TestSidecarHarnessReviewerTemplate(t *testing.T) {
	daemon := &testHarnessReviewerDaemon{t: t, selected: "private"}
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.ReviewerTemplatePreview("auto")
	var draft sidecar.HarnessReviewerPreview
	if err != nil || json.Unmarshal([]byte(raw), &draft) != nil || !draft.Template || draft.Quote != "draft-reviewed" || draft.Choice.Model != "auto" || !draft.Choice.On {
		t.Fatalf("draft %q: %v", raw, err)
	}
	daemon.selected = "legacy"
	if raw, err = view.ReviewerTemplatePreview("auto"); raw != "" || !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("unscoped draft %q: %v", raw, err)
	}
	daemon.change = true
	if raw, err = view.ReviewerTemplatePreview("auto"); raw != "" || !errors.Is(err, errSidecarHarnessSearchNetworkChanged) {
		t.Fatalf("rebound draft %q: %v", raw, err)
	}
	if len(daemon.edits) != 0 {
		t.Fatal("preview silently changed a setting")
	}
}

// The daemon's side of an app that never paired: `ur` enrolled the network,
// and the app knows it from the status alone.
type testHarnessReviewerChannel struct {
	t        *testing.T
	networks []sidecarControlNetworkStatus
	calls    []string
	// runs while the daemon answers a reviewer call
	during func()
}

func (self *testHarnessReviewerChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.t.Helper()
	if method == sidecarControlMethodStatus {
		result.(*sidecarControlStatus).Networks = self.networks
		return nil
	}
	request, ok := params.(*sidecar.HarnessReviewerParams)
	if !ok || method != sidecar.HarnessDaemonMethodReviewer || !confirmed || !request.Read {
		self.t.Fatalf("unexpected call %s", method)
	}
	self.calls = append(self.calls, request.Network)
	*result.(*sidecar.HarnessReviewers) = sidecar.HarnessReviewers{Default: sidecar.HarnessReviewer{Model: "auto", On: true}}
	if self.during != nil {
		self.during()
	}
	return nil
}

func (self *testHarnessReviewerChannel) close() {}

// An app that has not paired reads the reviewer of the network the daemon
// names, before any other call of its own. It asks for none where the daemon
// hosts none, and keeps no answer that crossed a change of network.
func TestSidecarHarnessReviewerUnpaired(t *testing.T) {
	first := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 1}
	second := sidecarControlNetworkStatus{NetworkId: NewId(), SidecarId: NewId(), State: sidecarRemoteStateOnline, Generation: 1}
	open := func(networks ...sidecarControlNetworkStatus) (*SidecarHarness, *sidecarRemoteBackend, *testHarnessReviewerChannel) {
		channel := &testHarnessReviewerChannel{t: t, networks: networks}
		backend := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) { return channel, nil }, defaultSidecarRemoteSettings(), nil, nil)
		t.Cleanup(backend.close)
		return &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: backend}}, backend, channel
	}
	view, backend, channel := open(first)
	if raw, err := view.Reviewers(); err != nil || raw == "" || backend.network() != "" {
		t.Fatalf("read %q: %v", raw, err)
	}
	if len(channel.calls) != 1 || channel.calls[0] != first.NetworkId.String() {
		t.Fatalf("asked for %q, want the daemon's network", channel.calls)
	}
	// a status is applied after its own call has ended, so one read earlier can
	// move the app to another network while this call is answered
	channel.during = func() {
		backend.applyStatusAt(&sidecarControlStatus{Networks: []sidecarControlNetworkStatus{second}}, false, false, backend.revision())
	}
	if raw, err := view.Reviewers(); raw != "" || !errors.Is(err, errSidecarHarnessSearchNetworkChanged) {
		t.Fatalf("kept %q of another network: %v", raw, err)
	}
	view, _, channel = open()
	if raw, err := view.Reviewers(); raw != "" || !errors.Is(err, errSidecarHarnessRequest) || len(channel.calls) != 0 {
		t.Fatalf("no network: %q, %v after %d calls", raw, err, len(channel.calls))
	}
}
