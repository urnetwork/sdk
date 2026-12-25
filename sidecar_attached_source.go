//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_attached_source.go -- the attached runs and the open sessions as the core, or the daemon, tells of them, with
// the person's acts on them. sidecar_attached_source_opened.go and sidecar_attached_source_page.go reach it.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Reaches the runs: runs.offers and runs.list to read, runs.start, runs.steer, runs.stop and runs.answer as the person.
type sidecarAttachedCalls interface {
	// calls changed, on any goroutine, whenever a read may answer another way
	watch(changed func()) Sub
	call(ctx context.Context, method string, requestJson string) (string, error)
	// a refusal is the core's own in this process, where nothing can be lost on the way
	isLocal() bool
	disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error)
}

// See sidecarAttachedSource.
type sidecarAttachedRunsSource struct {
	sidecarAttachedCalls
	*sidecarModelTiersOwner
}

// The runs' answer has two of one id, or one with none.
var errSidecarAttachedAnswer = errors.New("the attached runs' answer cannot be read")

// The core's card of a run (sidecar's attachedCard).
type sidecarAttachedCardJson struct {
	Id           string `json:"id"`
	Device       string `json:"device"`
	Harness      string `json:"harness"`
	Session      string `json:"session"`
	Project      string `json:"project"`
	State        string `json:"state"`
	SentMs       int64  `json:"sent_ms"`
	Acknowledged bool   `json:"acknowledged"`
	Position     int    `json:"position"`
	Reason       string `json:"reason"`
	ReasonId     string `json:"reason_id"`
	Code         string `json:"code"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Task         string `json:"task"`
	AfterTurn    bool   `json:"after_turn"`
	Tool         string `json:"tool"`
	LastWords    string `json:"last_words"`
	Result       string `json:"result"`
	Stopped      string `json:"stopped"`
	Prompt       *struct {
		Id         string `json:"id"`
		Text       string `json:"text"`
		Device     string `json:"device"`
		Personal   bool   `json:"personal"`
		Local      bool   `json:"local"`
		Relayed    bool   `json:"relayed"`
		DeadlineMs int64  `json:"deadline_ms"`
	} `json:"prompt"`
	Stoppable bool   `json:"stoppable"`
	Steer     string `json:"steer"`
	SwitchTo  string `json:"switch_to"`
}

// The core's state of a run, and what a screen calls it.
var sidecarAttachedStates = map[string]string{
	"queued":   SidecarAttachedQueued,
	"started":  SidecarAttachedWorking,
	"waiting":  SidecarAttachedWaiting,
	"finished": SidecarAttachedFinished,
	"failed":   SidecarAttachedFailed,
	"stopped":  SidecarAttachedStopped,
}

var sidecarAttachedSteers = map[string]string{
	"immediate":  SidecarAttachedSteerNow,
	"after_turn": SidecarAttachedSteerAfterTurn,
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) runs(ctx context.Context) ([]*sidecarAttachedRunRead, error) {
	runsJson, err := self.call(ctx, "runs.list", "")
	if err != nil {
		return nil, sidecarAttachedReadError(err)
	}
	runs, err := sidecarAttachedRunsOf(runsJson)
	if err != nil || len(runs) == 0 {
		return runs, err
	}
	tierIds := self.modelTierIds(ctx)
	for _, run := range runs {
		// "harness/<binary>/<model>"
		if parts := strings.Split(run.model, "/"); 2 < len(parts) && parts[0] == "harness" {
			run.tierId = tierIds.of(sidecarModelTierFamilyHarness, parts[1])
		}
	}
	return runs, nil
}

func sidecarAttachedRunsOf(runsJson string) ([]*sidecarAttachedRunRead, error) {
	cards := []*sidecarAttachedCardJson{}
	if err := json.Unmarshal([]byte(runsJson), &cards); err != nil {
		return nil, err
	}
	runs := make([]*sidecarAttachedRunRead, 0, len(cards))
	seen := map[string]bool{}
	for _, card := range cards {
		if card == nil || card.Id == "" || card.Device == "" || card.Session == "" || seen[card.Id] {
			return nil, errSidecarAttachedAnswer
		}
		seen[card.Id] = true
		runs = append(runs, card.run())
	}
	return runs, nil
}

func (self *sidecarAttachedCardJson) run() *sidecarAttachedRunRead {
	run := &sidecarAttachedRunRead{
		id:           self.Id,
		device:       sidecarSessionLine(self.Device),
		session:      sidecarSessionLine(self.Session),
		project:      sidecarSessionLine(self.Project),
		harness:      sidecarSessionLine(self.Harness),
		model:        sidecarSessionLine(self.Model),
		effort:       sidecarSessionLine(self.Effort),
		task:         sidecarShownText(self.Task),
		state:        sidecarAttachedStates[self.State],
		sentMillis:   self.SentMs,
		acknowledged: self.Acknowledged,
		position:     self.Position,
		afterTurn:    self.AfterTurn,
		reasonId:     self.ReasonId,
		code:         self.Code,
		tool:         sidecarSessionLine(self.Tool),
		lastWords:    sidecarShownText(self.LastWords),
		result:       sidecarShownText(self.Result),
		stopReason:   sidecarSessionLine(self.Stopped),
		stoppable:    self.Stoppable,
		steer:        sidecarAttachedSteers[self.Steer],
		switchTo:     self.SwitchTo,
	}
	switch run.state {
	case "":
		run.state = SidecarAttachedUnknown
	case SidecarAttachedFinished, SidecarAttachedFailed, SidecarAttachedStopped:
		// the harness's words for a limit, or the device's for its refusal. Elsewhere the core's own line, which
		// reasonId says
		run.reasonText = sidecarShownText(self.Reason)
	}
	if prompt := self.Prompt; prompt != nil {
		run.prompt = &sidecarAttachedPromptRead{
			id:             prompt.Id,
			text:           sidecarExactText(prompt.Text),
			device:         sidecarSessionLine(prompt.Device),
			deadlineMillis: prompt.DeadlineMs,
			personal:       prompt.Personal,
			local:          prompt.Local,
			relayed:        prompt.Relayed,
		}
	}
	return run
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) offers(ctx context.Context) ([]*sidecarAttachedOffer, error) {
	offersJson, err := self.call(ctx, "runs.offers", "")
	if err != nil {
		return nil, sidecarAttachedReadError(err)
	}
	offers, err := sidecarAttachedOffersOf(offersJson)
	if err != nil || len(offers) == 0 {
		return offers, err
	}
	tierIds := self.modelTierIds(ctx)
	for _, offer := range offers {
		offer.tierId = tierIds.of(sidecarModelTierFamilyHarness, offer.binary)
	}
	return offers, nil
}

func sidecarAttachedOffersOf(offersJson string) ([]*sidecarAttachedOffer, error) {
	choices := []*struct {
		sidecar.AttachedModelChoice
		Disclosure *struct {
			Id           string `json:"id"`
			Version      int64  `json:"version"`
			Revision     int64  `json:"revision"`
			Locale       string `json:"locale"`
			Text         string `json:"text"`
			Acknowledged bool   `json:"acknowledged"`
			OnPage       bool   `json:"on_page"`
		} `json:"disclosure"`
	}{}
	if err := json.Unmarshal([]byte(offersJson), &choices); err != nil {
		return nil, err
	}
	offers := make([]*sidecarAttachedOffer, 0, len(choices))
	seen := map[string]bool{}
	for _, choice := range choices {
		if choice == nil || choice.Id == "" || seen[choice.Id] {
			return nil, errSidecarAttachedAnswer
		}
		seen[choice.Id] = true
		offer := &sidecarAttachedOffer{
			id:         choice.Id,
			deviceId:   choice.DeviceId,
			device:     sidecarSessionLine(choice.Device),
			session:    sidecarSessionLine(choice.Session),
			project:    sidecarSessionLine(choice.Project),
			binary:     choice.Binary,
			harness:    sidecarSessionLine(choice.Harness),
			model:      choice.Name,
			modelName:  sidecarSessionLine(choice.Model),
			effort:     sidecarSessionLine(choice.Effort),
			permission: sidecarSessionLine(choice.Permission),
			path:       choice.Path,
			whenBusy:   choice.WhenBusy,
			busy:       choice.Busy,
			closed:     choice.Closed,

			updatedMillis: choice.UpdatedMs,
		}
		if notice := choice.Disclosure; notice != nil {
			offer.notice = &sidecarAttachedNotice{
				id:           notice.Id,
				version:      notice.Version,
				revision:     notice.Revision,
				locale:       notice.Locale,
				text:         notice.Text,
				acknowledged: notice.Acknowledged,
				onPage:       notice.OnPage,
			}
		}
		offers = append(offers, offer)
	}
	return offers, nil
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) start(ctx context.Context, start *sidecarAttachedStart) (string, error) {
	type notice struct {
		Id      string `json:"id"`
		Version int64  `json:"version"`
	}
	request := struct {
		Offer      string  `json:"offer"`
		Task       string  `json:"task"`
		WhenBusy   string  `json:"when_busy"`
		Disclosure *notice `json:"disclosure,omitempty"`
	}{Offer: start.offerId, Task: start.task, WhenBusy: start.whenBusy}
	if understood := start.understood; understood != nil {
		request.Disclosure = &notice{Id: understood.id, Version: understood.version}
	}
	answer := struct {
		Run     string   `json:"run"`
		Matches []string `json:"matches"`
	}{}
	if err := self.write(ctx, "runs.start", &request, &answer); err != nil {
		return "", err
	}
	if answer.Run == "" && 0 < len(answer.Matches) {
		// one offer was named, so this is not an answer to it
		return "", errSidecarAttachedChanged
	}
	return answer.Run, nil
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) answer(ctx context.Context, runId string, promptId string, allow bool) error {
	return self.write(ctx, "runs.answer", &struct {
		Run    string `json:"run"`
		Prompt string `json:"prompt"`
		Allow  bool   `json:"allow"`
	}{runId, promptId, allow}, nil)
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) steer(ctx context.Context, runId string, text string) error {
	return self.write(ctx, "runs.steer", &struct {
		Run  string `json:"run"`
		Text string `json:"text"`
	}{runId, text}, nil)
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) switchTo(ctx context.Context, runId string, whenBusy string) error {
	return self.write(ctx, "runs.steer", &struct {
		Run      string `json:"run"`
		WhenBusy string `json:"when_busy"`
	}{runId, whenBusy}, nil)
}

// See sidecarAttachedSource.
func (self *sidecarAttachedRunsSource) stop(ctx context.Context, runId string) error {
	return self.write(ctx, "runs.stop", &struct {
		Run string `json:"run"`
	}{runId}, nil)
}

func (self *sidecarAttachedRunsSource) write(ctx context.Context, method string, request any, answer any) error {
	requestJson, err := json.Marshal(request)
	if err != nil {
		return err
	}
	answerJson, err := self.call(ctx, method, string(requestJson))
	if err != nil {
		return sidecarAttachedWriteError(err, self.isLocal())
	}
	if answer == nil {
		return nil
	}
	if json.Unmarshal([]byte(answerJson), answer) != nil {
		return errSidecarAttachedUnsure
	}
	return nil
}

func sidecarAttachedReadError(err error) error {
	if errors.Is(err, sidecar.ErrAgentsUnavailable) {
		return &sidecarReadError{state: SidecarReadUnavailable, cause: err}
	}
	return err
}

// Why a write was not taken. The core and the daemon refuse one with a word of their own; a daemon that went away in
// the middle of it refused nothing.
func sidecarAttachedWriteError(err error, isLocal bool) error {
	if sidecarNeedsModelTiers(err) {
		return err
	}
	switch err.Error() {
	case "stale", "disclosure_required", "invalid_request":
		return errSidecarAttachedChanged
	case "withdrawal_pending":
		// the queued run was withdrawn, or will be, and nothing says that it was sent again
		return errSidecarAttachedUnsure
	}
	if sidecarModelTierOffRefused(err) {
		return &sidecarAttachedRefusal{code: string(sidecar.ComputeModelRuleTier)}
	}
	var refused *sidecar.ComputeModelRefusedError
	if errors.As(err, &refused) {
		return &sidecarAttachedRefusal{code: string(refused.Rule)}
	}
	var refusal *sidecarControlError
	isRefusal := errors.As(err, &refusal)
	switch {
	case isRefusal && refusal.Code == sidecarControlCodeTimeout:
		return errSidecarAttachedUnsure
	case isLocal, isRefusal, errors.Is(err, errSidecarRemoteNotSent):
		return err
	}
	return errSidecarAttachedUnsure
}
