//go:build !ios_extension && !js

package sdk

// sidecar_left_open_source.go -- what is left open, from the threads of this device's harness or of its daemon
// (SidecarThreads).

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/sidecar"
)

// See sidecarLeftOpenSource.
type sidecarLeftOpenThreadsSource struct {
	owner *Sidecar

	stateLock sync.Mutex
	// the review the threads told of last, until it is taken: a change is not read twice
	told string
}

// What is left open for the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenLeftOpenViewController(api *Api) *SidecarLeftOpenViewController {
	return newSidecarLeftOpenViewController(self.ctx, &sidecarLeftOpenThreadsSource{owner: self}, newSidecarViewMember(self, api), defaultSidecarLeftOpenSettings())
}

type sidecarLeftOpenHears struct {
	source  *sidecarLeftOpenThreadsSource
	changed func()
}

// See SidecarThreadsListener. An empty review is one that could not be read: the next read says why.
func (self *sidecarLeftOpenHears) OnChange(reviewJson string) {
	self.source.tell(reviewJson)
	self.changed()
}

func (self *sidecarLeftOpenThreadsSource) tell(reviewJson string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.told = reviewJson
}

func (self *sidecarLeftOpenThreadsSource) takeTold() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	told := self.told
	self.told = ""
	return told
}

// See sidecarLeftOpenSource.
func (self *sidecarLeftOpenThreadsSource) watch(changed func()) Sub {
	self.takeTold()
	threads := self.owner.Threads()
	if threads == nil {
		// there is nothing to wait for: the read says so
		changed()
		return newSub(func() {})
	}
	return threads.AddListener(&sidecarLeftOpenHears{source: self, changed: changed})
}

// See sidecarLeftOpenSource.
func (self *sidecarLeftOpenThreadsSource) read(ctx context.Context) (*sidecarLeftOpenAnswer, error) {
	reviewJson := self.takeTold()
	if reviewJson == "" {
		threads := self.owner.Threads()
		if threads == nil {
			return nil, &sidecarReadError{state: SidecarReadUnavailable}
		}
		var err error
		if reviewJson, err = threads.List(); err != nil {
			return nil, sidecarLeftOpenReadError(err)
		}
	}
	review := &sidecar.ThreadReview{}
	if err := json.Unmarshal([]byte(reviewJson), review); err != nil {
		return nil, err
	}
	names := &sidecarLeftOpenNames{devices: sidecarDeviceNames(ctx, self.owner), agents: map[string]string{}}
	if harness := self.owner.botHarness(); harness != nil {
		for _, agent := range harness.agentStates() {
			names.agents[agent.Agent] = sidecarSessionLine(agent.Name)
		}
	}
	return sidecarLeftOpenAnswerOf(review, names), nil
}

func sidecarLeftOpenReadError(err error) error {
	switch {
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	case errors.Is(err, sidecar.ErrThreadReviewChanged), errors.Is(err, sidecar.ErrThreadNotFound):
		return &sidecarReadError{id: "changed"}
	case errors.Is(err, sidecar.ErrThreadNeedsOwner):
		return &sidecarReadError{id: "elsewhere"}
	case errors.Is(err, sidecar.ErrThreadNoSession):
		return &sidecarReadError{id: "no_session"}
	}
	return err
}

// The names of the person's devices and of the agents open here, by their ids.
type sidecarLeftOpenNames struct {
	devices map[string]string
	agents  map[string]string
}

func (self *sidecarLeftOpenNames) device(hexId string) string {
	return self.devices[sidecarLeftOpenDeviceId(hexId)]
}

// A device's id as the rest of the sdk has it, "" for what is none.
func sidecarLeftOpenDeviceId(hexId string) string {
	data, err := hex.DecodeString(hexId)
	if err != nil || len(data) != len(sidecar.Id{}) {
		return ""
	}
	return sidecar.Id(data).String()
}

func sidecarLeftOpenAnswerOf(review *sidecar.ThreadReview, names *sidecarLeftOpenNames) *sidecarLeftOpenAnswer {
	answer := &sidecarLeftOpenAnswer{
		questionCount: review.Questions,
		workCount:     review.Work,
		problemCount:  review.Problems,
		amber:         review.Amber,
	}
	if review.Digest != nil {
		answer.notice = review.Digest.Id
	}
	for _, listed := range review.Groups {
		kind := listed.Kind
		name := listed.Repository
		if kind == SidecarLeftOpenBacklog {
			name = listed.Backlog
		}
		group := &SidecarLeftOpenGroup{
			Key:        sidecarLeftOpenGroupKey(kind, listed.ProgramId, sidecarSessionLine(name)),
			Kind:       kind,
			Repository: sidecarSessionLine(name),
			ProgramId:  listed.ProgramId,
			RowCount:   len(listed.Rows),
			CanDropAll: kind == SidecarLeftOpenBacklog && listed.Backlog != "",
			backlog:    listed.Backlog,
		}
		for _, entry := range listed.Rows {
			item := sidecarLeftOpenItemOf(entry, names)
			item.row.GroupKey = group.Key
			if kind == SidecarLeftOpenRepository && item.finishesInBatch() {
				group.FinishCount += 1
			}
			answer.items = append(answer.items, item)
		}
		answer.groups = append(answer.groups, group)
	}
	return answer
}

func sidecarLeftOpenItemOf(entry *sidecar.ThreadReviewRow, names *sidecarLeftOpenNames) *sidecarLeftOpenItem {
	item := &sidecarLeftOpenItem{
		row: SidecarLeftOpenRow{
			Key:                entry.Id,
			Revision:           entry.Revision,
			Kind:               entry.Kind,
			What:               strings.ReplaceAll(entry.What, " ", "_"),
			State:              strings.TrimSuffix(entry.State, " unmerged"),
			Title:              sidecarSessionLine(entry.Title),
			Untrusted:          entry.Untrusted,
			WaitsOn:            entry.WaitsOn,
			Amber:              entry.Amber,
			ClosedMillis:       entry.ClosedMillis,
			ClosedBy:           entry.Evidence,
			RestoreUntilMillis: entry.RestoreUntilMillis,
			Repository:         sidecarSessionLine(entry.Repository),
			Branch:             sidecarSessionLine(entry.Branch),
			DeviceId:           sidecarLeftOpenDeviceId(entry.Device),
			DeviceName:         names.device(entry.Device),
			FromKind:           entry.From.Kind,
			RunId:              entry.From.RunId,
			AgentId:            entry.From.AgentId,
			RunCount:           len(entry.ProblemRunIds),
			openedMillis:       entry.OpenedMs,
			isLive:             entry.Question != nil,
		},
		why:       sidecarSessionLine(entry.Why),
		next:      sidecarSessionLine(entry.Next),
		standing:  sidecarShownText(entry.Default),
		closed:    sidecarSessionLine(entry.Closed),
		worktree:  sidecarSessionLine(entry.Worktree),
		runIds:    entry.ProblemRunIds,
		programId: entry.Message,
	}
	for _, path := range entry.Paths {
		item.paths = append(item.paths, sidecarSessionLine(path))
	}
	row := &item.row
	switch entry.From.Kind {
	case "run":
		row.FromName = names.agents[entry.From.AgentId]
	case "session":
		row.FromName = sidecarSessionLine(entry.From.Harness)
	case "folder":
		row.FromName = sidecarSessionLine(entry.From.Folder)
	}
	if item.isOpen() && row.WaitsOn == "person" {
		row.SinceMillis = entry.ActivityMs
	}
	isDecidedHere := false
	switch row.What {
	case "redacted":
		row.PageId = SidecarLeftOpenPagePrivacy
	case "editor_draft":
		row.PageId = SidecarLeftOpenPageEditor
	case "unreadable":
	default:
		isDecidedHere = true
	}
	if entry.Unverified || !item.isOpen() {
		row.PageId = ""
	}
	if !isDecidedHere || entry.Unverified || row.State == SidecarLeftOpenStateFinishing {
		return item
	}
	row.CanRestore = row.State == SidecarLeftOpenStateDropped && 0 < row.RestoreUntilMillis
	if item.isOpen() {
		// a pull request is decided on its host, and an open jj change with jj, in its own repository
		row.CanFinish = row.What != "pull_request" && row.What != "change"
		row.CanDrop = entry.Question == nil
		row.CanRecommend = row.Kind == SidecarLeftOpenQuestion && (entry.Default != "" || entry.Question != nil && !slices.ContainsFunc(entry.Question.Questions, func(question sidecar.HarnessQuestion) bool {
			return question.Recommended == nil || *question.Recommended < 0 || len(question.Options) <= *question.Recommended
		}))
	}
	return item
}

// See sidecarLeftOpenSource.
func (self *sidecarLeftOpenThreadsSource) acknowledge(ctx context.Context, notice string) error {
	threads := self.owner.Threads()
	if threads == nil {
		return errSidecarThreadsUnavailable
	}
	return threads.Acknowledge(notice)
}

func sidecarLeftOpenChoiceJson(choice *sidecarLeftOpenChoice) (string, error) {
	request := &sidecar.ThreadChoice{
		Verb:        choice.verb,
		Id:          choice.itemKey,
		All:         choice.all,
		Repository:  choice.repository,
		Backlog:     choice.backlog,
		Practice:    choice.practice,
		Always:      choice.always,
		ClosePull:   choice.closePull,
		Recommended: choice.recommended,
		Answer:      choice.answer,
	}
	for i, answer := range choice.answers {
		given := sidecar.HarnessQuestionAnswer{Question: i, Choices: answer.choices}
		if answer.isOther {
			given.Choices = nil
			given.Other = &answer.other
		}
		request.Answers = append(request.Answers, given)
	}
	encoded, err := json.Marshal(request)
	return string(encoded), err
}

// See sidecarLeftOpenSource.
func (self *sidecarLeftOpenThreadsSource) preview(ctx context.Context, choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
	threads := self.owner.Threads()
	if threads == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	choiceJson, err := sidecarLeftOpenChoiceJson(choice)
	if err != nil {
		return nil, err
	}
	previewJson, err := threads.Preview(choiceJson)
	if err != nil {
		return nil, sidecarLeftOpenReadError(err)
	}
	preview := &sidecar.ThreadPreview{}
	if err := json.Unmarshal([]byte(previewJson), preview); err != nil {
		return nil, err
	}
	names := &sidecarLeftOpenNames{devices: sidecarDeviceNames(ctx, self.owner)}
	return sidecarLeftOpenPreviewOf(preview, names)
}

// The preview cannot be shown whole by this build, so it cannot be confirmed here.
var errSidecarLeftOpenPreview = &sidecarReadError{id: "not_shown"}

func sidecarLeftOpenPreviewOf(preview *sidecar.ThreadPreview, names *sidecarLeftOpenNames) (*sidecarLeftOpenPreview, error) {
	shown := &sidecarLeftOpenPreview{
		digest:    preview.Digest,
		title:     sidecarSessionLine(preview.Title),
		untrusted: preview.Untrusted,
		needId:    preview.Need,
		canClose:  preview.ClosePullAvailable,
	}
	if preview.Blocked != "" || preview.Need != "" {
		if preview.BlockedBy == nil {
			return nil, errSidecarLeftOpenPreview
		}
		shown.digest = ""
		shown.blockedId = preview.BlockedBy.Id
		shown.blockedText = sidecarSessionLine(preview.BlockedBy.Text)
	}
	rows := &sidecarLeftOpenEffects{names: names}
	noteCount := 0
	members := preview.Members
	if len(members) == 0 {
		members = []sidecar.ThreadPreview{*preview}
	}
	for i := range members {
		member := &members[i]
		for _, note := range member.Notes {
			noteCount += 1
			text := sidecarShownText(note.Text)
			switch note.Id {
			case sidecar.ThreadNoteStanding:
				// said at its step
				continue
			case sidecar.ThreadNoteArchiveBytes:
				// said at its loss
				continue
			case sidecar.ThreadNoteDropWaits, sidecar.ThreadNoteArchived, sidecar.ThreadNoteRestores:
				text = names.device(note.Text)
			}
			said := SidecarLeftOpenNote{Id: note.Id, Text: text, Count: note.Count}
			if !slices.Contains(shown.notes, said) {
				shown.notes = append(shown.notes, said)
			}
		}
		if member.Loss != nil {
			rows.addLoss(member)
		}
	}
	if preview.Plan != nil {
		rows.addPlan(preview)
		steps := map[[5]string]bool{}
		for _, step := range preview.Plan.Items {
			steps[[5]string{step.Repository, step.Destination, step.Remote, step.Target, step.Practice}] = true
		}
		shown.canAlways = len(steps) == 1 && !preview.Untrusted && !preview.Plan.Always
	}
	if question := preview.Question; question != nil {
		if preview.Need == SidecarLeftOpenNeedAnswers {
			asked := *question
			// it is the person who answers it, whoever attended its run
			asked.Attended = true
			if shown.question = sidecarRunQuestionAskedFrom(&asked, ""); shown.question == nil {
				return nil, errSidecarLeftOpenPreview
			}
		} else if !rows.addAnswers(question, preview.Answers) {
			return nil, errSidecarLeftOpenPreview
		}
	}
	shown.effects = rows.rows
	if shown.digest != "" && len(shown.effects) == 0 && noteCount == 0 {
		// an older core says it in words alone, which an app does not show as its own
		return nil, errSidecarLeftOpenPreview
	}
	return shown, nil
}

// The rows of a review as they are made.
type sidecarLeftOpenEffects struct {
	names *sidecarLeftOpenNames
	rows  []*SidecarLeftOpenEffect
}

func (self *sidecarLeftOpenEffects) add(effect *SidecarLeftOpenEffect) {
	effect.place = len(self.rows)
	effect.Key = sidecarLeftOpenEffectKey(effect.place)
	self.rows = append(self.rows, effect)
}

func (self *sidecarLeftOpenEffects) addPlan(preview *sidecar.ThreadPreview) {
	standing := map[string]bool{}
	for _, note := range preview.Notes {
		if note.Id == sidecar.ThreadNoteStanding {
			standing[note.Text] = true
		}
	}
	branches := map[string]string{}
	for _, step := range preview.Plan.Items {
		self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectStep, Text: sidecarSessionLine(step.Branch), Step: &SidecarLeftOpenStep{
			Repository:      sidecarSessionLine(step.Repository),
			Branch:          sidecarSessionLine(step.Branch),
			Tip:             step.Tip,
			Target:          sidecarSessionLine(step.Target),
			Base:            step.Base,
			Practice:        step.Practice,
			Remote:          sidecarSessionLine(step.Remote),
			Destination:     sidecarSessionLine(step.Destination),
			Where:           sidecarSessionLine(step.Where),
			Session:         sidecarSessionLine(step.Session),
			Update:          step.Update,
			Conflict:        step.Conflict,
			AfterBranch:     branches[step.After],
			Content:         step.Content,
			CommitFileCount: len(step.Commit),
			Standing:        standing[step.Repository],
		}})
		branches[step.Thread] = sidecarSessionLine(step.Branch)
		for _, path := range step.Commit {
			self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectCommitFile, Text: sidecarSessionLine(path)})
		}
		for _, check := range step.Checks {
			self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectCheck, Text: sidecarSessionLine(check)})
		}
		for _, command := range step.Commands() {
			words := []string{}
			for _, word := range command {
				words = append(words, sidecarLeftOpenShellWord(word))
			}
			self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectCommand, Text: strings.Join(words, " ")})
		}
	}
}

// A word of a command as a shell takes it, so that where one ends is seen.
func sidecarLeftOpenShellWord(word string) string {
	word = sidecarSessionLine(word)
	isPlain := word != "" && !strings.ContainsFunc(word, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || strings.ContainsRune("-_./:=@+,%", r))
	})
	if isPlain {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// What cannot come back first: the files no archive keeps, then what is archived.
func (self *sidecarLeftOpenEffects) addLoss(member *sidecar.ThreadPreview) {
	loss := member.Loss
	self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectLoss, Text: sidecarSessionLine(member.Title), Loss: &SidecarLeftOpenLoss{
		Title:              sidecarSessionLine(member.Title),
		Repository:         sidecarSessionLine(loss.Repository),
		Branch:             sidecarSessionLine(loss.Branch),
		Worktree:           sidecarSessionLine(loss.Worktree),
		DeviceName:         self.names.device(loss.Holder),
		ArchiveBytes:       loss.ArchiveBytes,
		RestoreUntilMillis: loss.RestoreUntilMillis,
	}})
	for _, isIgnored := range []bool{true, false} {
		for _, file := range loss.Files {
			if (file.Change == "ignored") != isIgnored {
				continue
			}
			effect := &SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectFile, Text: sidecarSessionLine(file.Name), ByteCount: file.Size, Change: file.Change, Deleted: file.Deleted}
			if isIgnored {
				effect.Kind = SidecarLeftOpenEffectIgnoredFile
				effect.Change = ""
			}
			self.add(effect)
		}
	}
	for _, commit := range loss.Commits {
		self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectCommit, Text: commit})
	}
	for _, stash := range loss.Stashes {
		self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectStash, Text: stash})
	}
}

// The answer whole, as it is sent. Whether every part of it could be shown.
func (self *sidecarLeftOpenEffects) addAnswers(question *sidecar.HarnessQuestionRequest, answers []sidecar.HarnessQuestionAnswer) bool {
	for _, answer := range answers {
		if answer.Question < 0 || len(question.Questions) <= answer.Question {
			return false
		}
		asked := &question.Questions[answer.Question]
		self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectQuestion, Text: sidecarSessionLine(asked.Question)})
		for _, choice := range answer.Choices {
			if choice < 0 || len(asked.Options) <= choice {
				return false
			}
			option := &asked.Options[choice]
			self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectChoice, Text: sidecarSessionLine(option.Label),
				Description: sidecarSessionLine(option.Description), Preview: sidecarShownText(option.Preview)})
		}
		if answer.Other != nil {
			self.add(&SidecarLeftOpenEffect{Kind: SidecarLeftOpenEffectOther, Text: sidecarShownText(*answer.Other)})
		}
	}
	return true
}

// See sidecarLeftOpenSource.
func (self *sidecarLeftOpenThreadsSource) apply(ctx context.Context, choice *sidecarLeftOpenChoice, digest string) error {
	threads := self.owner.Threads()
	if threads == nil {
		return errSidecarThreadsUnavailable
	}
	choiceJson, err := sidecarLeftOpenChoiceJson(choice)
	if err != nil {
		return err
	}
	switch choice.verb {
	case SidecarLeftOpenFinish:
		err = threads.Finish(choiceJson, digest)
	case SidecarLeftOpenDrop:
		err = threads.Drop(choiceJson, digest)
	case SidecarLeftOpenRestore:
		err = threads.Restore(choiceJson, digest)
	default:
		return errSidecarThreadsRequest
	}
	var refusal *sidecarControlError
	switch {
	case err == nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteNotSent):
		return err
	case errors.Is(err, sidecar.ErrThreadReviewChanged), errors.Is(err, sidecar.ErrThreadNotFound), errors.Is(err, sidecar.ErrHarnessQuestionAnswer):
		return errSidecarLeftOpenChanged
	case threads.local != nil || errors.Is(err, errSidecarThreadsRequest) || errors.Is(err, errSidecarThreadsUnavailable):
		// the core here answers what it did
		return err
	}
	return errors.Join(errSidecarLeftOpenUnsure, err)
}
