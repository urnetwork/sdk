//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// Verify the SDK sends only validated schedule drafts and their exact daemon review IDs.
package sdk

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// T18's draft covers a calendar window, the person-selected runner,
// ordinary scope, the per-run and monthly ceilings and both offline rules.
func testProgramsScheduleDraft(runner sidecar.Id) string {
	return `{"trigger":"daily 07:00 due 07:30","zone":"America/Chicago","runner":"` + runner.String() + `","runner_name":"studio","catch_up_minutes":360,"pause_limit_minutes":1440,"tools":["mail.send"],"scope":{"mail_recipients":["a@example.test"],"mail_domains":[],"calendars":[],"connections":[],"fetch_hosts":[]},"run_budget_nano_usd":2000000,"month_budget_nano_usd":50000000}`
}

// Inspect the wire at the in-process daemon double. The app confirms
// only the review handle, never a second draft, approval id or action.
func TestProgramsScheduleOverDaemon(t *testing.T) {
	program, runner, schedule, approval, entry := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon := newTestingListenersDaemon(nil)
	calls := []string{}
	pending := true
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		if !confirmed {
			return nil, sidecar.ErrProgramPersonAct
		}
		calls = append(calls, name)
		strict := func(out any) error { return jsonv2.Unmarshal(params, out, jsonv2.RejectUnknownMembers(true)) }
		switch name {
		case "program.schedule.review":
			var p sidecar.DaemonProgramScheduleReviewParams
			if err := strict(&p); err != nil {
				return nil, err
			}
			d := p.Schedule
			if p.Program != program.String() || d == nil || d.Runner != runner.String() || d.Trigger != "daily 07:00 due 07:30" || d.Zone != "America/Chicago" ||
				d.CatchUpMinutes == nil || *d.CatchUpMinutes != 360 || d.PauseLimitMinutes == nil || *d.PauseLimitMinutes != 1440 ||
				d.RunBudgetNanoUsd != 2_000_000 || d.MonthBudgetNanoUsd != 50_000_000 || d.Scope == nil ||
				!slices.Equal(d.Scope.MailRecipients, []string{"a@example.test"}) || !slices.Equal(d.Tools, []string{"mail.send"}) {
				return nil, errors.New("draft lost the selected scope or runner")
			}
			return &sidecar.ProgramPageScheduleReview{ReviewId: "synthetic-review", Approval: &sidecar.ProgramStandingApproval{
				Schedule: sidecar.ProgramStandingSchedule{ProgramId: program, ScheduleId: schedule, RunnerSidecarId: runner, Trigger: d.Trigger},
				Agents:   []*sidecar.ProgramStandingAgent{{Name: "helper", Model: "example", Label: "none", DisclosureId: "provider", DisclosureVersion: 2}},
			}}, nil
		case "program.schedule":
			var p sidecar.DaemonProgramScheduleParams
			if err := strict(&p); err != nil {
				return nil, err
			}
			if p.Review != "synthetic-review" {
				return nil, sidecar.ErrProgramPageScheduleReviewExpired
			}
			if pending {
				pending = false
				return &sidecar.ProgramPageScheduleFiled{State: "pending", ApprovalId: &approval}, nil
			}
			return &sidecar.ProgramPageScheduleFiled{State: "filed", ScheduleId: &schedule, ScheduleEntryId: &entry}, nil
		case "program.unschedule":
			var p sidecar.DaemonProgramUnscheduleParams
			if err := strict(&p); err != nil {
				return nil, err
			}
			if p.Program != program.String() {
				return nil, sidecar.ErrProgramNotFound
			}
			return &sidecar.ProgramUnscheduleResult{ScheduleId: schedule, ScheduleEntryId: sidecar.NewId()}, nil
		}
		return nil, errors.New("unknown daemon operation")
	}
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	raw, err := programs.ReviewSchedule(program.String(), testProgramsScheduleDraft(runner))
	if err != nil {
		t.Fatal(err)
	}
	var sheet sidecar.ProgramPageScheduleReview
	if err := json.Unmarshal([]byte(raw), &sheet); err != nil || sheet.Approval == nil || sheet.Approval.Schedule.ScheduleId != schedule ||
		len(sheet.Approval.Agents) != 1 || sheet.Approval.Agents[0].DisclosureVersion != 2 {
		t.Fatalf("review = %s, %v", raw, err)
	}
	for _, state := range []string{"pending", "filed"} {
		raw, err := programs.Schedule(sheet.ReviewId)
		if err != nil {
			t.Fatal(err)
		}
		var result sidecar.ProgramPageScheduleFiled
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.State != state || state == "pending" && (result.ApprovalId == nil || *result.ApprovalId != approval || result.ScheduleId != nil) ||
			state == "filed" && (result.ScheduleId == nil || *result.ScheduleId != schedule || result.ScheduleEntryId == nil || *result.ScheduleEntryId != entry) {
			t.Fatalf("confirmation = %s, %v", raw, err)
		}
	}
	if err := programs.Unschedule(program.String()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"program.schedule.review", "program.schedule", "program.schedule", "program.unschedule"}) {
		t.Fatalf("calls = %v", calls)
	}
}

// No backend is consulted for malformed, duplicate, forged or incomplete
// drafts. The valid draft still needs a live Core supplied by its app.
func TestProgramsScheduleDraftChecks(t *testing.T) {
	program := sidecar.NewId().String()
	draft := testProgramsScheduleDraft(sidecar.NewId())
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context()})
	for _, bad := range []string{"", "null", "{}", draft + " {}",
		draft[:len(draft)-1] + `,"approval_id":"invented"}`,
		draft[:len(draft)-1] + `,"run_budget_nano_usd":1}`,
		draft[:len(draft)-1] + `,"RUNNER":"other"}`} {
		if _, err := programs.ReviewSchedule(program, bad); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatalf("invalid draft returned %v", err)
		}
	}
	if _, err := programs.ReviewSchedule(program, draft); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatalf("no core returned %v", err)
	}
	if _, err := programs.Schedule(""); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatalf("missing review returned %v", err)
	}
	if err := programs.Unschedule(""); err == nil {
		t.Fatal("unschedule accepted an empty program")
	}
}

// Check both paired paths through the selected backend. A paired request
// cannot opt into waiting even if the daemon supports a later protocol.
func TestProgramsScheduleDeviceFields(t *testing.T) {
	id, runner := sidecar.NewId().String(), sidecar.NewId()
	daemon := newTestingListenersDaemon(nil)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	raw, calls := "", 0
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		return json.RawMessage(raw), nil
	}
	draft := testProgramsScheduleDraft(runner)
	if result, err := programs.ReviewSchedule(id, `{"cheapest_by":true,`+draft[1:]); err == nil || result != "" || calls != 0 {
		t.Fatal("positive choice reached a paired peer")
	}
	for _, bad := range []string{
		`{"delivery_reviewer":null}`,
		`{"delivery_reviewer":{"choice":"none"}}`,
		`{"timing_offer":{"window_seconds":1800,"saving_nano_usd":12}}`,
		`{"approval":{"schedule":{"cheapest_by":true}}}`,
		`{"schedule":{"saved_by_waiting_nano_usd":1}}`,
	} {
		raw = bad
		if result, err := programs.Show(id); err == nil || result != "" {
			t.Fatal("paired program page", bad)
		}
		if result, err := programs.ReviewSchedule(id, draft); err == nil || result != "" {
			t.Fatal("paired schedule review", bad)
		}
	}
	if calls != 10 {
		t.Fatal("paired fixture did not reach both readers", calls)
	}
	raw = `{"approval":{"agents":[{"name":"writer","reviewer":{"choice":"none"}}]}}`
	if result, err := programs.ReviewSchedule(id, draft); err != nil || result != raw {
		t.Fatal("ordinary reply changed", result, err)
	}
	if result, err := sidecarProgramsPairedResult(json.RawMessage(`{"schedule":{"saved_by_waiting_nano_usd":1},"schedule":{}}`)); err == nil || result != "" {
		t.Fatal("ambiguous paired projection")
	}
}
