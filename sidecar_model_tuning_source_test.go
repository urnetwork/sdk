//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar/tuning"
)

// A daemon that answers the tuning calls from a script. Its long poll waits for
// a change as the real one does. Safe for concurrent use.
type sidecarTestTuningDaemon struct {
	sidecarBackend

	lock      sync.Mutex
	calls     []string
	answers   map[string]string
	err       error
	revision  int
	changed   chan struct{}
	dials     int
	sessionOk bool
}

func (self *sidecarTestTuningDaemon) network() string {
	return "a-network"
}

func (self *sidecarTestTuningDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.calls = append(self.calls, fmt.Sprintf("%s %v %s", method, confirmed, content))
	if self.err != nil || result == nil {
		return self.err
	}
	return json.Unmarshal([]byte(self.answers[method]), result)
}

func (self *sidecarTestTuningDaemon) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.dials += 1
	self.sessionOk = true
	return &sidecarTestTuningSession{daemon: self}, nil
}

func (self *sidecarTestTuningDaemon) moveWithLock() {
	self.revision += 1
	close(self.changed)
	self.changed = make(chan struct{})
}

type sidecarTestTuningSession struct {
	sidecarControlChannel
	daemon *sidecarTestTuningDaemon
}

func (self *sidecarTestTuningSession) close() {}

func (self *sidecarTestTuningSession) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	after := params.(*tuning.Params).After
	daemon := self.daemon
	daemon.lock.Lock()
	changed, waits := daemon.changed, after != nil && *after == uint64(daemon.revision)
	daemon.lock.Unlock()
	if waits {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-time.After(10 * time.Second):
		}
	}
	daemon.lock.Lock()
	defer daemon.lock.Unlock()
	if !daemon.sessionOk {
		return io.ErrUnexpectedEOF
	}
	*result.(*tuning.StatusView) = tuning.StatusView{Revision: uint64(daemon.revision)}
	return nil
}

func newSidecarTestTuningDaemon() (*sidecarTestTuningDaemon, *sidecarTuningBackend) {
	daemon := &sidecarTestTuningDaemon{changed: make(chan struct{}), answers: map[string]string{
		tuning.MethodModels:   `[{"model":"engy-glm-5","provider":"engy","pays":"balance"},{"model":"engy-glm-5.2","provider":"engy","pays":"balance"}]`,
		tuning.MethodEstimate: `{"subject":{"model":"engy-glm-5.2","counting":"charged"},"estimate":{"likely_runs":240,"limit":{"nano_usd":8000000000}}}`,
		tuning.MethodFile:     `{"name":"a.json","text":"{}","sha256":"aa","summary":"","own_name":"mine"}`,
		tuning.MethodSend:     `{"refusal":"secret_warned","refused":{"code":"secret_warned","secret_class":"api_key"}}`,
	}}
	return daemon, &sidecarTuningBackend{sidecarNetworkMember: &sidecarNetworkMember{remote: daemon}}
}

// Each call names the network the daemon is paired with, and only what the person
// pressed is confirmed.
func TestSidecarTuningSourceCalls(t *testing.T) {
	ctx := context.Background()
	daemon, source := newSidecarTestTuningDaemon()
	view, err := source.model(ctx, "engy-glm-5.2-high")
	if err != nil || view == nil || view.Model != "engy-glm-5.2" {
		t.Fatal(view, err)
	}
	if view, err := source.model(ctx, "engy-kimi-k3"); err != nil || view != nil {
		t.Fatal(view, err)
	}
	estimate, err := source.estimate(ctx, "engy-glm-5.2")
	if err != nil || !estimate.Subject.Charged() || estimate.Estimate.Limit.NanoUsd != 8_000_000_000 {
		t.Fatal(estimate, err)
	}
	if file, err := source.file(ctx, "an-id", true); err != nil || file.OwnName != "mine" {
		t.Fatal(file, err)
	}
	if err := source.act(ctx, tuning.MethodUse, &tuning.Params{Id: "an-id"}); err != nil {
		t.Fatal(err)
	}
	if answer, err := source.send(ctx, &tuning.Params{Id: "an-id", Sha256: "aa"}); err != nil || answer.Refused.SecretClass != "api_key" {
		t.Fatal(answer, err)
	}
	want := []string{
		`tune.models false {"network":"a-network"}`,
		`tune.models false {"network":"a-network"}`,
		`tune.estimate false {"network":"a-network","model":"engy-glm-5.2"}`,
		`tune.file false {"network":"a-network","id":"an-id","with_name":true}`,
		`tune.use true {"network":"a-network","id":"an-id"}`,
		`tune.send true {"network":"a-network","id":"an-id","sha256":"aa"}`,
	}
	if !slices.Equal(daemon.calls, want) {
		t.Fatalf("%q\nwant %q", daemon.calls, want)
	}
	daemon.answers[tuning.MethodEstimate] = `{}`
	if estimate, err := source.estimate(ctx, "engy-glm-5.2"); err == nil {
		t.Fatalf("%+v", estimate)
	}
	daemon.err = &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	var readError *sidecarReadError
	if _, err := source.model(ctx, "engy-glm-5.2"); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable || readError.id != SidecarTuningOldUr {
		t.Fatal(err)
	}
	if err := (&sidecarTuningBackend{sidecarNetworkMember: &sidecarNetworkMember{}}).act(ctx, tuning.MethodStop, &tuning.Params{}); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Fatal(err)
	}
}

// The long poll tells each change once, on one session, and dials another when
// that one ends.
func TestSidecarTuningSourceFollows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		daemon, source := newSidecarTestTuningDaemon()
		ctx, cancel := context.WithCancel(ownerCtx)
		told := []uint64{}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			source.watch(ctx, func(status *tuning.StatusView) { told = append(told, status.Revision) })
		}()
		sidecarViewSettle()
		for range 2 {
			daemon.lock.Lock()
			daemon.moveWithLock()
			daemon.lock.Unlock()
			sidecarViewSettle()
		}
		if daemon.dials != 1 {
			t.Fatalf("%d sessions", daemon.dials)
		}
		daemon.lock.Lock()
		daemon.sessionOk = false
		daemon.moveWithLock()
		daemon.lock.Unlock()
		sidecarViewSettle()
		cancel()
		<-ended
		if !slices.Equal(told, []uint64{0, 1, 2, 3}) || daemon.dials != 2 || len(daemon.calls) != 0 {
			t.Fatalf("told %v over %d sessions, %q", told, daemon.dials, daemon.calls)
		}
	})
}
