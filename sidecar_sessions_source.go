//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_sessions_source.go -- the sessions screen's reads and acts, over the harness that the bot opened on this
// Sidecar (sidecar_sessions_source_harness.go) or that of ur.io's page Worker (sidecar_sessions_source_page.go). What the
// record and the models wrote is cleaned here, so the controller holds only ids, times and text that can be drawn.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The harness whose sessions are shown.
type sidecarSessionsHarness interface {
	// this device's id, "" when it is not known
	deviceId() string
	agents() []sidecarSessionAgent
	runs(ctx context.Context) (*sidecar.SessionSizes, error)
	search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error)
	plan(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinuePlan, error)
	continueRun(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinued, error)
	// the member's devices, for their names alone
	deviceNames(ctx context.Context) map[string]string
	// see sidecarSessionsSource
	elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error)
	join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error)
}

// See sidecarSessionsSource.
type sidecarSessionsHarnessSource struct {
	// the harness now, or why there is none
	harness func() (sidecarSessionsHarness, error)
	// why none of the member's devices can be opened from here, "" for no such reason; nil where opening one says it
	devicesDeniedBy func() string
	// whether another program, ur daemon, holds the harness; nil for never
	filesElsewhere func() bool
}

func newSidecarSessionsSource(owner *Sidecar, member sidecarViewMember) sidecarSessionsSource {
	return &sidecarSessionsHarnessSource{
		harness:         sidecarSessionsHarnessOf(owner, member),
		devicesDeniedBy: sidecarSessionsDevicesDeniedByOf(owner, member),
		filesElsewhere:  sidecarSessionsFilesElsewhereOf(owner),
	}
}

// The bot has no harness open here, so its sessions cannot be read.
var errSidecarSessionsNoHarness = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarSessionErrorNoHarness}

// A request that names no run, or an answer that says nothing.
var errSidecarSessionsRequest = errors.New("sessions: the request or its answer is malformed")

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) read(ctx context.Context) (*sidecarSessionsRead, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	read := &sidecarSessionsRead{deviceId: harness.deviceId()}
	read.runs, read.runsErr = sidecarSessionRunsOf(harness.runs(ctx))
	// after the runs, so an agent that started meanwhile is among them
	read.agents = harness.agents()
	read.deviceNames = harness.deviceNames(ctx)
	read.joinDeniedBy = self.joinDeniedBy(read)
	return read, nil
}

// Why no session that another device runs can be joined from here, as the member's list of devices says it. It is asked
// for only where there is such a session. A list that can't be read says nothing: joining answers for itself then.
func (self *sidecarSessionsHarnessSource) joinDeniedBy(read *sidecarSessionsRead) string {
	heldElsewhere := slices.ContainsFunc(read.runs, func(run sidecarSessionRun) bool {
		return run.claimKnown && run.holder != "" && run.holder != sidecarSessionHolderDevice+read.deviceId
	})
	if !heldElsewhere || self.devicesDeniedBy == nil {
		return ""
	}
	return self.devicesDeniedBy()
}

// See sidecarSessionsSource. ur daemon opens none of them: the core keeps a joined session's files open for its whole
// process, and any program of this computer's user may call ur (COMPUTE §7.10, decided 2026-12-23).
func (self *sidecarSessionsHarnessSource) joinedFilesElsewhere() bool {
	return self.filesElsewhere != nil && self.filesElsewhere()
}

func sidecarSessionRunsOf(sizes *sidecar.SessionSizes, err error) ([]sidecarSessionRun, error) {
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	if sizes == nil {
		return nil, errSidecarSessionsRequest
	}
	runs := make([]sidecarSessionRun, 0, len(sizes.Runs))
	for _, size := range sizes.Runs {
		if run, ok := sidecarSessionRunOf(size); ok && !sidecarSessionRunGone(size) {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// Whether nothing is left of a run's messages: what stands is that there were some. It has no name to show, and nothing
// to open or to go on with.
func sidecarSessionRunGone(size *sidecar.SessionRunSize) bool {
	return 0 < size.ErasedCount && size.NodeCount+size.BlobCount <= size.ErasedCount
}

// One run; false for one with no id. Who holds it is known only as the record's one verified claim says: anything else
// it might say is not known, never free.
func sidecarSessionRunOf(size *sidecar.SessionRunSize) (sidecarSessionRun, bool) {
	if size == nil || size.RunId == (sidecar.Id{}) {
		return sidecarSessionRun{}, false
	}
	run := sidecarSessionRun{
		runId: size.RunId.String(),
		label: sidecarSessionLine(size.AgentLabel),
		// 0 is a run the record does not list
		lastMillis: max(size.LastMillis, 1),
	}
	if size.WriterSidecarId != (sidecar.Id{}) {
		run.deviceId = size.WriterSidecarId.String()
	}
	run.helper = size.HelperOfRunId != nil
	run.notChecked = 0 < size.UncheckedCount
	if before := size.ContinuesRunId; before != nil && *before != (sidecar.Id{}) {
		run.continuesRunId = before.String()
	}
	if size.ClaimKnown && sidecarSessionClaimsValid([]*sidecar.SessionRunSize{size}) {
		run.claimKnown = true
		if 0 < len(size.ClaimedBy) {
			run.holder = size.ClaimedBy[0]
		}
	}
	return run, true
}

// A malformed or ambiguous claim must never be interpreted as free, or
// as a route to a device suggested by untrusted display text.
func sidecarSessionClaimsValid(rows []*sidecar.SessionRunSize) bool {
	for _, row := range rows {
		if row == nil {
			return false
		}
		if len(row.ClaimedBy) == 0 {
			continue
		}
		if !row.ClaimKnown || len(row.ClaimedBy) != 1 {
			return false
		}
		device, found := strings.CutPrefix(row.ClaimedBy[0], "device:")
		id, err := sidecar.ParseId(device)
		if !found || err != nil || id == (sidecar.Id{}) || id.String() != device {
			return false
		}
	}
	return true
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) agents(ctx context.Context) ([]sidecarSessionAgent, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return harness.agents(), nil
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) search(ctx context.Context, query string) (*sidecarSessionsFound, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	result, err := harness.search(ctx, query)
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	return sidecarSessionsFoundOf(result), nil
}

// The member's own search in this process, which proves the member and what they may read.
func sidecarSessionsSearch(ctx context.Context, core *sidecar.Sidecar, harness *sidecar.Harness, networkId sidecar.Id, memberId sidecar.Id,
	query string) (*sidecar.SessionSearchResult, error) {
	answer, err := core.SearchSessionsForMember(ctx, networkId, memberId, harness, query)
	if err != nil {
		return nil, err
	}
	result := &sidecar.SessionSearchResult{}
	if err := json.Unmarshal([]byte(answer), result); err != nil {
		return nil, err
	}
	return result, nil
}

func sidecarSessionsFoundOf(result *sidecar.SessionSearchResult) *sidecarSessionsFound {
	found := &sidecarSessionsFound{}
	for _, size := range result.Runs {
		run, ok := sidecarSessionRunOf(size)
		if !ok {
			// a result that cannot be read whole is not said to be complete
			found.partial = true
			continue
		}
		match := sidecarSessionMatch{run: run}
		for _, path := range size.FilePaths {
			if !sidecarSessionFilePath(path, size.AgentId != nil) {
				continue
			}
			file := SidecarSessionFile{Path: path}
			if size.AgentId != nil && !strings.HasPrefix(path, "ur://") {
				file.AgentId = size.AgentId.String()
			}
			match.files = append(match.files, file)
		}
		found.matches = append(found.matches, match)
	}
	if incomplete := result.Incomplete; incomplete != nil {
		found.unavailable = incomplete.HistoryUnavailable
		found.partial = found.partial || incomplete.StoppedEarly || 0 < len(incomplete.NotSearched) || 0 < len(incomplete.PartiallySearched)
	}
	return found
}

func sidecarSessionSpecOf(start sidecarSessionStart, model string) (*sidecar.SessionContinueSpec, error) {
	id, err := sidecar.ParseId(start.runId)
	if err != nil || id == (sidecar.Id{}) {
		return nil, errSidecarSessionsRequest
	}
	if start.nodeId != "" {
		return &sidecar.SessionContinueSpec{RunId: id, Act: sidecar.SessionContinueActFork, At: start.nodeId, Model: model}, nil
	}
	return &sidecar.SessionContinueSpec{RunId: id, Act: sidecar.SessionContinueActContinue, Model: model}, nil
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) plan(ctx context.Context, start sidecarSessionStart, model string) (*sidecarSessionPlan, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	spec, err := sidecarSessionSpecOf(start, model)
	if err != nil {
		return nil, err
	}
	plan, err := harness.plan(ctx, spec)
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	planned := &sidecarSessionPlan{
		runId:        plan.RunId.String(),
		model:        sidecarSessionLine(plan.Model),
		oldModel:     sidecarSessionLine(plan.PreviousModel),
		oldModelHere: plan.PreviousModelHere,
		tainted:      plan.Tainted,
		private:      plan.Private,
		limitedUse:   plan.LimitedUse,
		cut:          plan.Cut || 0 < plan.PrunedPartCount,
		live:         plan.Live,
		liveUnknown:  plan.LiveUnknown != "",
	}
	if plan.WriterSidecarId != (sidecar.Id{}) {
		planned.deviceId = plan.WriterSidecarId.String()
	}
	return planned, nil
}

// See sidecarSessionsSource. The person confirmed the plan shown for this start and model; the core refuses a run that
// went live since.
func (self *sidecarSessionsHarnessSource) continueRun(ctx context.Context, start sidecarSessionStart, model string) (string, error) {
	harness, err := self.harness()
	if err != nil {
		return "", err
	}
	spec, err := sidecarSessionSpecOf(start, model)
	if err != nil {
		return "", err
	}
	continued, err := harness.continueRun(ctx, spec)
	if err != nil {
		return "", sidecarSessionErrorOf(err)
	}
	if continued.AgentId == (sidecar.Id{}) {
		return "", nil
	}
	return continued.AgentId.String(), nil
}

// See sidecarSessionsSource. A harness that does not answer lists nothing, and is no error.
func (self *sidecarSessionsHarnessSource) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return harness.elsewhere(ctx)
}

// See sidecarSessionsSource.
func (self *sidecarSessionsHarnessSource) join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return harness.join(ctx, harnessId, runId, receive)
}

// The refusals the screen has words for.
func sidecarSessionErrorOf(err error) error {
	if refused := (*sidecar.SessionUncheckedError)(nil); errors.As(err, &refused) {
		notChecked := &sidecarSessionNotCheckedError{deviceId: refused.WriterSidecarId.String()}
		if last := refused.Last; last != nil {
			notChecked.last = &SidecarSessionChecked{
				TimeMillis: last.TimeMillis,
				start:      sidecarSessionStart{runId: last.RunId.String(), nodeId: last.NodeId.String()},
			}
		}
		return notChecked
	}
	id := ""
	switch {
	case errors.Is(err, sidecar.ErrSessionContinueLive):
		id = SidecarSessionErrorLive
	case errors.Is(err, sidecar.ErrSessionContinueUnheld):
		id = SidecarSessionErrorNotHeld
	case errors.Is(err, sidecar.ErrSessionContinueRefused):
		id = SidecarSessionErrorContext
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	default:
		return err
	}
	return &sidecarReadError{id: id}
}

// The agents that waiting are of, before those that are open.
func sidecarSessionWaitingAgents(waiting []*sidecar.HarnessWaitingRun) []sidecarSessionAgent {
	agents := []sidecarSessionAgent{}
	for _, run := range waiting {
		agents = append(agents, sidecarSessionAgent{agentId: run.Agent, name: sidecarSessionLine(run.Name), runId: run.Run, helper: run.Session != "", waits: true})
	}
	return agents
}

// Text on one line, without what draws nothing or turns the text around it.
func sidecarSessionLine(text string) string {
	return strings.TrimSpace(sidecar.HarnessSanitizeLine(strings.ReplaceAll(text, "\n", " ")))
}

// The sessions that the harnesses say are open there. An enclave is no device that is known here, so its own name, as a
// call to it takes it, stands for one.
func sidecarSessionsElsewhereOf(answer *sidecarHarnessesAnswer) []sidecarSessionElsewhere {
	open := []sidecarSessionElsewhere{}
	for _, harness := range answer.rows {
		deviceId, _ := strings.CutPrefix(harness.Key, sidecarSessionHolderDevice)
		for _, agent := range harness.Agents.values {
			if agent.RunId == "" || agent.Status == SidecarHarnessAgentOffline {
				continue
			}
			open = append(open, sidecarSessionElsewhere{
				harnessId:   harness.Key,
				harnessName: harness.Name,
				deviceId:    deviceId,
				agentId:     agent.AgentId,
				name:        agent.Name,
				runId:       agent.RunId,
			})
		}
	}
	return open
}
