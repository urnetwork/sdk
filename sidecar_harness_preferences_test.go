//go:build !ios_extension && !js

// Settings can be used before a bot screen opens. No foreground host
// may be created or displaced by any of these calls.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An in-memory transport. Pairing, sockets, providers and credentials are not needed.
// It stands here because this file alone of those that use it is also built for phones.
type tool1ControlProbe struct {
	invoke func(ctx context.Context, method string, params any, confirmed bool, result any) error
	stop   func()
	closed sync.Once
}

func (self *tool1ControlProbe) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.invoke(ctx, method, params, confirmed, result)
}

func (self *tool1ControlProbe) close() {
	self.closed.Do(func() {
		if self.stop != nil {
			self.stop()
		}
	})
}

// A settings editor shares the original lifetime and vault. Confirming
// one preference can never submit another field or launch work.
func TestSidecarHarnessPreferences(t *testing.T) {
	vault := sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		"harness.instructions.show": &sidecar.HarnessInstructions{Text: "brief", VaultId: vault, MaxByteCount: 8192},
		"harness.instructions.set":  map[string]bool{},
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core := &Sidecar{ctx: ctx, remote: daemon}
	view := core.HarnessPreferences()
	if view == nil || core.HarnessPreferences() != view || core.foregroundHarness != nil {
		t.Fatal("opening settings created a foreground host or changed the view")
	}
	raw, err := view.Instructions()
	var settings sidecar.HarnessInstructions
	if err != nil || json.Unmarshal([]byte(raw), &settings) != nil || settings.VaultId != vault || settings.Text != "brief" {
		t.Fatalf("settings %s, %v", raw, err)
	}
	active := &SidecarHarness{}
	core.foregroundHarness = active
	const deadline = `{"default_minutes":60,"proposal_cap_minutes":240,"notify_first_pass":true}`
	const parallel = `{"hedge":"auto","when_busy":"auto"}`
	if !errors.Is(view.SetInstructions(vault.String(), "brief", "concise", false), sidecar.ErrHarnessPersonOnly) ||
		!errors.Is(view.SetDeadlineDefaults(vault.String(), deadline, deadline, false), sidecar.ErrHarnessPersonOnly) ||
		!errors.Is(view.SetParallelDefaults(vault.String(), parallel, parallel, false), sidecar.ErrHarnessPersonOnly) {
		t.Fatal("unconfirmed edit reached the daemon")
	}
	if err := view.SetInstructions(vault.String(), "brief", "concise", true); err != nil {
		t.Fatal(err)
	}
	if err := view.SetDeadlineDefaults(vault.String(), deadline, `{"default_minutes":45,"proposal_cap_minutes":180,"notify_first_pass":false}`, true); err != nil {
		t.Fatal(err)
	}
	if err := view.SetParallelDefaults(vault.String(), parallel, `{"hedge":"off","when_busy":"queue"}`, true); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 4 || calls[0].confirmed || core.foregroundHarness != active {
		t.Fatal("unexpected host changes or settings calls")
	}
	for i, call := range calls[1:] {
		var change sidecar.HarnessInstructionsSetParams
		if !call.confirmed || call.method != sidecar.HarnessDaemonMethodInstructionsSet ||
			json.Unmarshal(call.params, &change) != nil || change.VaultId != vault || change.Network != "the paired network" ||
			(change.Text != nil) != (i == 0) || (change.Deadline != nil) != (i == 1) || (change.Parallel != nil) != (i == 2) {
			t.Fatalf("unscoped edit %d", i)
		}
	}
	cancel()
	if _, err := view.Instructions(); !errors.Is(err, context.Canceled) || !errors.Is(view.SetInstructions(vault.String(), "brief", "stale", true), context.Canceled) {
		t.Fatal("editor remained live after account close")
	}
}

// A paired daemon holds a confirmed edit for as long as the network's config
// moves on under it. The app's other calls go on meanwhile (HIMP-8).
func TestSidecarHarnessPreferencesLeaveTheSharedSession(t *testing.T) {
	const deadline = `{"default_minutes":60,"proposal_cap_minutes":240,"notify_first_pass":true}`
	const parallel = `{"hedge":"auto","when_busy":"auto"}`
	vault, network := sidecar.NewId(), newId([16]byte(sidecar.NewId()))
	held, release := make(chan struct{}), make(chan struct{})
	remote := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		return &tool1ControlProbe{invoke: func(ctx context.Context, method string, _ any, confirmed bool, result any) error {
			switch method {
			case sidecar.HarnessDaemonMethodInstructionsSet, sidecarControlMethodApprovalsMode:
				if !confirmed {
					return errors.New("the edit was not confirmed")
				}
				select {
				case held <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				return nil
			case sidecar.HarnessDaemonMethodInstructionsShow:
				raw, err := json.Marshal(&sidecar.HarnessInstructions{Text: "brief", VaultId: vault, MaxByteCount: 8192})
				if err != nil {
					return err
				}
				return json.Unmarshal(raw, result)
			}
			return errors.New("unexpected control method " + method)
		}}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer remote.close()
	testHarnessPreferencesPair(remote, network)
	core := &Sidecar{ctx: t.Context(), remote: remote}
	view := core.HarnessPreferences()
	edits := map[string]func() error{
		"the instructions":  func() error { return view.SetInstructions(vault.String(), "brief", "concise", true) },
		"the deadlines":     func() error { return view.SetDeadlineDefaults(vault.String(), deadline, deadline, true) },
		"the parallel work": func() error { return view.SetParallelDefaults(vault.String(), parallel, parallel, true) },
		"the mode":          func() error { return core.AutoApprovals().SetSettings(`{"mode":"ask"}`) },
	}
	for name, edit := range edits {
		saved := make(chan error, 1)
		go func() { saved <- edit() }()
		select {
		case <-held:
		case err := <-saved:
			t.Fatalf("%s: the daemon did not hold the edit: %v", name, err)
		}
		// answered while the edit waits: on one session it would wait for the edit to end
		if !remote.callLock.TryLock() {
			t.Fatalf("%s: the waiting edit holds the app's shared session", name)
		}
		remote.callLock.Unlock()
		if _, err := view.Instructions(); err != nil {
			t.Errorf("%s: a read while the edit waits: %v", name, err)
		}
		release <- struct{}{}
		if err := <-saved; err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Pairs remote with network, as an app is before its person can choose the mode of the automatic approvals: that lies in
// the network's vault, and its save names the network.
func testHarnessPreferencesPair(remote *sidecarRemoteBackend, network *Id) {
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	remote.networkId = network
}

// Of an app that is paired with no network yet the mode of the automatic approvals alone isn't sent: the daemon would
// save it for the network it serves, which can be another person's. An edit that names its vault goes on, and so does the
// mode once a network is paired.
func TestSidecarHarnessPreferencesSaveUnpaired(t *testing.T) {
	const mode = `{"mode":"ask"}`
	sent, modes := []string{}, []*sidecarControlApprovalsModeParams{}
	remote := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		return &tool1ControlProbe{invoke: func(_ context.Context, method string, params any, _ bool, _ any) error {
			sent = append(sent, method)
			if params, ok := params.(*sidecarControlApprovalsModeParams); ok {
				modes = append(modes, params)
			}
			return nil
		}}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer remote.close()
	core := &Sidecar{ctx: t.Context(), remote: remote}
	if err := core.AutoApprovals().SetSettings(mode); !errors.Is(err, errSidecarAutoApprovalsUnpaired) || len(sent) != 0 {
		t.Fatalf("the mode without a network: %v, sent %v", err, sent)
	}
	if err := core.HarnessPreferences().SetInstructions(sidecar.NewId().String(), "brief", "concise", true); err != nil {
		t.Fatalf("the instructions without a network: %v", err)
	}
	network := newId([16]byte(sidecar.NewId()))
	testHarnessPreferencesPair(remote, network)
	if err := core.AutoApprovals().SetSettings(mode); err != nil {
		t.Fatalf("the mode of a paired network: %v", err)
	}
	if !slices.Equal(sent, []string{sidecar.HarnessDaemonMethodInstructionsSet, sidecarControlMethodApprovalsMode}) ||
		len(modes) != 1 || modes[0].Network != network.String() || modes[0].Mode != "ask" {
		t.Fatalf("sent %v, modes %+v", sent, modes)
	}
}

// A daemon that ends in the middle of a person's save reads offline, as it does for every other call, its refusal is its
// own words, and one that answers nothing ends the save at the wait it may take and one call's bound.
func TestSidecarHarnessPreferencesSaveEnds(t *testing.T) {
	refusal := &sidecarControlError{Code: -32000, Message: "a synthetic refusal"}
	cut := errors.New("synthetic: the session ended")
	for _, row := range []struct {
		answer  error
		offline bool
	}{{answer: cut, offline: true}, {answer: refusal}} {
		bounds := []time.Duration{}
		remote := newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
			return &tool1ControlProbe{invoke: func(ctx context.Context, method string, _ any, confirmed bool, result any) error {
				end, bounded := ctx.Deadline()
				if !bounded {
					t.Errorf("%s has no bound", method)
				}
				bounds = append(bounds, time.Until(end))
				return row.answer
			}}, nil
		}, defaultSidecarRemoteSettings(), nil, nil)
		defer remote.close()
		testHarnessPreferencesPair(remote, newId([16]byte(sidecar.NewId())))
		core := &Sidecar{ctx: t.Context(), remote: remote}
		longest := sidecar.DefaultModelsKeySettings().ConfigWriteMovedTimeout + defaultSidecarRemoteSettings().CallTimeout
		for _, err := range []error{
			core.HarnessPreferences().SetInstructions(sidecar.NewId().String(), "brief", "concise", true),
			core.AutoApprovals().SetSettings(`{"mode":"ask"}`),
		} {
			if !errors.Is(err, row.answer) || errors.Is(err, errSidecarRemoteOffline) != row.offline {
				t.Errorf("a save that ends with %v: %v", row.answer, err)
			}
		}
		if len(bounds) != 2 || slices.Max(bounds) > longest || slices.Min(bounds) <= sidecar.DefaultModelsKeySettings().ConfigWriteMovedTimeout {
			t.Errorf("the saves are bounded by %v, not %s", bounds, longest)
		}
	}
}

// A save that the app's own Close ends, in the middle of its call or before it, says that the sidecar is closed, as the
// shared session's calls do, and not that no daemon answers.
func TestSidecarHarnessPreferencesSaveAcrossClose(t *testing.T) {
	calls := 0
	var remote *sidecarRemoteBackend
	remote = newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
		return &tool1ControlProbe{invoke: func(context.Context, string, any, bool, any) error {
			calls += 1
			remote.close()
			return errors.New("synthetic: the session ended")
		}}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer remote.close()
	testHarnessPreferencesPair(remote, newId([16]byte(sidecar.NewId())))
	core := &Sidecar{ctx: t.Context(), remote: remote}
	for _, when := range []string{"in the middle of the save", "before the save"} {
		err := core.AutoApprovals().SetSettings(`{"mode":"ask"}`)
		if !errors.Is(err, errSidecarRemoteClosed) || errors.Is(err, errSidecarRemoteOffline) {
			t.Errorf("closed %s: %v", when, err)
		}
	}
	if calls != 1 {
		t.Errorf("%d saves reached the daemon, one after the close", calls)
	}
}

// The settings-only memory calls preserve the selected network, version
// and personal confirmation, including a rebind during the read.
func TestSidecarHarnessPreferencesMemory(t *testing.T) {
	daemon := &harnessMemoryDaemon{t: t, selected: "fixture", vault: sidecar.NewId()}
	core := &Sidecar{ctx: t.Context(), remote: daemon}
	view := core.HarnessPreferences()
	raw, err := view.Memory()
	var memory sidecar.HarnessMemory
	if err != nil || json.Unmarshal([]byte(raw), &memory) != nil || memory.Vault != daemon.vault || memory.Version != 3 {
		t.Fatalf("memory %s, %v", raw, err)
	}
	edit, err := json.Marshal(sidecar.HarnessMemoryEdit{Vault: memory.Vault, Version: memory.Version, RemoveAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.EditMemory(string(edit), false); !errors.Is(err, sidecar.ErrHarnessPersonOnly) || daemon.calls != 1 {
		t.Fatal("unconfirmed memory write")
	}
	if _, err := view.EditMemory(string(edit), true); err != nil || daemon.calls != 2 || core.foregroundHarness != nil {
		t.Fatal("memory write changed the foreground host")
	}
	daemon.rebind = true
	if raw, err := view.Memory(); !errors.Is(err, errSidecarHarnessSearchNetworkChanged) || raw != "" {
		t.Fatal("previous network's memory crossed the account change")
	}
}

// The default and named exception preserve distinct disclosure rules.
// Neither reading nor changing settings may start an agent or attach a host.
func TestSidecarHarnessPreferencesMentors(t *testing.T) {
	daemon := &testHarnessMentorDaemon{t: t, selected: "member"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core := &Sidecar{ctx: ctx, remote: daemon}
	view := core.HarnessPreferences()
	raw, err := view.Mentors()
	var settings sidecar.HarnessMentors
	if err != nil || json.Unmarshal([]byte(raw), &settings) != nil || settings.Default != "reviewer" || settings.Agents["lead"] != "none" {
		t.Fatalf("mentor settings %s, %v", raw, err)
	}
	if !errors.Is(view.SetMentor("", "reviewer", true, true), errSidecarHarnessRequest) ||
		!errors.Is(view.SetMentor("", "reviewer", false, false), sidecar.ErrHarnessPersonOnly) || len(daemon.edits) != 0 {
		t.Fatal("unconfirmed or cross-label default reached the backend")
	}
	if err := view.SetMentor("", "none", false, true); err != nil {
		t.Fatal(err)
	}
	if err := view.SetMentor("lead", "reviewer", true, true); err != nil {
		t.Fatal(err)
	}
	if len(daemon.edits) != 2 || core.foregroundHarness != nil {
		t.Fatal("the settings write changed the foreground host or repeated an edit")
	}
	member, agent := daemon.edits[0], daemon.edits[1]
	if member.Agent != "" || member.Model != "none" || member.AcknowledgeLabel || agent.Agent != "lead" ||
		agent.Model != "reviewer" || !agent.AcknowledgeLabel {
		t.Fatal("mentor choice and its disclosure scope changed")
	}
	daemon.change = true
	if raw, err := view.Mentors(); !errors.Is(err, errSidecarHarnessSearchNetworkChanged) || raw != "" {
		t.Fatal("mentor settings crossed a network change")
	}
	cancel()
	if !errors.Is(view.SetMentor("", "none", false, true), context.Canceled) || len(daemon.edits) != 2 {
		t.Fatal("closed member accepted a mentor edit")
	}
}
