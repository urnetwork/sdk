//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_agents_source.go -- the Team's sessions of one Sidecar's member,
// from its core or its daemon, which hold them to the same rules: only a person
// asks for one, uses it, shares theirs, ends access or sends an answer.

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarTeamAgentsSourceSettings struct {
	// How often the sessions are read again while they are shown, for what no
	// event tells of.
	RefreshInterval time.Duration
	// How often a teammate's session is asked again while it is open.
	UseInterval time.Duration
	ReadTimeout time.Duration
	// How long an act is waited for. Ending access lands in the network's log
	// first, and in a browser the person's key is asked for.
	ActTimeout time.Duration
}

func defaultSidecarTeamAgentsSourceSettings() *sidecarTeamAgentsSourceSettings {
	return &sidecarTeamAgentsSourceSettings{
		RefreshInterval: 30 * time.Second,
		UseInterval:     3 * time.Second,
		ReadTimeout:     30 * time.Second,
		ActTimeout:      60 * time.Second,
	}
}

// See sidecarTeamAgentsSource.
type sidecarTeamAgentsCoreSource struct {
	owner    *Sidecar
	settings *sidecarTeamAgentsSourceSettings
}

// The Team's sessions as the person signed in to api sees them. It ends with
// Close, or with the Sidecar.
func (self *Sidecar) OpenTeamAgentsViewController(api *Api) *SidecarTeamAgentsViewController {
	return newSidecarTeamAgentsViewController(self.ctx, &sidecarTeamAgentsCoreSource{owner: self, settings: defaultSidecarTeamAgentsSourceSettings()},
		newSidecarViewMember(self, api), defaultSidecarTeamAgentsSettings())
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) follow(changed func()) Sub {
	events := self.owner.AddEventListener(sidecarTeamProjectsHears(changed))
	ticks := self.every(self.settings.RefreshInterval, changed)
	return newSub(func() {
		ticks.Close()
		events.Close()
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) followUse(due func()) Sub {
	return self.every(self.settings.UseInterval, due)
}

// Calls due at each interval until the answer closes.
func (self *sidecarTeamAgentsCoreSource) every(interval time.Duration, due func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				due()
			}
		}
	}()
	return newSub(cancel)
}

// Reads from the core, or by the daemon's method with params.
func sidecarTeamAgentsRead[T any](
	ctx context.Context,
	source *sidecarTeamAgentsCoreSource,
	fromCore func(core *sidecar.Sidecar) (*T, error),
	method string,
	params sidecar.DaemonTeamAgentParams,
) (*T, error) {
	switch core, remote := source.owner.viewBackends(); {
	case core != nil:
		return fromCore(core)
	case remote != nil:
		answer, err := sidecarDaemonCall[T](ctx, sidecarTeamAgentsRemote(remote, method), method, false, func(network string) any {
			params.Network = network
			return &params
		})
		return answer, sidecarRemoteKnown(err, sidecarTeamAgentKnownErrors...)
	}
	return nil, errSidecarViewUnavailable
}

// The daemon's methods that ask teammates' devices, and wait for one that is away: the list, which says what each session
// does, and the look at one, a task for it and its stop.
var sidecarTeamAgentsDeviceMethods = []string{
	sidecar.DaemonMethodTeamAgents, sidecar.DaemonMethodTeamAgentUse, sidecar.DaemonMethodTeamAgentTask, sidecar.DaemonMethodTeamAgentStop,
}

// remote for a call of method.
func sidecarTeamAgentsRemote(remote sidecarBackend, method string) sidecarBackend {
	if slices.Contains(sidecarTeamAgentsDeviceMethods, method) {
		return &sidecarTeamAgentsApart{sidecarBackend: remote}
	}
	return remote
}

// ur daemon as the calls that wait for teammates' devices reach it: each on a control session of its own. The app's other
// calls take turns on its one session, so a device that is away would hold all of them up there, and a page left meanwhile
// would end that session under them.
type sidecarTeamAgentsApart struct {
	sidecarBackend
}

// See sidecarBackendNetwork.
func (self *sidecarTeamAgentsApart) network() string {
	return sidecarBackendNetwork(self.sidecarBackend)
}

// See sidecarBackend.
func (self *sidecarTeamAgentsApart) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	dialer, ok := self.sidecarBackend.(sidecarRemoteDialer)
	if !ok {
		return self.sidecarBackend.call(ctx, method, params, confirmed, result)
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return sidecarSessionEndedErr(self.sidecarBackend, errors.Join(errSidecarRemoteNotSent, err))
	}
	defer channel.close()
	err = channel.call(ctx, method, params, confirmed, result)
	// as after a call on the app's one session: the person learns that the daemon's keychain stayed shut
	if remote, ok := self.sidecarBackend.(interface {
		lookAfterUse(ctx context.Context, method string, err error)
	}); ok {
		remote.lookAfterUse(ctx, method, err)
	}
	var refusal *sidecarControlError
	if err == nil || errors.As(err, &refusal) {
		return err
	}
	return sidecarSessionEndedErr(self.sidecarBackend, err)
}

// See sidecarTeamAgentsSource. The own session that is open is read where the Team has no list too: whom its person gave
// access is theirs to see and to end.
func (self *sidecarTeamAgentsCoreSource) read(ctx context.Context, pageName string) (*sidecarTeamAgentsReading, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	reading := &sidecarTeamAgentsReading{}
	shown, err := sidecarTeamAgentsRead(ctx, self, func(core *sidecar.Sidecar) (*sidecar.TeamAgents, error) {
		return core.TeamAgents(ctx)
	}, sidecar.DaemonMethodTeamAgents, sidecar.DaemonTeamAgentParams{})
	switch {
	case err == nil:
		reading.closed, reading.canChangeRules = shown.Closed, shown.CanChangeRules
		for _, agent := range shown.Agents {
			if agent != nil {
				reading.agents = append(reading.agents, sidecarTeamAgentFactOf(agent))
			}
		}
	case pageName == "" || !errors.Is(err, sidecar.ErrTeamAgentsNone):
		return nil, self.readError(err)
	}
	if pageName == "" {
		return reading, nil
	}
	page, err := sidecarTeamAgentsRead(ctx, self, func(core *sidecar.Sidecar) (*sidecar.TeamAgentPage, error) {
		return core.TeamAgentPage(ctx, pageName)
	}, sidecar.DaemonMethodTeamAgentPage, sidecar.DaemonTeamAgentParams{Name: pageName})
	switch {
	case errors.Is(err, sidecar.ErrTeamAgentGone):
		// nothing to say of it: it ended, or it is of a kind that is never shared
	case err != nil:
		return nil, self.readError(err)
	case page.Name == pageName:
		reading.page = sidecarTeamAgentPageFactOf(page)
	}
	return reading, nil
}

func (self *sidecarTeamAgentsCoreSource) readError(err error) error {
	switch {
	case sidecarGitMissing(err):
		return errSidecarViewUpdateRequired()
	case errors.Is(err, sidecar.ErrTeamAgentsNone), errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return errSidecarViewUnavailable
	case self.owner.GetState() == sidecarRemoteStateOffline:
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) use(ctx context.Context, key string) (*sidecarTeamAgentUseFact, error) {
	ref, err := sidecar.ParseTeamAgentRef(key)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	use, err := sidecarTeamAgentsRead(ctx, self, func(core *sidecar.Sidecar) (*sidecar.TeamAgentUse, error) {
		return core.TeamAgentUse(ctx, ref)
	}, sidecar.DaemonMethodTeamAgentUse, sidecar.DaemonTeamAgentParams{Ref: &ref})
	if errors.Is(err, sidecar.ErrTeamAgentGone) {
		return &sidecarTeamAgentUseFact{stateId: SidecarAgentUseEnded}, nil
	}
	if err != nil {
		return nil, self.readError(err)
	}
	return sidecarTeamAgentUseFactOf(use), nil
}

func sidecarTeamAgentUseFactOf(use *sidecar.TeamAgentUse) *sidecarTeamAgentUseFact {
	fact := &sidecarTeamAgentUseFact{stateId: SidecarAgentUseAway, heldId: use.Held, canSend: use.CanSend, canStop: use.CanStop}
	switch use.Work {
	case sidecar.TeamAgentWorks:
		fact.stateId = SidecarAgentUseWorks
	case sidecar.TeamAgentWaits:
		fact.stateId = SidecarAgentUseWaits
	case sidecar.TeamAgentOver:
		fact.stateId = SidecarAgentUseEnded
	}
	if answer := use.Answer; answer != nil {
		fact.answer = &SidecarTeamAgentAnswer{StateId: answer.State}
		if answer.State == sidecar.TeamAgentAnswerSent {
			fact.answer.Text = sidecarShownText(answer.Text)
		}
	}
	return fact
}

// A harness by the name that people know it by. One that this app doesn't know keeps the name it gave itself.
// "" for one with no name of its own.
func sidecarTeamAgentHarnessName(id string) string {
	if id == sidecarHarnessOwnId {
		return sidecarHarnessOwnName
	}
	return sidecarViewLine(sidecar.SharedSessionHarnessName(id))
}

// The harness of URnetwork's own, by its id and for people.
const (
	sidecarHarnessOwnId   = "ur"
	sidecarHarnessOwnName = "URnetwork"
)

func sidecarTeamAgentNanoUsd(amount uint64) int64 {
	return int64(min(amount, math.MaxInt64))
}

func sidecarTeamAgentFactOf(agent *sidecar.TeamAgent) *sidecarTeamAgentFact {
	fact := &sidecarTeamAgentFact{
		key: agent.TeamAgentRef.String(), agentId: agent.AgentId.String(), name: sidecarViewLine(agent.Name), deviceId: agent.DeviceId.String(),
		harnessName: sidecarTeamAgentHarnessName(agent.HarnessName), copied: agent.Copied, deviceName: sidecarViewLine(agent.DeviceName),
		memberId: sidecarTeamProjectIdText(agent.MemberId), personName: sidecarViewLine(agent.MemberName),
		own: agent.Own, open: agent.Open, workId: agent.Work,
	}
	if given := agent.Given; given != nil {
		fact.given = &sidecarTeamAgentGiven{
			key: given.GrantKey, levelId: string(given.Level), untilMillis: given.UntilMillis, limitNanoUsd: sidecarTeamAgentNanoUsd(given.LimitNanoUsd),
		}
	}
	if request := agent.Request; request != nil {
		fact.request = &sidecarTeamAgentRequest{
			id: request.RequestId.String(), state: string(request.State), levelId: string(request.Level), limitNanoUsd: sidecarTeamAgentNanoUsd(request.LimitNanoUsd),
			atMillis: request.AtMillis, answerUntilMillis: request.NotAfterMillis, accessUntilMillis: request.AccessUntilMillis, landing: request.Landing, mine: request.Mine,
		}
	}
	return fact
}

func sidecarTeamAgentPageFactOf(page *sidecar.TeamAgentPage) *sidecarTeamAgentPageFact {
	fact := &sidecarTeamAgentPageFact{
		name: page.Name, agentId: sidecarTeamProjectIdText(page.AgentId), harnessName: sidecarTeamAgentHarnessName(page.HarnessName), here: page.Here, deviceName: sidecarViewLine(page.DeviceName),
		offered: page.Offered, shown: page.Shown, notOpen: page.NotShown != "",
	}
	if page.Copied {
		fact.copied, fact.folder = true, sidecarViewLine(page.Folder)
		if made := page.Copy; made != nil {
			fact.copiedCount, fact.leftOutCount = int64(made.FileCount), int64(made.LeftOutCount)
		}
	}
	for _, access := range page.Access {
		if access == nil {
			continue
		}
		levelId := string(access.Level)
		row := &SidecarTeamAgentAccess{
			Key: access.GrantKey, MemberId: sidecarTeamProjectIdText(access.MemberId), PersonName: sidecarViewLine(access.MemberName),
			DeviceName: sidecarViewLine(access.DeviceName), LevelId: levelId, UntilMillis: access.UntilMillis,
			LimitText: sidecarTeamAgentLimitText(levelId, sidecarTeamAgentNanoUsd(access.LimitNanoUsd)), IsWorking: access.Works,
		}
		if row.LimitText != "" {
			row.SpentText = sidecarTeamAgentSpentText(access.SpentNanoUsd)
		}
		fact.access = append(fact.access, row)
	}
	fact.answers = sidecarTeamAgentAnswersOf(page.Answers)
	return fact
}

func sidecarTeamAgentAnswersOf(answers []*sidecar.TeamAgentWaitingAnswer) []*SidecarTeamAgentWaitingAnswer {
	rows := []*SidecarTeamAgentWaitingAnswer{}
	for _, answer := range answers {
		if answer == nil {
			continue
		}
		text := sidecarShownText(answer.Text)
		row := &SidecarTeamAgentWaitingAnswer{
			Id: answer.AnswerId.String() + "." + answer.Digest, answerId: answer.AnswerId.String(), AgentName: sidecarViewLine(answer.AgentName), PersonName: sidecarViewLine(answer.MemberName),
			TaskText: sidecarShownText(answer.Task), Text: text, UntilMillis: answer.UntilMillis, BlockedId: answer.Blocked, digest: answer.Digest,
			// what can't be shown to the letter isn't sent either
			CanSend: answer.Blocked == "" && text == answer.Text && answer.Digest != "",
		}
		if row.PersonName == "" {
			row.PersonName = sidecarViewLine(answer.DeviceName)
		}
		rows = append(rows, row)
	}
	return rows
}

// The answers of every session of the person's on this device that wait for their word, none where the network has none of
// this.
func (self *Sidecar) waitingTeamAgentAnswers(ctx context.Context) ([]*SidecarTeamAgentWaitingAnswer, error) {
	source := &sidecarTeamAgentsCoreSource{owner: self, settings: defaultSidecarTeamAgentsSourceSettings()}
	ctx, cancel := context.WithTimeout(ctx, source.settings.ReadTimeout)
	defer cancel()
	reply, err := sidecarTeamAgentsRead(ctx, source, func(core *sidecar.Sidecar) (*sidecar.DaemonTeamAgentAnswersReply, error) {
		answers, err := core.TeamAgentAnswers(ctx)
		return &sidecar.DaemonTeamAgentAnswersReply{Answers: answers}, err
	}, sidecar.DaemonMethodTeamAgentAnswers, sidecar.DaemonTeamAgentParams{})
	switch {
	case errors.Is(err, sidecar.ErrTeamAgentsNone), sidecarGitMissing(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return sidecarTeamAgentAnswersOf(reply.Answers), nil
}

// What somebody's work cost so far, to the cent above: a part of a cent isn't nothing.
func sidecarTeamAgentSpentText(nanoUsd uint64) string {
	const cent = 10_000_000
	amount := sidecarTeamAgentNanoUsd(nanoUsd)
	if rest := amount % cent; rest != 0 && amount <= math.MaxInt64-cent {
		amount += cent - rest
	}
	return sidecarUsdText(amount)
}

// Makes one act of the person's: over the core, or as the daemon's method.
func (self *sidecarTeamAgentsCoreSource) act(
	ctx context.Context,
	onCore func(ctx context.Context, core *sidecar.Sidecar) error,
	method string,
	paramsOf func(network string) any,
) error {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.ActTimeout)
	defer cancel()
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return sidecarTeamAgentActError(onCore(ctx, core), false)
	case remote != nil:
		_, err := sidecarDaemonCall[struct{}](ctx, sidecarTeamAgentsRemote(remote, method), method, true, paramsOf)
		return sidecarTeamAgentActError(sidecarRemoteKnown(err, sidecarTeamAgentKnownErrors...), sidecarRemoteUnanswered(err))
	}
	return &sidecarTeamProjectError{id: SidecarTeamProjectErrorOff}
}

// The refusals that a screen has words for, which a daemon answers by their text.
var sidecarTeamAgentKnownErrors = []error{
	sidecar.ErrTeamAgentsNone, sidecar.ErrTeamAgentRules, sidecar.ErrTeamAgentGone, sidecar.ErrTeamAgentClosed, sidecar.ErrTeamAgentRequestLimit,
	sidecar.ErrTeamAgentElsewhere, sidecar.ErrTeamAgentBusy, sidecar.ErrTeamAgentLevel, sidecar.ErrTeamAgentAnswerBlocked,
	sidecar.ErrTeamAgentTaskUnsure, sidecar.ErrSidecarActPending,
}

// What a screen says of an act's error. unanswered is whether a daemon may have done it without an answer.
func sidecarTeamAgentActError(err error, unanswered bool) error {
	id := ""
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrTeamAgentsNone):
		id = SidecarTeamProjectErrorOff
	case errors.Is(err, sidecar.ErrTeamAgentRules):
		id = SidecarTeamAgentErrorRules
	case errors.Is(err, sidecar.ErrTeamAgentBusy):
		id = SidecarTeamAgentErrorBusy
	case errors.Is(err, sidecar.ErrTeamAgentTaskUnsure):
		// the link broke while it was sent: it is neither done nor failed
		id = SidecarTeamProjectErrorUnsure
	case errors.Is(err, sidecar.ErrTeamAgentLevel):
		id = SidecarTeamAgentErrorLevel
	case errors.Is(err, sidecar.ErrTeamAgentRequestLimit):
		id = SidecarTeamProjectErrorLimit
	case errors.Is(err, sidecar.ErrTeamAgentClosed):
		id = SidecarTeamProjectErrorClosed
	case errors.Is(err, sidecar.ErrTeamAgentElsewhere):
		id = SidecarTeamProjectErrorElsewhere
	case errors.Is(err, sidecar.ErrTeamAgentGone), errors.Is(err, sidecar.ErrTeamAgentAnswerBlocked):
		// the page says what is there now
		id = SidecarTeamProjectErrorGone
	default:
		// what is the same for every act of the Team's: the person's key, no connection, no answer
		return sidecarTeamProjectActError(err, unanswered)
	}
	return &sidecarTeamProjectError{id: id, cause: err}
}

// An act on what its id doesn't name.
func errSidecarTeamAgentGone() error {
	return &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
}

// See sidecarTeamAgentsSource. The request ends with the time it asks for, so a yes always gives some.
func (self *sidecarTeamAgentsCoreSource) ask(ctx context.Context, asking sidecarTeamAgentAsking) error {
	ref, err := sidecar.ParseTeamAgentRef(asking.key)
	prompts := asking.levelId == SidecarAgentLevelPrompt
	if err != nil || asking.hours <= 0 || prompts != (0 < asking.limitUsd) {
		return errSidecarTeamAgentGone()
	}
	now := time.Now()
	args := &sidecar.TeamAgentAskArgs{
		Ref: ref, Level: sidecar.TeamAgentLevelLook, UntilMillis: sidecarAccessUntil(asking.hours, now),
		NotAfterMillis: now.Add(min(time.Duration(asking.hours)*time.Hour, sidecar.DirectoryRequestDefaultExpiry)).UnixMilli(),
		Reason:         asking.reason, Confirmed: true,
	}
	if prompts {
		args.Level, args.LimitNanoUsd = sidecar.TeamAgentLevelPrompt, uint64(asking.limitUsd)*1_000_000_000
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		_, err := core.AskTeamAgent(ctx, args)
		return err
	}, sidecar.DaemonMethodTeamAgentAsk, func(network string) any {
		return &sidecar.DaemonTeamAgentAskParams{
			Network: network, Ref: args.Ref, Level: args.Level, LimitNanoUsd: args.LimitNanoUsd, UntilMillis: args.UntilMillis,
			NotAfterMillis: args.NotAfterMillis, Reason: args.Reason,
		}
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) takeBack(ctx context.Context, requestId string) error {
	id, err := sidecar.ParseId(requestId)
	if err != nil {
		return errSidecarTeamAgentGone()
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.CancelTeamAgentRequest(ctx, id, true)
	}, sidecar.DaemonMethodTeamAgentCancel, func(network string) any {
		return &sidecar.DaemonTeamAgentParams{Network: network, RequestId: &id}
	})
}

// See sidecarTeamAgentsSource. Each press is a task of its own, which is never sent again here.
func (self *sidecarTeamAgentsCoreSource) task(ctx context.Context, key string, text string) error {
	ref, err := sidecar.ParseTeamAgentRef(key)
	if err != nil {
		return errSidecarTeamAgentGone()
	}
	taskId := sidecar.NewId()
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.SendTeamAgentTask(ctx, &sidecar.TeamAgentTaskArgs{Ref: ref, TaskId: taskId, Text: text, Confirmed: true})
	}, sidecar.DaemonMethodTeamAgentTask, func(network string) any {
		return &sidecar.DaemonTeamAgentTaskParams{Network: network, Ref: ref, TaskId: taskId, Text: text}
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) stop(ctx context.Context, key string) error {
	ref, err := sidecar.ParseTeamAgentRef(key)
	if err != nil {
		return errSidecarTeamAgentGone()
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.StopTeamAgent(ctx, ref, true)
	}, sidecar.DaemonMethodTeamAgentStop, func(network string) any {
		return &sidecar.DaemonTeamAgentParams{Network: network, Ref: &ref}
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) setShown(ctx context.Context, agentId string, shown bool) error {
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return errSidecarTeamAgentGone()
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.ShowTeamAgent(ctx, &sidecar.TeamAgentShowArgs{AgentId: id, Shown: shown, Confirmed: true})
	}, sidecar.DaemonMethodTeamAgentShow, func(network string) any {
		return &sidecar.DaemonTeamAgentShowParams{Network: network, AgentId: id, Shown: shown}
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) end(ctx context.Context, accessKey string) error {
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.EndTeamAgentAccess(ctx, &sidecar.TeamAgentEndArgs{GrantKey: accessKey, Confirmed: true, Check: sidecarStandingCheckOf(ctx, self.owner)})
	}, sidecar.DaemonMethodTeamAgentEnd, func(network string) any {
		return &sidecar.DaemonTeamAgentEndParams{Network: network, GrantKey: accessKey}
	})
}

// See sidecarTeamAgentsSource.
func (self *sidecarTeamAgentsCoreSource) answer(ctx context.Context, answerId string, digest string, send bool) error {
	id, err := sidecar.ParseId(answerId)
	if err != nil {
		return errSidecarTeamAgentGone()
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.DecideTeamAgentAnswer(ctx, &sidecar.TeamAgentAnswerArgs{
			AnswerId: id, Send: send, Digest: digest, Confirmed: true, Check: sidecarStandingCheckOf(ctx, self.owner),
		})
	}, sidecar.DaemonMethodTeamAgentAnswer, func(network string) any {
		return &sidecar.DaemonTeamAgentAnswerParams{Network: network, AnswerId: id, Send: send, Digest: digest}
	})
}
