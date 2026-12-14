//go:build linux && !android && !ios_extension && !sdk_mobile_bind && !sidecar_http

package sdk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/evsservice"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/sidecartest"
	"github.com/urnetwork/sidecar/sidecartest/evsgit"
)

const (
	syntheticHolderUrl  = "https://holder.example"
	syntheticCentralUrl = "https://evs.example"
)

// An in-process EVS route fixture for app calls. Selection is injected, keys
// and config are the git world's fakes. Each start builds a fresh EVS engine
// with empty fake Redis over unchanged fake blobs. This is not a native holder.
type syntheticCommunityHolder struct {
	host *sidecartest.FakeHost
	deps *evsgit.WorldEvsDeps

	mu       sync.Mutex
	handler  http.Handler
	closeRun func()
	calls    syntheticHolderCalls
}

type syntheticHolderCalls struct {
	central, unexpected     int
	push, read, offlineRead int
}

func newSyntheticCommunityHolder(t *testing.T) (*syntheticCommunityHolder, *evsgit.World) {
	t.Helper()
	fixture := &syntheticCommunityHolder{host: sidecartest.NewFakeHost(t.Context(), sidecar.RealClock{}, nil, nil, nil)}
	sidecartest.RegisterEvsTwins(fixture.host.Redis)
	t.Cleanup(fixture.stop)
	settings := evsgit.DefaultWorldSettings()
	// No device has a local Git tier. The world only requires a hook command
	// when constructing its client fixture.
	settings.HookCommand = []string{"unused"}
	settings.Format2 = true
	settings.Evs = &evsgit.WorldEvs{
		NewHost: func(ctx context.Context, deps *evsgit.WorldEvsDeps) (*evsgit.WorldEvsHost, error) {
			fixture.deps = deps
			if err := fixture.host.Gates.Set(evsgit.WorldGates(deps.NetworkId, true)); err != nil {
				return nil, err
			}
			fixture.host.Quota.SetBalance(connect.Id(deps.NetworkId), 1<<40)
			cluster, err := fixture.host.Blobs.FirstCluster()
			if err != nil {
				return nil, err
			}
			if err := fixture.start(ctx); err != nil {
				return nil, err
			}
			return &evsgit.WorldEvsHost{
				Handler: http.HandlerFunc(fixture.serveHTTP),
				Blobs:   fixture.host.Blobs,
				Cluster: cluster,
			}, nil
		},
		IssueToken: func(principal *sidecar.Principal) (string, error) {
			return fixture.host.Authenticator.Issue(principal), nil
		},
	}
	return fixture, evsgit.NewWorld(t, settings)
}

func (self *syntheticCommunityHolder) start(ctx context.Context) error {
	self.mu.Lock()
	defer self.mu.Unlock()
	if self.handler != nil {
		return fmt.Errorf("the synthetic holder is already serving")
	}
	host := self.host.ServiceHost()
	usage, err := evsservice.NewUsageBatcher(ctx, host, nil)
	if err != nil {
		return err
	}
	quota, err := evsservice.NewQuotaGate(ctx, host, nil)
	if err != nil {
		usage.Close()
		return err
	}
	settings := evsservice.DefaultEvsSettings()
	settings.BatchFlushDelay = 0
	settings.PushUnknownRereadInterval = 0
	engine, err := evsservice.NewEvsEngine(ctx, host, settings, &evsservice.EvsEngineDeps{
		AuthState: self.deps.AuthState,
		GateViews: self.deps.GateViews,
		Uploads:   &evsservice.EvsUploadDeps{Keys: self.deps.ReceiptKeys, Quota: quota, Usage: usage},
	})
	if err != nil {
		quota.Close()
		usage.Close()
		return err
	}
	self.handler = engine.Handler()
	self.closeRun = func() {
		engine.Drain()
		engine.Close()
		quota.Close()
		usage.Close()
		self.host.Redis.LoseEverything()
	}
	return nil
}

func (self *syntheticCommunityHolder) stop() {
	self.mu.Lock()
	closeRun := self.closeRun
	self.closeRun, self.handler = nil, nil
	self.mu.Unlock()
	if closeRun != nil {
		closeRun()
	}
}

func (self *syntheticCommunityHolder) serveHTTP(w http.ResponseWriter, r *http.Request) {
	self.mu.Lock()
	handler := self.handler
	status, code := 0, protocol.EvsRefusalCode_EVS_REFUSAL_CODE_UNSPECIFIED
	switch r.URL.Scheme + "://" + r.URL.Host {
	case syntheticCentralUrl:
		self.calls.central++
		status, code = http.StatusForbidden, protocol.EvsRefusalCode_EVS_REFUSAL_SCOPE
	case syntheticHolderUrl:
		if strings.HasSuffix(r.URL.Path, "/push") && r.Method == http.MethodPost {
			self.calls.push++
		}
		if strings.HasSuffix(r.URL.Path, "/read") && r.Method == http.MethodPost {
			if handler != nil {
				self.calls.read++
			} else {
				self.calls.offlineRead++
			}
		}
		if handler == nil {
			status, code = http.StatusServiceUnavailable, protocol.EvsRefusalCode_EVS_REFUSAL_UNAVAILABLE
		}
	default:
		self.calls.unexpected++
		status = http.StatusBadGateway
	}
	self.mu.Unlock()
	if status == 0 {
		handler.ServeHTTP(w, r)
		return
	}
	if status == http.StatusBadGateway {
		http.Error(w, "unknown synthetic authority", status)
		return
	}
	body, _ := proto.Marshal(&protocol.EvsRefusalReply{Code: code})
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (self *syntheticCommunityHolder) snapshot() syntheticHolderCalls {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.calls
}

// The same wrapper and backend used by GetEvs, with the test world's native
// EVS client instead of a real app enrollment.
func openSyntheticHolderEvs(t *testing.T, world *evsgit.World, label, origin string) (*SidecarEvs, *evsgit.Device) {
	t.Helper()
	device := world.Device(label, &evsgit.DeviceSettings{NoLocalTier: true, EvsUrl: origin})
	evs := newSidecarEvs(t.Context(), &sidecarEvsClientBackend{client: device.Client}, defaultSidecarEvsSettings())
	t.Cleanup(evs.close)
	return evs, device
}

func TestStore2SyntheticHolderRouteKeepsSignedHistoryAcrossRestart(t *testing.T) {
	fixture, world := newSyntheticCommunityHolder(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	writer, laptop := openSyntheticHolderEvs(t, world, "laptop", syntheticHolderUrl)
	reader, desktop := openSyntheticHolderEvs(t, world, "desktop", syntheticHolderUrl)
	control, _ := openSyntheticHolderEvs(t, world, "central-origin control", syntheticCentralUrl)

	repoId := newId([16]byte(world.RepoId()))
	const path = "notes/outline.txt"
	// Each save changes the store, not a fixture catalog. The contents stay
	// large enough that EVS must keep sealed segment bytes on the holder.
	first := bytes.Repeat([]byte("first synthetic outline\n"), 1800)
	second := bytes.Repeat([]byte("revised synthetic outline\n"), 1800)
	write := func(evs *SidecarEvs, body []byte) int64 {
		t.Helper()
		cb := newTestEvsCallback[*SidecarResult]()
		evs.Write(repoId, path, body, "on", cb)
		got, err := cb.await(t)
		if err != nil || got == nil || !got.Ok {
			t.Fatalf("save outline: %+v, %v", got, err)
		}
		version, err := strconv.ParseInt(got.Value, 10, 64)
		if err != nil || version <= 0 {
			t.Fatalf("invalid acknowledged version %q", got.Value)
		}
		return version
	}
	read := func(evs *SidecarEvs, version int64) *SidecarBytes {
		t.Helper()
		cb := newTestEvsCallback[*SidecarBytes]()
		evs.ReadVersion(repoId, path, version, cb)
		got, err := cb.await(t)
		if err != nil || got == nil {
			t.Fatalf("read version %d: %v", version, err)
		}
		return got
	}
	original, edited := write(writer, first), write(writer, second)
	writtenCalls := fixture.snapshot()
	if original >= edited || writtenCalls.push != 2 || writtenCalls.central != 0 || writtenCalls.unexpected != 0 {
		t.Fatalf("the two acknowledged versions did not land only at the holder: %+v", writtenCalls)
	}
	if files := fixture.host.Blobs.Dump(); !hasSyntheticHolderSegment(files, first, second) {
		t.Fatal("the holder's backing store has no sealed outline segments")
	}

	// Record the signed ref and push, which the app view omits.
	coreRead := func(device *evsgit.Device) *sidecar.EvsFileInfo {
		t.Helper()
		info, err := device.Client.Repo(world.RepoId()).ReadVersion(ctx, &sidecar.EvsReadArgs{
			Path: path, Version: uint64(original), Fresh: true, MaxByteCount: int64(len(first)),
		}, io.Discard)
		if err != nil || info == nil || info.RefId == (sidecar.Id{}) || info.PushId == (sidecar.Id{}) {
			t.Fatalf("read the signed ref and push for the acknowledged version: %v", err)
		}
		return info
	}
	beforeCut := coreRead(laptop)

	// Calibrate the denial counter with a separate SDK read aimed at central.
	beforeControl := fixture.snapshot()
	if beforeControl.central != 0 || beforeControl.unexpected != 0 {
		t.Fatalf("the signed read escaped the holder: %+v", beforeControl)
	}
	if denied := read(control, original); denied.Ok || denied.Code != "EVS_SCOPE" || len(denied.Data) != 0 {
		t.Fatalf("the central control returned ok=%t, code=%q and %d bytes", denied.Ok, denied.Code, len(denied.Data))
	}
	controlCalls := fixture.snapshot()
	wantControl := beforeControl
	wantControl.central++
	if controlCalls != wantControl {
		t.Fatalf("the central control did not hit only the denial monitor: got %+v, want %+v", controlCalls, wantControl)
	}

	fixture.stop()
	// This is the desktop's first attempted read of the repo.
	if offline := read(reader, original); offline.Ok || offline.Code != sidecarEvsCodeUnavailable || len(offline.Data) != 0 || offline.SignerSidecarId != nil {
		t.Fatalf("the unavailable holder returned ok=%t, code=%q, %d bytes and signer %v",
			offline.Ok, offline.Code, len(offline.Data), offline.SignerSidecarId)
	}
	offlineCalls := fixture.snapshot()
	if offlineCalls.offlineRead <= controlCalls.offlineRead || offlineCalls.read != controlCalls.read ||
		offlineCalls.central != controlCalls.central || offlineCalls.unexpected != 0 {
		t.Fatalf("unexpected routes during the holder cut: before %+v, after %+v", controlCalls, offlineCalls)
	}

	if err := fixture.start(t.Context()); err != nil {
		t.Fatal(err)
	}
	historyCallback := newTestEvsCallback[*SidecarHistory]()
	reader.History(repoId, path, historyCallback)
	history, err := historyCallback.await(t)
	if err != nil || history == nil || !history.Ok || history.Versions == nil || history.Versions.Len() != 2 {
		t.Fatalf("recovered outline history: %+v, %v", history, err)
	}
	newest, oldest := history.Versions.Get(0), history.Versions.Get(1)
	var undo []byte
	for index, expected := range []struct {
		version int64
		body    []byte
	}{{edited, second}, {original, first}} {
		row := history.Versions.Get(index)
		data := read(reader, expected.version)
		if !data.Ok || row.Version != expected.version || data.Version != row.Version ||
			row.State != "kept" || row.SignerSidecarId == nil || row.SignerSidecarId.String() != laptop.SidecarId.String() ||
			data.SignerSidecarId == nil || data.SignerSidecarId.String() != laptop.SidecarId.String() ||
			row.CommitVersion <= 0 || data.CommitVersion != row.CommitVersion || row.TimeMillis <= 0 || data.TimeMillis != row.TimeMillis ||
			!bytes.Equal(data.Data, expected.body) {
			t.Fatalf("the restored holder did not serve signed outline version %d: history %+v, read status %q", expected.version, row, data.Code)
		}
		if expected.version == original {
			undo = data.Data
		}
	}
	if newest.CommitVersion != history.HeadVersion || newest.CommitVersion <= oldest.CommitVersion || newest.TimeMillis < oldest.TimeMillis {
		t.Fatalf("recovered history is out of order: %+v, %+v", newest, oldest)
	}
	afterCut := coreRead(desktop)
	if afterCut.RefId != beforeCut.RefId || afterCut.PushId != beforeCut.PushId || afterCut.CommitVersion != beforeCut.CommitVersion {
		t.Fatal("the new engine did not serve the original signed push, ref and commit")
	}
	restored := write(reader, undo)
	redo := read(writer, restored)
	if restored <= edited || !redo.Ok || redo.Version != restored || redo.SignerSidecarId == nil ||
		redo.SignerSidecarId.String() != desktop.SidecarId.String() || !bytes.Equal(redo.Data, first) {
		t.Fatal("the independent app did not restore the historical bytes as its own signed version")
	}
	if retained := read(writer, edited); !retained.Ok || !bytes.Equal(retained.Data, second) {
		t.Fatal("undo discarded the signed edit it replaced")
	}
	if got := fixture.snapshot(); got.central != controlCalls.central || got.unexpected != 0 ||
		got.read <= offlineCalls.read || got.push != offlineCalls.push+1 || got.offlineRead != offlineCalls.offlineRead {
		t.Fatalf("writes and recovered reads did not stay on the synthetic holder: before restart %+v, after %+v", offlineCalls, got)
	}
}

func hasSyntheticHolderSegment(files map[string][]byte, plaintexts ...[]byte) bool {
	found := false
	for key, data := range files {
		if !strings.Contains(key, "/seg/") {
			continue
		}
		found = true
		for _, plaintext := range plaintexts {
			if bytes.Contains(data, plaintext[:64]) {
				return false
			}
		}
	}
	return found
}
