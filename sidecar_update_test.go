//go:build !ios_extension && !js

package sdk

// sidecar_update_test.go -- the line that asks for a newer version: from the
// core or the daemon that holds the network's log, for the network the app
// follows, and gone once the version knows the feature.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/sidecar"
)

// A daemon that answers status alone.
type testUpdateDaemon struct {
	sidecarBackend
	paired string
	reply  string
	err    error
	calls  []string
	quiet  bool
}

func (self *testUpdateDaemon) network() string {
	return self.paired
}

func (self *testUpdateDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.calls = append(self.calls, method)
	self.quiet = isSidecarQuiet(ctx)
	if self.err != nil {
		return self.err
	}
	return json.Unmarshal([]byte(self.reply), result)
}

func TestSidecarUpdateFromTheDaemonOfTheFollowedNetwork(t *testing.T) {
	const here, other = "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"
	for _, vector := range []struct {
		name   string
		paired string
		reply  string
		want   bool
	}{
		{"its log holds", here, `{"state":"online","update_required":true,"networks":[{"network_id":"` + other + `"},{"network_id":"` + here + `","update_required":true}]}`, true},
		{"another network's holds", here, `{"state":"online","update_required":true,"networks":[{"network_id":"` + other + `","update_required":true},{"network_id":"` + here + `"}]}`, false},
		{"a network it doesn't list", here, `{"state":"online","update_required":true}`, true},
		{"none holds", here, `{"state":"online","networks":[{"network_id":"` + here + `"}]}`, false},
	} {
		daemon := &testUpdateDaemon{paired: vector.paired, reply: vector.reply}
		source := &sidecarUpdateOwnerSource{owner: &Sidecar{ctx: t.Context(), remote: daemon}}
		if required, err := source.required(t.Context()); err != nil || required != vector.want {
			t.Errorf("%s: %t, %v", vector.name, required, err)
		}
		// nobody asked for it, so it holds no keychain open
		if len(daemon.calls) != 1 || daemon.calls[0] != sidecarControlMethodStatus || !daemon.quiet {
			t.Errorf("%s: it called %v, quiet %t", vector.name, daemon.calls, daemon.quiet)
		}
	}
	if _, err := (&sidecarUpdateOwnerSource{owner: &Sidecar{ctx: t.Context(), remote: &testUpdateDaemon{err: errors.New("gone")}}}).required(t.Context()); err == nil {
		t.Error("a daemon that is gone answered")
	}
	if _, err := (&sidecarUpdateOwnerSource{owner: &Sidecar{ctx: t.Context()}}).required(t.Context()); err == nil {
		t.Error("a Sidecar with no core answered")
	}
}

// The events that may move the answer, and no other, have it read again.
func TestSidecarUpdateHearsTheHoldBeginAndEnd(t *testing.T) {
	heard := 0
	hears := &sidecarUpdateHears{changed: func() { heard += 1 }}
	for _, kind := range []string{string(sidecar.SidecarEventUpgradeRequired), string(sidecar.SidecarEventState), string(sidecar.SidecarEventOnlyDevice), "head_alarm"} {
		hears.SidecarEventReceived(&SidecarEvent{Kind: kind})
	}
	hears.SidecarEventReceived(nil)
	if heard != 2 {
		t.Errorf("%d events had it read again", heard)
	}
}

type testUpdateSource struct {
	answer  bool
	err     error
	changed func()
	subs    int
}

func (self *testUpdateSource) required(ctx context.Context) (bool, error) {
	return self.answer, self.err
}

func (self *testUpdateSource) follow(changed func()) Sub {
	self.changed = changed
	self.subs += 1
	return newSub(func() { self.subs -= 1 })
}

func TestSidecarUpdateShowsUntilTheVersionKnowsTheFeature(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testUpdateSource{answer: true}
		update := newSidecarUpdateViewController(ownerCtx, source, defaultSidecarViewSettings())
		defer update.Close()
		if update.GetSnapshot().UpdateRequired {
			t.Error("a page asks for an update before it knows")
		}
		update.Start()
		synctest.Wait()
		if !update.GetSnapshot().UpdateRequired {
			t.Error("the page doesn't ask for an update")
		}
		source.answer, source.err = false, errors.New("no answer")
		source.changed()
		synctest.Wait()
		if !update.GetSnapshot().UpdateRequired {
			t.Error("a read that failed took the line away")
		}
		source.err = nil
		source.changed()
		synctest.Wait()
		if update.GetSnapshot().UpdateRequired {
			t.Error("the line stays after the update")
		}
		update.Stop()
		synctest.Wait()
		if source.subs != 0 {
			t.Error("a page that isn't shown still listens")
		}
	})
}
