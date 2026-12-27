//go:build !ios_extension && !js

package sdk

import (
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func testLeftOpenHexId(id sidecar.Id) string {
	return strings.ReplaceAll(id.String(), "-", "")
}

// The core's review in the screen's terms: groups by their keys, what each item offers, and no name that is not known.
func TestSidecarLeftOpenAnswerOfTheCore(t *testing.T) {
	deviceId, agentId := sidecar.Id{1}, sidecar.Id{2}
	recommended := 0
	row := func(id string, kind string, what string, state string) *sidecar.ThreadReviewRow {
		return &sidecar.ThreadReviewRow{
			HarnessThreadView: sidecar.HarnessThreadView{Id: id, Kind: kind, What: what, State: state, Title: "T\x1b[31m " + id, WaitsOn: "person", OpenedMs: 5, ActivityMs: 7},
			Revision:          "r" + id,
			From:              sidecar.ThreadReviewFrom{Kind: "run", RunId: "run", AgentId: agentId.String()},
			Device:            testLeftOpenHexId(deviceId),
		}
	}
	live := row("live", "question", "waiting", "open")
	live.Question = &sidecar.HarnessQuestionRequest{Questions: []sidecar.HarnessQuestion{{Question: "Which?", Options: []sidecar.HarnessQuestionOption{{Label: "A"}}, Recommended: &recommended}}}
	private := row("private", "question", "redacted", "open")
	unverified := row("unverified", "work", "unmerged", "open")
	unverified.Unverified = true
	dropped := row("dropped", "work", "stash", "dropped")
	dropped.ClosedMillis, dropped.RestoreUntilMillis, dropped.Evidence = 9, 90, "dropped"
	remote := row("remote", "work", "parked call", "dropped")
	remote.ClosedMillis, remote.Evidence, remote.Unconfirmed = 9, "dropped", true
	review := &sidecar.ThreadReview{Questions: 2, Work: 5, Amber: true, Digest: &sidecar.ThreadDigest{Id: "notice"}, Groups: []sidecar.ThreadReviewGroup{
		{Kind: "waiting", Name: "Waiting on you", Rows: []*sidecar.ThreadReviewRow{live, private}},
		{Kind: "repository", Name: "Program 1 · app", Repository: "app", ProgramId: "p1", Rows: []*sidecar.ThreadReviewRow{
			row("work", "work", "gone unmerged", "gone unmerged"), row("pull", "work", "pull request", "open"), row("change", "work", "change", "open"), row("draft", "work", "editor draft", "open"),
			row("action", "work", "parked call", "open"), row("job", "work", "job result", "open"), row("child", "work", "child branch", "open"), unverified, row("busy", "work", "unmerged", "finishing"),
		}},
		{Kind: "backlog", Name: "1 found from before today", Backlog: "/src", Rows: []*sidecar.ThreadReviewRow{row("old", "work", "stash", "open")}},
		{Kind: "dropped", Name: "Dropped", Rows: []*sidecar.ThreadReviewRow{dropped, remote}},
	}}
	answer := sidecarLeftOpenAnswerOf(review, &sidecarLeftOpenNames{devices: map[string]string{deviceId.String(): "desk"}, agents: map[string]string{agentId.String(): "fix-login"}})
	answer.settle()
	if answer.notice != "notice" || !answer.amber || answer.questionCount != 2 || len(answer.groups) != 4 || answer.finishCount != 3 || answer.droppedCount != 2 {
		t.Fatalf("the answer is %+v", *answer)
	}
	if group := answer.groups[1]; group.Kind != SidecarLeftOpenRepository || group.Repository != "app" || group.ProgramId != "p1" || group.FinishCount != 2 || group.CanDropAll {
		t.Fatalf("a program's repository is %+v", *group)
	}
	if group := answer.groups[2]; !group.CanDropAll || group.backlog != "/src" || group.FinishCount != 0 {
		t.Fatalf("a backlog is %+v", *group)
	}
	for _, test := range []struct {
		key    string
		can    string
		pageId string
	}{
		{"live", "finish recommend", ""},
		{"private", "", SidecarLeftOpenPagePrivacy},
		{"work", "finish drop", ""},
		{"pull", "drop", ""},
		{"change", "drop", ""},
		{"action", "drop", ""},
		{"job", "drop", ""},
		{"child", "finish", ""},
		{"draft", "", SidecarLeftOpenPageEditor},
		{"unverified", "", ""},
		{"busy", "", ""},
		{"old", "finish drop", ""},
		{"dropped", "restore", ""},
		{"remote", "", ""},
	} {
		row := &answer.item(test.key).row
		can := []string{}
		for _, offer := range []struct {
			name string
			is   bool
		}{{"finish", row.CanFinish}, {"recommend", row.CanRecommend}, {"drop", row.CanDrop}, {"restore", row.CanRestore}} {
			if offer.is {
				can = append(can, offer.name)
			}
		}
		if strings.Join(can, " ") != test.can || row.PageId != test.pageId {
			t.Fatalf("%s offers %q and the page %q", test.key, can, row.PageId)
		}
		if row.DeviceId != deviceId.String() || row.DeviceName != "desk" || row.FromName != "fix-login" || strings.ContainsRune(row.Title, '\x1b') || row.Revision != "r"+test.key {
			t.Fatalf("%s is %+v", test.key, *row)
		}
	}
	if row := answer.item("work").row; row.State != SidecarLeftOpenStateGone || row.What != "gone_unmerged" || row.SinceMillis != 7 {
		t.Fatalf("work whose branch went is %+v", row)
	}
	if row := answer.item("dropped").row; row.SinceMillis != 0 || row.ClosedBy != "dropped" || row.DropUnconfirmed {
		t.Fatalf("what was dropped is %+v", row)
	}
	if row := answer.item("remote").row; row.ClosedBy != "dropped" || !row.DropUnconfirmed {
		t.Fatalf("an action that was dropped for another device is %+v", row)
	}
}

// A preview's plan, losses and answers are rows, what cannot come back first. One this build cannot show whole cannot be
// confirmed.
func TestSidecarLeftOpenPreviewOfTheCore(t *testing.T) {
	deviceId := sidecar.Id{1}
	names := &sidecarLeftOpenNames{devices: map[string]string{deviceId.String(): "desk"}}
	texts := func(preview *sidecarLeftOpenPreview) string {
		texts := []string{}
		for _, effect := range preview.effects {
			texts = append(texts, effect.Kind+" "+effect.Text)
		}
		return strings.Join(texts, "\n")
	}

	step := sidecar.ThreadFinishStep{Thread: "t1", Repository: "app", Branch: "one", Target: "main", Remote: "origin", Practice: sidecar.ThreadFinishMerge, Commit: []string{"a file.go"}, Checks: []string{"go test"}, Conflict: true}
	next := step
	next.Thread, next.Branch, next.Commit, next.After, next.Conflict = "t2", "two", nil, "t1", false
	finish, err := sidecarLeftOpenPreviewOf(&sidecar.ThreadPreview{Digest: "d", Title: "Finish work", Plan: &sidecar.ThreadFinishPlan{Items: []sidecar.ThreadFinishStep{step, next}},
		Notes: []sidecar.ThreadNote{{Id: sidecar.ThreadNoteStanding, Text: "app"}}}, names)
	if err != nil || finish.digest != "d" || !finish.canAlways || len(finish.notes) != 0 {
		t.Fatalf("a finish is %+v, %v", finish, err)
	}
	if !strings.HasPrefix(texts(finish), "step one\ncommit_file a file.go\ncheck go test\ncommand git add -- 'a file.go'\n") || strings.Count(texts(finish), "step ") != 2 {
		t.Fatalf("a finish does\n%s", texts(finish))
	}
	if first := finish.effects[0].Step; !first.Conflict || !first.Standing || first.CommitFileCount != 1 {
		t.Fatalf("the first step is %+v", *first)
	}
	for _, effect := range finish.effects[1:] {
		if effect.Step != nil && effect.Step.AfterBranch != "one" {
			t.Fatalf("the second step is %+v", *effect.Step)
		}
	}

	drop, err := sidecarLeftOpenPreviewOf(&sidecar.ThreadPreview{Digest: "d", Title: "A branch", Loss: &sidecar.ThreadDropPreview{Holder: testLeftOpenHexId(deviceId), Repository: "app", Commits: []string{"c1"},
		Files: []sidecar.ThreadDropFile{{Name: "new.go", Size: 3, Change: "untracked"}, {Name: ".env", Size: 5, Change: "ignored"}}},
		Notes: []sidecar.ThreadNote{{Id: sidecar.ThreadNoteArchived, Text: testLeftOpenHexId(deviceId), Count: 30}, {Id: sidecar.ThreadNoteArchiveBytes, Count: 8}}}, names)
	if err != nil || texts(drop) != "loss A branch\nignored_file .env\nfile new.go\ncommit c1" || drop.effects[0].Loss.DeviceName != "desk" {
		t.Fatalf("a drop is\n%s\n%v", texts(drop), err)
	}
	if len(drop.notes) != 1 || drop.notes[0] != (SidecarLeftOpenNote{Id: sidecar.ThreadNoteArchived, Text: "desk", Count: 30}) {
		t.Fatalf("a drop says %+v", drop.notes)
	}

	for what, preview := range map[string]*sidecar.ThreadPreview{
		"words alone":            {Digest: "d", Title: "T", Lines: []string{"Do it"}},
		"a block with no name":   {Title: "T", Blocked: "Open it"},
		"an answer of no option": {Digest: "d", Title: "T", Question: &sidecar.HarnessQuestionRequest{Questions: []sidecar.HarnessQuestion{{Question: "Q"}}}, Answers: []sidecar.HarnessQuestionAnswer{{Choices: []int{1}}}},
	} {
		if shown, err := sidecarLeftOpenPreviewOf(preview, names); !errors.Is(err, errSidecarLeftOpenPreview) {
			t.Fatalf("%s is shown as %+v", what, shown)
		}
	}
	blocked, err := sidecarLeftOpenPreviewOf(&sidecar.ThreadPreview{Digest: "d", Title: "T", Need: "practice", Blocked: "Merge?", BlockedBy: &sidecar.ThreadBlock{Id: sidecar.ThreadBlockedPractice, Text: "main"}}, names)
	if err != nil || blocked.digest != "" || blocked.needId != SidecarLeftOpenNeedPractice || blocked.blockedText != "main" {
		t.Fatalf("a preview that waits is %+v, %v", blocked, err)
	}
	// a device is said by its name, never by its id
	for text, want := range map[string]string{"sam-laptop": "sam-laptop", testLeftOpenHexId(deviceId): "desk", testLeftOpenHexId(sidecar.Id{2}): ""} {
		elsewhere, err := sidecarLeftOpenPreviewOf(&sidecar.ThreadPreview{Title: "T", Blocked: "Restore it there", BlockedBy: &sidecar.ThreadBlock{Id: sidecar.ThreadBlockedOtherDevice, Text: text}}, names)
		if err != nil || elsewhere.blockedId != sidecar.ThreadBlockedOtherDevice || elsewhere.blockedText != want {
			t.Fatalf("a restore that only %q can make is %+v, %v", text, elsewhere, err)
		}
	}
}
