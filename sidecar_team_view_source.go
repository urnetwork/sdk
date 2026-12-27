//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_view_source.go -- the Team screens' view of this Sidecar's Team
// (sidecar_team.go): the state it reads, in plain values, with the person's role
// as the verified config signs it at that instant, and the calls its actions
// make. Everything an app's Team screens read of the Team comes through here, so
// one Api is set and one read serves them all.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The tunables of the source.
type sidecarTeamSourceSettings struct {
	// A member-bound call refuses while another holds a lock of the sign-in or
	// the core for an instant, which says nothing about the person. It is made
	// again this many times, this far apart: together well under a second, which
	// a person does not notice.
	RetryCount int
	RetryWait  time.Duration
	// How often the page asks how far the check of the network's log is: 1 s while
	// one runs, and 10 s for one that starts while the page is open.
	CheckingInterval     time.Duration
	CheckingIdleInterval time.Duration
}

func defaultSidecarTeamSourceSettings() *sidecarTeamSourceSettings {
	return &sidecarTeamSourceSettings{
		RetryCount:           4,
		RetryWait:            100 * time.Millisecond,
		CheckingInterval:     1 * time.Second,
		CheckingIdleInterval: 10 * time.Second,
	}
}

// The Team of owner for the sign-in of api. Safe for concurrent use.
type sidecarTeamCoreSource struct {
	owner    *Sidecar
	api      *Api
	team     *SidecarTeam
	settings *sidecarTeamSourceSettings

	stateLock sync.Mutex
	// the state whose facts were made last, which every entry of the config asks
	// for again
	factsState *sidecarTeamState
	factsMade  *sidecarTeamFacts
}

// See sidecarTeamSource.
func (self *sidecarTeamCoreSource) listen(changed func()) Sub {
	listen := &sidecarTeamCoreListen{team: self.team, changed: changed}
	self.team.SetApi(self.api)
	sub := self.team.addViewListener(listen.read)
	listen.follow()
	return newSub(func() {
		sub.Close()
		listen.close()
	})
}

// One listener of the source: the Team's reads, and the config once this device
// has one.
type sidecarTeamCoreListen struct {
	team    *SidecarTeam
	changed func()

	stateLock  sync.Mutex
	closed     bool
	stopConfig func()
}

func (self *sidecarTeamCoreListen) read() {
	self.follow()
	self.changed()
}

// Follows the config from when there is one.
func (self *sidecarTeamCoreListen) follow() {
	core, ok := self.team.core.(interface {
		listenConfig(changed func()) func()
	})
	if !ok {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.closed && self.stopConfig == nil {
		self.stopConfig = core.listenConfig(self.changed)
	}
}

func (self *sidecarTeamCoreListen) close() {
	stopConfig := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		stopConfig := self.stopConfig
		self.stopConfig = nil
		return stopConfig
	}()
	if stopConfig != nil {
		stopConfig()
	}
}

// See sidecarTeamSource.
func (self *sidecarTeamCoreSource) refresh() {
	self.team.Refresh()
}

// See sidecarTeamSource.
func (self *sidecarTeamCoreSource) facts() (*sidecarTeamFacts, time.Time) {
	state := self.team.viewStateOf(self.api)
	if state == nil {
		return nil, time.Time{}
	}
	made := func() *sidecarTeamFacts {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.factsState != state {
			self.factsState, self.factsMade = state, sidecarTeamFactsOf(state)
		}
		return self.factsMade
	}()
	now := *made
	facts := &now
	facts.standing.readsConfig, facts.standing.signsNothing = self.readsConfig(), self.signsNothing()
	facts.standing.offline = self.offline()
	if state.MemberId != nil {
		if signed, ok := self.team.core.signedMembers(); ok {
			// the role the config signs now, which may have moved since the read
			role, held := signed.role(sidecarTeamId(state.MemberId.id))
			if held {
				facts.standing.role, facts.standing.roleSigned = role, true
			} else {
				facts.standing.roleSigned = false
			}
		}
	}
	return facts, time.UnixMilli(state.ReadMillis)
}

// The state's plain values.
func sidecarTeamFactsOf(state *sidecarTeamState) *sidecarTeamFacts {
	facts := &sidecarTeamFacts{
		networkName: state.NetworkName,
		team:        state.Team,
		tier:        state.Tier,
		standing: sidecarTeamStanding{
			member: state.MemberId != nil, role: state.Role, roleSigned: state.RoleSigned,
			personal: state.SignedIn && state.MemberId == nil && !state.Team, planRead: state.Tier != "",
		},
		unread: map[string]*sidecarTeamError{},
	}
	if state.NetworkId != nil {
		facts.networkId = state.NetworkId.String()
	}
	if state.MemberId != nil {
		facts.memberId = state.MemberId.String()
	}
	for _, unavailable := range state.Unavailable {
		refusal := &sidecarTeamError{code: unavailable.Code}
		if unavailable.Part == sidecarTeamPartNetwork ||
			unavailable.Code == sidecarTeamCodeSignedOut || unavailable.Code == sidecarTeamCodeCredential {
			facts.refused = refusal
			continue
		}
		facts.unread[unavailable.Part] = refusal
	}
	counted := func(part string, count int, over bool) sidecarTeamCount {
		if facts.unread[part] != nil || !state.SignedIn {
			return sidecarTeamCount{}
		}
		return sidecarTeamCount{known: true, count: int64(count), over: over}
	}
	facts.devices = counted(sidecarTeamPartDevices, len(state.Devices), false)
	facts.authKeys = counted(sidecarTeamPartAuthKeys, len(state.AuthKeys), false)
	if state.Team {
		facts.people = counted(sidecarTeamPartMembers, len(state.Members), state.MembersMore)
		if facts.people.known {
			facts.peopleStamp = sidecarTeamPeopleStamp(state)
		}
		facts.oauthClients = counted(sidecarTeamPartOauthClients, len(state.OauthClients), false)
	}
	lettingIn := map[string]*sidecarTeamPreApproval{}
	for _, preApproval := range state.PreApprovals {
		if preApproval != nil {
			lettingIn[preApproval.DelegationId] = preApproval
		}
	}
	letsIn := func(name string, tagIds []string, delegationId string) sidecarTeamKeyLetsIn {
		made := sidecarTeamKeyLetsIn{name: name, tagIds: tagIds}
		if preApproval := lettingIn[delegationId]; preApproval != nil {
			made.delegationId, made.admitsUntilMillis, made.letInLeft = delegationId, preApproval.ExpireMillis, int64(preApproval.AdmissionsLeft)
		}
		return made
	}
	keyed := map[string]bool{}
	for _, key := range state.AuthKeys {
		if key == nil || key.AuthKeyId == nil {
			continue
		}
		keyed[key.DelegationId] = true
		facts.authKeyFacts = append(facts.authKeyFacts, sidecarTeamAuthKeyFact{
			id:           key.AuthKeyId.String(),
			mine:         key.Mine,
			uses:         int64(key.Uses),
			maxUses:      int64(key.MaxUses),
			createMillis: key.CreateMillis,
			expireMillis: key.ExpireMillis,
			ephemeral:    key.Ephemeral,
			preApproved:  key.PreApproved,
			tagCount:     int64(len(key.Tags)),

			sidecarTeamKeyLetsIn: letsIn(key.Name, key.Tags, key.DelegationId),
		})
	}
	for _, preApproval := range state.PreApprovals {
		if preApproval == nil || keyed[preApproval.DelegationId] || !facts.authKeys.known {
			// without the server's list nobody can say whose it is
			continue
		}
		only := letsIn("", preApproval.Tags, preApproval.DelegationId)
		only.onlyAdmits = true
		facts.authKeyFacts = append(facts.authKeyFacts, sidecarTeamAuthKeyFact{
			id: sidecarTeamOnlyAdmitsKey + preApproval.DelegationId, preApproved: true, expireMillis: preApproval.ExpireMillis, tagCount: int64(len(preApproval.Tags)),
			sidecarTeamKeyLetsIn: only,
		})
	}
	// the person's own first, then the newest
	slices.SortStableFunc(facts.authKeyFacts, func(a sidecarTeamAuthKeyFact, b sidecarTeamAuthKeyFact) int {
		if a.mine != b.mine {
			if a.mine {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.createMillis, a.createMillis)
	})
	for _, client := range state.OauthClients {
		if client == nil || client.OauthClientId == nil {
			continue
		}
		facts.oauthClientFacts = append(facts.oauthClientFacts, sidecarTeamOauthClientFact{
			id: client.OauthClientId.String(), clientId: client.ClientId, scopes: slices.Clone(client.Scopes), mine: client.Mine,
		})
	}
	if state.Seats != nil {
		facts.seatsKnown, facts.seatsPaid, facts.seatsUsed = true, state.Seats.Paid, state.Seats.Used
	}
	facts.domainFacts = sidecarTeamDomainFactsOf(state, facts.unread[sidecarTeamPartDns] == nil && state.SignedIn)
	facts.signInFacts = sidecarTeamSignInFactsOf(state)
	for _, memberId := range state.RemovalsOwed {
		facts.owedMemberIds = append(facts.owedMemberIds, memberId.String())
	}
	switch state.AdminsStanding {
	case SidecarTeamAdminsOneLeft, SidecarTeamAdminsShort:
		facts.adminsStanding = state.AdminsStanding
	}
	return facts
}

// The Team's sign-in as the settings read it. What this session's own actions
// left, without that read, is not enough to say what is connected.
func sidecarTeamSignInFactsOf(state *sidecarTeamState) sidecarTeamSignInFacts {
	facts := sidecarTeamSignInFacts{known: state.Seats != nil}
	if !facts.known {
		return facts
	}
	if idp := state.Idp; idp != nil {
		if idp.SsoRequired != nil {
			facts.requiredKnown, facts.required = true, *idp.SsoRequired
		}
		facts.more, facts.accessDays = idp.More, idp.AccessDays
		facts.keys, facts.keyUrl = sidecarTeamKeyFactsOf(idp.Keys), idp.KeyUrl
		if idp.Providers != nil {
			for _, provider := range *idp.Providers {
				if provider != nil && provider.IdpId != nil {
					facts.providers = append(facts.providers, SidecarTeamProviderRow{
						Id: provider.IdpId.String(), Issuer: provider.Issuer, ClientId: provider.ClientId, AuthId: provider.ClientAuth,
						Used: provider.Used, CanRenew: provider.ClientAuth == SidecarTeamAuthClientSecret,
					})
				}
			}
		}
	}
	facts.moreLate = state.LateMembersMore
	for _, late := range state.LateMembers {
		facts.late = append(facts.late, SidecarTeamLatePerson{
			MemberId: late.MemberId.String(), Email: late.Email, RoleId: late.Role, EndMillis: late.EndMillis,
		})
	}
	if scim := state.Scim; scim != nil && scim.Enabled != nil {
		facts.syncKnown, facts.syncOn, facts.syncUrl = true, *scim.Enabled, scim.Url
	}
	return facts
}

// The state's domains with the records each keeps, ownership first.
func sidecarTeamDomainFactsOf(state *sidecarTeamState, zoneRead bool) sidecarTeamDomainFacts {
	whole := state.DomainsWhole
	facts := sidecarTeamDomainFacts{known: whole || zoneRead, whole: whole, more: state.MoreDomains}
	if !facts.known {
		return facts
	}
	for _, domain := range state.Domains {
		fact := sidecarTeamDomainFact{
			domain:        domain.Domain,
			verified:      domain.Verified,
			verifyMillis:  domain.VerifyMillis,
			checkMillis:   domain.CheckMillis,
			failMillis:    domain.FailMillis,
			recordsUnread: domain.Verified && !zoneRead,
		}
		if domain.TxtName != "" {
			fact.records = append(fact.records, SidecarTeamDomainRecord{UseId: SidecarTeamRecordOwnership, Type: "TXT", Name: domain.TxtName, Value: domain.TxtValue})
		}
		if domain.AcmeChallengeTarget != "" {
			fact.records = append(fact.records, SidecarTeamDomainRecord{
				UseId: SidecarTeamRecordCertificate, Type: "CNAME", Name: "_acme-challenge." + domain.Domain, Value: domain.AcmeChallengeTarget,
			})
		}
		for _, cname := range domain.DkimCnames {
			fact.mailNames = append(fact.mailNames, SidecarTeamDomainRecord{UseId: SidecarTeamRecordMailSigning, Type: "CNAME", Name: cname.Name, Value: cname.Target})
		}
		if zone := domain.MailZone; zone != nil {
			fact.mailZoneSet = zone.Set
			for _, nameServer := range zone.NameServers {
				fact.mailZone = append(fact.mailZone, SidecarTeamDomainRecord{UseId: SidecarTeamRecordMailZone, Type: "NS", Name: zone.Name, Value: nameServer})
			}
		}
		facts.domains = append(facts.domains, fact)
	}
	return facts
}

// Another number for people who differ in anything a row shows. Never 0.
func sidecarTeamPeopleStamp(state *sidecarTeamState) uint64 {
	encoded, err := json.Marshal(state.Members)
	if err != nil {
		return 1
	}
	digest := sha256.Sum256(encoded)
	return max(binary.BigEndian.Uint64(digest[:8]), 1)
}

// The refusal an action's answer is, nil for one that was done.
func sidecarTeamAnswerError(refusal *sidecarTeamRefusal) error {
	if refusal.Ok {
		return nil
	}
	code := refusal.Code
	if code == "" {
		code = SidecarTeamErrorFailed
	}
	return &sidecarTeamError{code: code, message: refusal.Message, retryAfterMillis: refusal.RetryAfterMs, presenceId: refusal.PresenceId}
}

// Decodes an action's answer into result, whose refusal it returns.
func sidecarTeamAnswerOf(answerJson string, err error, result sidecarTeamAnswer) error {
	if err == nil {
		err = json.Unmarshal([]byte(answerJson), result)
	}
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return sidecarTeamAnswerError(result.result())
}

func (self *sidecarTeamCoreSource) call(call func(requestJson string) (string, error), request any, result sidecarTeamAnswer) error {
	requestJson, err := json.Marshal(request)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	answerJson, err := call(string(requestJson))
	return sidecarTeamAnswerOf(answerJson, err, result)
}

// Makes a member-bound call again while it refuses for a lock another held.
func (self *sidecarTeamCoreSource) steady(ctx context.Context, call func() error) error {
	err := call()
	for i := 0; i < self.settings.RetryCount && err != nil && sidecarTeamErrorOf(err).code == sidecarTeamCodeSessionChanged; i += 1 {
		if waitErr := sidecarViewWait(ctx, self.settings.RetryWait); waitErr != nil {
			return waitErr
		}
		err = call()
	}
	return err
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) networks(ctx context.Context) (sidecarTeamNetworks, error) {
	answer := &sidecarTeamNetworksAnswer{}
	if err := self.steady(ctx, func() error {
		*answer = sidecarTeamNetworksAnswer{}
		answerJson, err := self.team.Networks()
		return sidecarTeamAnswerOf(answerJson, err, answer)
	}); err != nil {
		return sidecarTeamNetworks{}, err
	}
	networks := sidecarTeamNetworks{memberships: []sidecarTeamMembership{}, more: answer.More}
	if answer.Networks != nil {
		for _, network := range *answer.Networks {
			if network == nil || network.NetworkId == nil || network.NetworkName == nil {
				continue
			}
			networks.memberships = append(networks.memberships, sidecarTeamMembership{
				networkId: network.NetworkId.String(), name: *network.NetworkName, role: network.Role, tier: network.Tier,
			})
		}
	}
	for _, network := range answer.Closed {
		if network == nil || network.NetworkId == nil || network.NetworkName == nil {
			continue
		}
		networks.closed = append(networks.closed, sidecarTeamClosed{
			networkId: network.NetworkId.String(), name: *network.NetworkName, role: network.Role, reason: network.Reason,
		})
	}
	return networks, nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) switchNetwork(ctx context.Context, networkId string) (sidecarTeamSwitched, error) {
	answer := &sidecarTeamSwitchAnswer{}
	err := self.call(self.team.SwitchNetwork, &struct {
		NetworkId string `json:"network_id"`
	}{NetworkId: networkId}, answer)
	return sidecarTeamSwitched{byJwt: answer.ByJwt, canRepair: answer.CanRepair}, err
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) repairSignIn(ctx context.Context, networkId string) error {
	return self.call(self.team.RepairSignIn, &struct {
		NetworkId string `json:"network_id"`
	}{NetworkId: networkId}, &sidecarTeamRepairAnswer{})
}

// See sidecarTeamOverviewSource. It waits for the server's answer whatever ends
// meanwhile, since the sign-in must end with the Team.
func (self *sidecarTeamCoreSource) deleteTeam(ctx context.Context, target sidecarTeamTarget) error {
	answered := make(chan error, 1)
	self.api.TeamDelete(target.networkId, target.networkName, target.memberId, connect.NewApiCallback(
		func(result *NetworkDeleteResult, err error) {
			answered <- sidecarTeamDeletionError(result, err)
		}))
	return <-answered
}

// Why a deletion was refused, or that nobody knows.
func sidecarTeamDeletionError(result *NetworkDeleteResult, err error) error {
	var notSent *connect.RequestNotSentError
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &notSent):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case errors.As(err, &status) && sidecarTeamAsksSignIn(status):
		return &sidecarTeamError{code: SidecarTeamErrorSignInAgain}
	case err != nil || result == nil:
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	case result.Error != nil:
		return &sidecarTeamError{code: sidecarTeamCodeRefused, message: result.Error.Message}
	}
	return nil
}

// See sidecarTeamPeopleSource. On a device with a core the read is bound to the
// member's signed scope; over a daemon, to the sign-in's own claims.
func (self *sidecarTeamCoreSource) people(ctx context.Context, after string) (*sidecarTeamPeoplePage, error) {
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if credential.memberId == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	memberId := credential.memberId.String()
	requestJson := "{}"
	if after != "" {
		encoded, err := json.Marshal(&struct {
			After string `json:"after"`
		}{After: after})
		if err != nil {
			return nil, err
		}
		requestJson = string(encoded)
	}
	answer := &sidecarTeamMembersAnswer{}
	if err := self.steady(ctx, func() error {
		*answer = sidecarTeamMembersAnswer{}
		answerJson, err := self.membersFor(ctx, memberId, requestJson)
		return sidecarTeamAnswerOf(answerJson, err, answer)
	}); err != nil {
		return nil, err
	}
	page := &sidecarTeamPeoplePage{more: answer.More}
	for _, member := range answer.Members {
		if member == nil || member.MemberId == nil {
			return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
		}
		page.people = append(page.people, sidecarTeamPersonOf(member))
	}
	if err := page.check(memberId, after); err != nil {
		return nil, err
	}
	return page, nil
}

func sidecarTeamPersonOf(member *sidecarTeamMember) sidecarTeamPerson {
	return sidecarTeamPerson{
		memberId:             member.MemberId.String(),
		email:                member.Email,
		role:                 member.Role,
		roleSigned:           member.RoleSigned,
		pending:              member.Pending,
		waitingForSeat:       member.WaitingForSeat,
		suspended:            member.Suspended,
		removalWaits:         member.RemovalWaits,
		reauthDeadlineMillis: member.ReauthDeadlineMillis,
		me:                   member.Me,
	}
}

// See sidecarTeamPeopleSource. Reads the verified config alone.
func (self *sidecarTeamCoreSource) planRemoval(ctx context.Context, memberId string) (*sidecarTeamRemovalPlan, error) {
	id, err := ParseId(memberId)
	if err != nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	if signed, ok := self.team.core.signedMembers(); ok {
		if _, held := signed.role(sidecarTeamId(id.id)); !held {
			// no admin admitted them: there is nothing to sign
			return &sidecarTeamRemovalPlan{}, nil
		}
	}
	plan, err := self.team.core.planMemberRevoke(ctx, sidecarTeamId(id.id))
	if err != nil {
		return nil, sidecarTeamAnswerError(self.team.coreRefusal(err))
	}
	return &sidecarTeamRemovalPlan{
		planId:         plan.PlanId,
		role:           plan.Role,
		signatureCount: plan.Signatures,
		needsOwner:     plan.NeedsOwner,
		deviceIds:      sidecarTeamIdTexts(plan.DeviceIds),
		agentIds:       sidecarTeamIdTexts(plan.AgentIds),
		repoIds:        sidecarTeamIdTexts(plan.ReposRotating),
		losses:         sidecarInboxKeysLossesOf(plan.Inboxes),
	}, nil
}

// What a plan loses, as the controllers show it.
func sidecarInboxKeysLossesOf(inboxes []*sidecarTeamRevokeInbox) sidecarInboxKeysLosses {
	var losses sidecarInboxKeysLosses
	for _, inbox := range inboxes {
		if inbox == nil {
			continue
		}
		loss := SidecarInboxKeysLoss{KindId: inbox.Inbox, KeysId: inbox.Keys, Holds: inbox.Holds, Notice: sidecarViewLine(inbox.Notice)}
		if inbox.RepoId != nil {
			loss.RepoId = inbox.RepoId.String()
		}
		losses = append(losses, loss)
	}
	return losses
}

// The ids as text, in order.
func sidecarTeamIdTexts(ids []*Id) []string {
	texts := []string{}
	for _, id := range ids {
		if id != nil {
			texts = append(texts, id.String())
		}
	}
	slices.Sort(texts)
	return texts
}

// The refusal of a write: a transport that failed says nothing of whether the
// server did it.
func sidecarTeamWriteError(err error) error {
	if refusal := sidecarTeamErrorOf(err); refusal != nil && (refusal.code == SidecarTeamErrorFailed || refusal.code == sidecarTeamCodeAmbiguous) {
		return &sidecarTeamError{code: SidecarTeamErrorUnknown, message: refusal.message}
	}
	return err
}

// Refuses a write where the Team now acts for another Api than this view's.
func (self *sidecarTeamCoreSource) bound() error {
	if self.team.currentApi() != self.api {
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	return nil
}

// See sidecarTeamPeopleSource.
func (self *sidecarTeamCoreSource) removePerson(ctx context.Context, memberId string, planId string, losesKeys bool) (*sidecarTeamRemovalOutcome, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	if self.signsNothing() {
		// the server's denial alone would leave them in what the devices trust
		return nil, &sidecarTeamError{code: SidecarTeamNotHere}
	}
	answer := &sidecarTeamRemoveAnswer{}
	err := self.call(self.team.RemoveMember, &struct {
		MemberId    string `json:"member_id"`
		PlanId      string `json:"plan_id,omitempty"`
		LoseInboxes bool   `json:"lose_inboxes,omitempty"`
	}{MemberId: memberId, PlanId: planId, LoseInboxes: losesKeys}, answer)
	if !answer.Denied && !answer.DeniedAlready {
		return nil, sidecarTeamWaitsError(answer, sidecarTeamWriteError(err))
	}
	return sidecarTeamRemovalOutcomeOf(answer), err
}

// The refusal err with what the server offers of a removal that waits.
func sidecarTeamWaitsError(answer *sidecarTeamRemoveAnswer, err error) error {
	refusal := sidecarTeamErrorOf(err)
	if refusal == nil || !answer.CanSuspend && len(answer.UnsignedMemberIds) == 0 {
		return err
	}
	waits := *refusal
	waits.canSuspend = answer.CanSuspend
	for _, memberId := range answer.UnsignedMemberIds {
		if memberId != nil {
			waits.unsignedMemberIds = append(waits.unsignedMemberIds, memberId.String())
		}
	}
	return &waits
}

// See sidecarTeamSuspensionSource. The server's alone, so any device may.
func (self *sidecarTeamCoreSource) setSuspended(ctx context.Context, memberId string, suspended bool) error {
	if err := self.bound(); err != nil {
		return err
	}
	act := self.team.RestoreMember
	if suspended {
		act = self.team.SuspendMember
	}
	return sidecarTeamWriteError(self.call(act, &struct {
		MemberId string `json:"member_id"`
	}{MemberId: memberId}, &sidecarTeamSuspendAnswer{}))
}

// What a removal that the server denied did.
func sidecarTeamRemovalOutcomeOf(answer *sidecarTeamRemoveAnswer) *sidecarTeamRemovalOutcome {
	outcome := &sidecarTeamRemovalOutcome{
		signature:        SidecarTeamSignatureNone,
		endedDeviceCount: answer.DeactivatedClientCount,
		endedKeyCount:    answer.RevokedAuthKeyCount + answer.DeletedApiKeyCount,
		keyStillAdmits:   answer.BundleStillAdmits,
	}
	if revocation := answer.Revocation; revocation != nil {
		switch {
		case revocation.Pending:
			outcome.signature = SidecarTeamSignaturePending
		case revocation.ProposalId != "":
			outcome.signature = SidecarTeamSignatureProposed
		default:
			outcome.signature = SidecarTeamSignatureDone
		}
	}
	return outcome
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) add(ctx context.Context, asked *sidecarTeamAsked) (*sidecarTeamMade, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	switch asked.way {
	case SidecarTeamWayInvite:
		return self.addInvite(ctx, asked)
	case SidecarTeamWayOauthClient:
		answer := &sidecarTeamOauthClientAnswer{}
		if err := self.call(self.team.CreateOauthClient, &struct {
			Scopes []string `json:"scopes"`
		}{Scopes: asked.scopes}, answer); err != nil {
			return nil, sidecarTeamWriteError(err)
		}
		return &sidecarTeamMade{secret: newSidecarTeamSecret([]byte(answer.ClientSecret)), clientId: answer.ClientId}, nil
	}
	tagIds, err := self.keyTagIds(ctx, asked.keyRole)
	if err != nil {
		return nil, err
	}
	answer := &sidecarTeamKeyMadeAnswer{}
	if err := self.call(self.team.CreateAuthKey, &struct {
		DurationSeconds int64    `json:"duration_seconds"`
		MaxUses         int64    `json:"max_uses"`
		Tags            []string `json:"tags,omitempty"`
		Ephemeral       bool     `json:"ephemeral,omitempty"`
		PreApproved     bool     `json:"pre_approved,omitempty"`
		Name            string   `json:"name,omitempty"`
	}{DurationSeconds: asked.expireSeconds, MaxUses: asked.uses, Tags: tagIds, Ephemeral: asked.ephemeral, PreApproved: asked.preApproved, Name: asked.keyName}, answer); err != nil {
		return nil, sidecarTeamWriteError(err)
	}
	return &sidecarTeamMade{secret: newSidecarTeamSecret([]byte(answer.AuthKey)), expireMillis: answer.ExpireMillis, nameUnsaved: answer.NameUnsaved != ""}, nil
}

// CreateAuthKey's answer, as the page reads it.
type sidecarTeamKeyMadeAnswer struct {
	sidecarTeamRefusal
	AuthKey      string `json:"auth_key,omitempty"`
	ExpireMillis int64  `json:"expire_millis,omitempty"`
	// why the key has no name though one was asked for
	NameUnsaved string `json:"name_unsaved,omitempty"`
}

// An invitation from the person's membership. It is sent once, whatever refused
// it: one that a busy lock refused is the person's to send again.
func (self *sidecarTeamCoreSource) addInvite(ctx context.Context, asked *sidecarTeamAsked) (*sidecarTeamMade, error) {
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if credential.memberId == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	memberId := credential.memberId.String()
	request := &struct {
		Email      string `json:"email"`
		Role       string `json:"role"`
		ExpireDays int64  `json:"expire_days"`
	}{Email: asked.email, Role: asked.role, ExpireDays: asked.expireDays}
	answer := &sidecarTeamInviteAnswer{}
	err := self.call(func(requestJson string) (string, error) {
		return self.inviteFor(memberId, requestJson)
	}, request, answer)
	if err != nil {
		return nil, sidecarTeamWriteError(err)
	}
	return &sidecarTeamMade{secret: newSidecarTeamSecret([]byte(self.api.teamInviteLink(answer.Invite))), expireMillis: answer.ExpireMillis}, nil
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) end(ctx context.Context, way string, id string, delegationId string) (bool, error) {
	if err := self.bound(); err != nil {
		return false, err
	}
	if way == SidecarTeamWayOauthClient {
		return false, sidecarTeamWriteError(self.call(self.team.RevokeOauthClient, &struct {
			OauthClientId string `json:"oauth_client_id"`
		}{OauthClientId: id}, &sidecarTeamOauthClientAnswer{}))
	}
	answer := &sidecarTeamAuthKeyRevokeAnswer{}
	err := self.call(self.team.RevokeAuthKey, &struct {
		AuthKeyId    string `json:"auth_key_id,omitempty"`
		DelegationId string `json:"delegation_id,omitempty"`
	}{AuthKeyId: id, DelegationId: delegationId}, answer)
	return answer.BundleStillAdmits, sidecarTeamWriteError(err)
}

// One action on a domain, with the domain as it is after.
func (self *sidecarTeamCoreSource) domainAct(domain string, act func(requestJson string) (string, error)) (*sidecarTeamDomainAnswer, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	answer := &sidecarTeamDomainAnswer{}
	err := self.call(act, &struct {
		Domain string `json:"domain"`
	}{Domain: domain}, answer)
	return answer, sidecarTeamWriteError(err)
}

// See sidecarTeamDomainsSource.
func (self *sidecarTeamCoreSource) addDomain(ctx context.Context, domain string) error {
	_, err := self.domainAct(domain, self.team.AddDomain)
	return err
}

// See sidecarTeamDomainsSource.
func (self *sidecarTeamCoreSource) checkDomain(ctx context.Context, domain string) (bool, error) {
	answer, err := self.domainAct(domain, self.team.VerifyDomain)
	if err != nil {
		return false, err
	}
	// a domain that holds stays verified while its record is gone for a time
	return answer.Domain != nil && answer.Domain.Verified && answer.Domain.FailMillis == 0, nil
}

// See sidecarTeamDomainsSource.
func (self *sidecarTeamCoreSource) removeDomain(ctx context.Context, domain string) error {
	_, err := self.domainAct(domain, self.team.RemoveDomain)
	return err
}

// See sidecarTeamSignInSource.
func (self *sidecarTeamCoreSource) connectProvider(ctx context.Context, asked *sidecarTeamProviderAsked) error {
	if err := self.bound(); err != nil {
		return err
	}
	return sidecarTeamWriteError(self.call(self.team.AddIdp, &struct {
		Issuer       string `json:"issuer"`
		ClientId     string `json:"client_id"`
		ClientAuth   string `json:"client_auth"`
		ClientSecret string `json:"client_secret,omitempty"`
	}{Issuer: asked.issuer, ClientId: asked.clientId, ClientAuth: asked.auth, ClientSecret: asked.secret.text()}, &sidecarTeamIdpAnswer{}))
}

// See sidecarTeamSignInChanger.
func (self *sidecarTeamCoreSource) renewSecret(ctx context.Context, providerId string, secret *sidecarTeamSecret) error {
	if err := self.bound(); err != nil {
		return err
	}
	return sidecarTeamWriteError(self.call(self.team.SetIdpSecret, &struct {
		IdpId        string `json:"idp_id"`
		ClientSecret string `json:"client_secret"`
	}{IdpId: providerId, ClientSecret: secret.text()}, &sidecarTeamIdpChangeAnswer{}))
}

// See sidecarTeamSignInChanger.
func (self *sidecarTeamCoreSource) planRemoveProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	return self.providerRemoval(self.team.PlanRemoveIdp, providerId)
}

// See sidecarTeamSignInChanger.
func (self *sidecarTeamCoreSource) removeProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	effect, err := self.providerRemoval(self.team.RemoveIdp, providerId)
	return effect, sidecarTeamWriteError(err)
}

func (self *sidecarTeamCoreSource) providerRemoval(call func(requestJson string) (string, error), providerId string) (*sidecarTeamProviderEffect, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	answer := &sidecarTeamIdpRemoveAnswer{}
	if err := self.call(call, &struct {
		IdpId string `json:"idp_id"`
	}{IdpId: providerId}, answer); err != nil {
		return nil, err
	}
	return sidecarTeamProviderEffectOf(answer), nil
}

// What a provider's removal does, as the page of the sign-in has it.
func sidecarTeamProviderEffectOf(answer *sidecarTeamIdpRemoveAnswer) *sidecarTeamProviderEffect {
	effect := &sidecarTeamProviderEffect{
		openCount: int64(answer.OpenCount), boundedCount: int64(answer.BoundedCount), overCount: int64(answer.OverCount), endsSync: answer.ScimRemoved,
	}
	for _, member := range answer.Members {
		if member != nil && member.Access == sidecarTeamIdpAccessOpen && member.MemberId != nil {
			effect.open = append(effect.open, SidecarTeamOpenPerson{MemberId: member.MemberId.String(), Email: sidecarViewLine(member.Email), RoleId: member.Role})
		}
	}
	return effect
}

// See sidecarTeamSignInChanger.
func (self *sidecarTeamCoreSource) setRequired(ctx context.Context, required bool) error {
	if err := self.bound(); err != nil {
		return err
	}
	return sidecarTeamWriteError(self.call(self.team.SetSsoRequired, &struct {
		Required bool `json:"required"`
	}{Required: required}, &sidecarTeamIdpChangeAnswer{}))
}

// See sidecarTeamSignInChanger.
func (self *sidecarTeamCoreSource) readmit(ctx context.Context, memberIds []string) (int, error) {
	if err := self.bound(); err != nil {
		return 0, err
	}
	answer := &sidecarTeamIdpChangeAnswer{}
	if err := self.call(self.team.ReadmitMembers, &struct {
		MemberIds []string `json:"member_ids"`
	}{MemberIds: memberIds}, answer); err != nil {
		return 0, sidecarTeamWriteError(err)
	}
	return len(answer.MemberIds), nil
}

// A new bearer of the sync, or none.
func (self *sidecarTeamCoreSource) syncToken(remove bool) (*sidecarTeamScimAnswer, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	answer := &sidecarTeamScimAnswer{}
	if err := self.call(self.team.SetScimToken, &struct {
		Remove bool `json:"remove,omitempty"`
	}{Remove: remove}, answer); err != nil {
		return nil, sidecarTeamWriteError(err)
	}
	return answer, nil
}

// See sidecarTeamSignInSource.
func (self *sidecarTeamCoreSource) newSyncToken(ctx context.Context) (*sidecarTeamSecret, string, error) {
	answer, err := self.syncToken(false)
	if err != nil {
		return nil, "", err
	}
	return newSidecarTeamSecret([]byte(answer.ScimBearer)), answer.ScimUrl, nil
}

// See sidecarTeamSignInSource.
func (self *sidecarTeamCoreSource) turnSyncOff(ctx context.Context) error {
	_, err := self.syncToken(true)
	return err
}

// See sidecarTeamAuditSource.
func (self *sidecarTeamCoreSource) events(ctx context.Context, after int64, count int) ([]*SidecarTeamAuditRow, bool, error) {
	if err := self.bound(); err != nil {
		return nil, false, err
	}
	answer := &sidecarTeamAdminEventsAnswer{}
	if err := self.call(self.team.AdminEvents, &struct {
		After int64 `json:"after,omitempty"`
		Limit int   `json:"limit"`
	}{After: after, Limit: count}, answer); err != nil {
		return nil, false, err
	}
	names, networkId := self.names()
	rows := []*SidecarTeamAuditRow{}
	last := after
	for _, event := range answer.Events {
		if event.Seq <= last {
			return nil, false, &sidecarTeamError{code: SidecarTeamErrorFailed}
		}
		last = event.Seq
		rows = append(rows, sidecarTeamAuditRowOf(event, names, networkId))
	}
	return rows, answer.More, nil
}

// An event of the network networkId as the page shows it, who and what named by
// names.
func sidecarTeamAuditRowOf(event *sidecarTeamAdminEvent, names map[[16]byte]string, networkId *Id) *SidecarTeamAuditRow {
	row := &SidecarTeamAuditRow{
		Key: sidecarTeamAuditKey(event.Seq), Seq: event.Seq, EventMillis: event.EventMillis,
		ActorKindId: event.ActorKind, ActionId: event.Action, TargetKindId: event.TargetKind, ResultId: event.Result,
	}
	row.WordId, row.ResultTold = sidecarTeamAuditWord(event.Action, event.Result)
	row.ResultFailed = !row.ResultTold && sidecarTeamAuditFailures[event.Result]
	if event.ActorId != nil {
		row.ActorId = event.ActorId.String()
		row.ActorName = names[event.ActorId.id]
	}
	if event.TargetId != nil {
		row.TargetId = event.TargetId.String()
		row.TargetName = names[event.TargetId.id]
		row.TargetShown = row.TargetId != row.ActorId && (networkId == nil || event.TargetId.id != networkId.id)
	}
	return row
}

// The addresses of the Team's people that are listed, by their user and member
// ids, and the network's id, nil for none known.
func (self *sidecarTeamCoreSource) names() (names map[[16]byte]string, networkId *Id) {
	names = map[[16]byte]string{}
	if state := self.team.viewStateOf(self.api); state != nil {
		networkId = state.NetworkId
		for _, member := range state.Members {
			if member.Email == "" {
				continue
			}
			names[member.MemberId.id] = member.Email
			if member.UserId != nil {
				names[member.UserId.id] = member.Email
			}
		}
	}
	return names, networkId
}

// One call on the webhooks, with those there are after it.
func (self *sidecarTeamCoreSource) webhookAct(call func() (string, error)) (*sidecarTeamWebhookAnswer, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	answer := &sidecarTeamWebhookAnswer{}
	answerJson, err := call()
	return answer, sidecarTeamAnswerOf(answerJson, err, answer)
}

// See sidecarTeamAuditSource.
func (self *sidecarTeamCoreSource) webhooks(ctx context.Context) ([]SidecarTeamWebhookRow, error) {
	answer, err := self.webhookAct(self.team.AuditWebhooks)
	if err != nil {
		return nil, err
	}
	rows := []SidecarTeamWebhookRow{}
	for _, webhook := range answer.Webhooks {
		rows = append(rows, SidecarTeamWebhookRow{
			Id: webhook.WebhookId.String(), Url: webhook.Url, DeliveredSeq: webhook.DeliveredSeq,
			FailMillis: webhook.FailMillis, NextMillis: webhook.NextMillis,
		})
	}
	return rows, nil
}

// See sidecarTeamAuditSource.
func (self *sidecarTeamCoreSource) addWebhook(ctx context.Context, webhookUrl string) (*sidecarTeamSecret, error) {
	requestJson, err := json.Marshal(&struct {
		Url string `json:"url"`
	}{Url: webhookUrl})
	if err != nil {
		return nil, err
	}
	answer, err := self.webhookAct(func() (string, error) {
		return self.team.AddAuditWebhook(string(requestJson))
	})
	if err != nil {
		return nil, sidecarTeamWriteError(err)
	}
	return newSidecarTeamSecret([]byte(answer.SigningKey)), nil
}

// See sidecarTeamAuditSource.
func (self *sidecarTeamCoreSource) removeWebhook(ctx context.Context, id string) error {
	requestJson, err := json.Marshal(&struct {
		WebhookId string `json:"webhook_id"`
	}{WebhookId: id})
	if err != nil {
		return err
	}
	_, err = self.webhookAct(func() (string, error) {
		return self.team.RemoveAuditWebhook(string(requestJson))
	})
	return sidecarTeamWriteError(err)
}
