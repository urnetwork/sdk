//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_page_js.go -- a Team on ur.io. The page has no core, so its Team
// is the server's: the calls of sidecar_team_actions.go with the person's own
// sign-in, under the names that sdk.wasm opens a controller by. A role is the
// server's word, which says what is offered; the server decides what is done.
//
// What a member device signs or keeps is not here. A removal, an invite and the
// approval of a waiting device are refused before anything is sent: a browser
// that is a device of the Team does the first two in the key origin's own sheet
// (sidecar_team_sheet_view_controller_page.go). So is the deletion of the Team,
// which the role that the config signs is asked for. The
// roles and the access rules are read from the log that a member device
// verified, so their rows are left out.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// Opens Team.
func (self *Api) OpenSidecarTeamViewController() *SidecarTeamViewController {
	return newSidecarTeamViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self))
}

// Opens "Leave the Team", which the person's own sign-in sends.
func (self *Api) OpenSidecarTeamLeaveViewController() *SidecarTeamLeaveViewController {
	return newSidecarTeamLeaveViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self))
}

// Confirm for the page, which reads in the snapshot that the person left and
// ends the sign-in then.
func (self *SidecarTeamLeaveViewController) ConfirmLeave(id int64) {
	self.Confirm(id, nil)
}

// Opens Team > People.
func (self *Api) OpenSidecarTeamPeopleViewController() *SidecarTeamPeopleViewController {
	return newSidecarTeamPeopleViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self))
}

// Opens Team > Add.
func (self *Api) OpenSidecarTeamAddViewController() *SidecarTeamAddViewController {
	return newSidecarTeamAddViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self), defaultSidecarTeamAddSettings())
}

// Opens the Team's open invites.
func (self *Api) OpenSidecarTeamInvitesViewController() *SidecarTeamInvitesViewController {
	return newSidecarTeamInvitesViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self))
}

// Opens Team > Sign-in.
func (self *Api) OpenSidecarTeamSignInViewController() *SidecarTeamSignInViewController {
	return newSidecarTeamSignInViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self), defaultSidecarTeamSignInSettings())
}

// Opens Team > Domains.
func (self *Api) OpenSidecarTeamDomainsViewController() *SidecarTeamDomainsViewController {
	return newSidecarTeamDomainsViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self), defaultSidecarTeamDomainsSettings())
}

// Opens Team > Audit log.
func (self *Api) OpenSidecarTeamAuditViewController() *SidecarTeamAuditViewController {
	return newSidecarTeamAuditViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self), defaultSidecarTeamAuditSettings())
}

// Opens Team > Billing.
func (self *Api) OpenSidecarTeamBillingViewController() *SidecarTeamBillingViewController {
	return newSidecarTeamBillingViewController(self.ctx, newSidecarTeamViewSource(nil, self), newSidecarViewPersonMember(nil, self))
}

// Whom the server lists in the Team, for the page's Worker to tell whose removal nobody signed yet: when the read of the list
// began, in Unix milliseconds, and the ids, parted by spaces. The page passes it on (SidecarTeamPeopleViewController.SayListed).
// "" for a Team of more than one page, as in the apps, and while the list is not known.
func (self *SidecarTeamViewController) ListedMembers() string {
	source, ok := self.source.(*sidecarTeamCoreSource)
	if !ok {
		return ""
	}
	state := source.team.viewStateOf(source.api)
	if state == nil || !state.Team || !state.SignedIn || state.MembersMore || slices.ContainsFunc(state.Unavailable, func(unavailable *sidecarTeamUnavailable) bool {
		return unavailable.Part == sidecarTeamPartMembers || unavailable.Part == sidecarTeamPartNetwork
	}) {
		return ""
	}
	listed := []string{strconv.FormatInt(state.ReadMillis, 10)}
	for _, member := range state.Members {
		listed = append(listed, member.MemberId.String())
	}
	return strings.Join(listed, " ")
}

func errSidecarTeamNotBuilt() error {
	return &sidecarTeamError{code: SidecarViewNotBuilt}
}

// The view ends with the sign-in it opened under.
func newSidecarViewPersonMember(owner *Sidecar, api *Api) sidecarViewMember {
	return newSidecarAccountRowsMember(api)
}

// The browser's side of a Team: the network of the page's own sign-in, and
// nothing that a member device knows or signs.
type sidecarTeamPageCore struct {
	sidecarTeamNoCore
	api *Api
}

// See sidecarTeamCore.
func (self *sidecarTeamPageCore) networkId() (connect.Id, bool) {
	return credentialNetworkId(self.api.networkCredential())
}

// See sidecarTeamKeyCore: a page has no config to file a name in.
func (self *sidecarTeamPageCore) authKeyNameRefusal(ctx context.Context) error {
	return errSidecarTeamAuthKeyNames
}

// See sidecarTeamKeyCore: a page has no key to sign a Delegation with.
func (self *sidecarTeamPageCore) preApprovalRefusal(ctx context.Context, tagIds []sidecarTeamId) error {
	return errSidecarTeamPreApproval
}

// The Team of each Api. Every screen of the page reads the one, until its Api
// closes.
var sidecarTeamsOfPage = struct {
	stateLock sync.Mutex
	teams     map[*Api]*SidecarTeam
}{teams: map[*Api]*SidecarTeam{}}

func sidecarTeamOfPage(api *Api) *SidecarTeam {
	sidecarTeamsOfPage.stateLock.Lock()
	defer sidecarTeamsOfPage.stateLock.Unlock()
	team := sidecarTeamsOfPage.teams[api]
	if team == nil {
		team = newSidecarTeam(api.ctx, &sidecarTeamPageCore{api: api}, nil, defaultSidecarTeamSettings())
		sidecarTeamsOfPage.teams[api] = team
		context.AfterFunc(api.ctx, func() {
			sidecarTeamsOfPage.stateLock.Lock()
			defer sidecarTeamsOfPage.stateLock.Unlock()
			delete(sidecarTeamsOfPage.teams, api)
		})
	}
	return team
}

func newSidecarTeamViewSource(owner *Sidecar, api *Api) *sidecarTeamCoreSource {
	return &sidecarTeamCoreSource{
		api:      api,
		team:     sidecarTeamOfPage(api),
		settings: defaultSidecarTeamSourceSettings(),
	}
}

// The signed-in person's own networks as JSON, or a coded refusal
// (sidecar_team_reads.go has the member device's).
func (self *SidecarTeam) Networks() (string, error) {
	return traceWithReturnError(func() (string, error) {
		answer := &sidecarTeamNetworksAnswer{Version: 1}
		result := &teamReadNetworks{}
		ctx, cancel := self.callCtx()
		defer cancel()
		refusal := self.readOwn(ctx, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			return api.teamNetworksFor(ctx, session)
		}, result)
		if refusal == nil && !result.whole() {
			refusal = teamReadMalformed()
		}
		if refusal != nil {
			answer.sidecarTeamRefusal = *refusal
			return sidecarTeamJson(answer)
		}
		answer.Ok, answer.Networks, answer.More, answer.Closed = true, &result.Networks, result.More, result.Closed
		return sidecarTeamJson(answer)
	})
}

// One read that takes a person's own sign-in, never an API key's or a guest's.
func (self *SidecarTeam) readOwn(
	ctx context.Context,
	send func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error),
	result any,
) *sidecarTeamRefusal {
	session, credential, refusal := self.boundNetworkSession()
	if refusal != nil {
		return refusal
	}
	if _, person := teamReadPerson(session.target.byJwt); person == nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: "a person's network sign-in is required"}
	}
	_, refusal = self.callCapturedRoute(ctx, session, credential, send, result)
	return refusal
}

// See sidecar_team_reads.go: a browser asks whenever a Team is signed in.
func (self *SidecarTeam) readsSettings() bool {
	return true
}

// The Team's settings, which the server answers to its Owners and Admins alone.
// They are read again with each read of the Team. One that the server refuses,
// and another sign-in, take them off the screen.
func (self *SidecarTeam) prepareSettings(ctx context.Context, api *Api, expectedJwt string, state *sidecarTeamState) func() *sidecarTeamRefusal {
	signIn := sidecarTeamSignInOf(api)
	return func() *sidecarTeamRefusal {
		result := &teamReadSettings{}
		if refusal := self.readOwn(ctx, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			if session.target.byJwt != expectedJwt {
				return nil, errApiRequestFailed
			}
			return api.teamSettingsFor(ctx, session)
		}, result); refusal != nil {
			return refusal
		}
		if !result.project(state) {
			return teamReadMalformed()
		}
		state.current = func() bool { return self.currentApi() == api && sidecarTeamSignInOf(api) == signIn }
		return nil
	}
}

// Nothing of a mail domain's records is reviewed here.
type sidecarTeamMailPolicyReview struct{}

type sidecarTeamGuidedReview struct{}

// See sidecarTeamCoreSource: this build reads no config.
func (self *sidecarTeamCoreSource) readsConfig() bool {
	return false
}

func (self *sidecarTeamCoreSource) signsNothing() bool {
	return true
}

// The browser says nothing of its connection here: a read that fails does.
func (self *sidecarTeamCoreSource) offline() bool {
	return false
}

func (self *sidecarTeamCoreSource) membersFor(ctx context.Context, memberId string, requestJson string) (string, error) {
	return self.team.members(ctx, requestJson, &memberId)
}

func (self *sidecarTeamCoreSource) inviteFor(memberId string, requestJson string) (string, error) {
	return self.team.InviteForMember(memberId, requestJson)
}

// See sidecarTeamOverviewSource. Only a signed Owner deletes a Team.
func (self *sidecarTeamCoreSource) owns(ctx context.Context, target sidecarTeamTarget) error {
	return errSidecarTeamNotBuilt()
}

// See sidecarTeamOverviewSource. How many devices wait is not known here.
func (self *sidecarTeamCoreSource) listenWaiting(waiting func(count int64)) Sub {
	return newSub(func() {})
}

// See sidecarTeamOverviewSource: no log is checked here.
func (self *sidecarTeamCoreSource) listenChecking(changed func(checking *SidecarTeamChecking)) Sub {
	return newSub(func() {})
}

// See sidecarTeamAuditSource: nor does this page stand on a shortened one.
func (self *sidecarTeamCoreSource) decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamAccessSource. The roles and the access rules are what a member
// device verified, and never the server's word.
func (self *sidecarTeamCoreSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamCoreSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	return errSidecarTeamNotBuilt()
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) seeRulesTaken(ctx context.Context, version uint64) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error {
	return errSidecarTeamNotBuilt()
}

// A member device signs an own role's rights.
func (self *sidecarTeamCoreSource) planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) turnRolesOn(ctx context.Context, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) ruleWords(kind string, fieldId string) []string {
	return nil
}

func (self *sidecarTeamCoreSource) rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem) {
	return "", &SidecarTeamRuleProblem{FieldId: fieldId, ReasonId: SidecarTeamRuleProblemOther}
}

func (self *sidecarTeamCoreSource) checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem {
	return &SidecarTeamRuleProblem{ReasonId: SidecarTeamRuleProblemOther}
}

// A member device signs a role and another admin's change.
func (self *sidecarTeamCoreSource) planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) oneOwner(ctx context.Context) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamCoreSource) projectCount(ctx context.Context) (int64, error) {
	return 0, errSidecarViewUnavailable
}

func (self *sidecarTeamCoreSource) agentCount(ctx context.Context) (int64, error) {
	return 0, errSidecarViewUnavailable
}

func (self *sidecarTeamCoreSource) waitingChanges(ctx context.Context) (int64, error) {
	return 0, errSidecarTeamNotBuilt()
}

// See sidecarTeamAddSource: a key's roles are the policy's tags, which the page brings (SetKeyTag).
func (self *sidecarTeamCoreSource) keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error) {
	return []*sidecarTeamKeyRole{}, nil
}

// Before a tag's id: a role that the page brought, in the form's KeyRole.
const sidecarTeamPageTagKey = "tag-id:"

// The role of a key's devices, by the server's id of the policy's tag, as this browser's own device verified it (the page
// Worker's teamKeys); tagId "" for the person's own devices. name is what the page draws. The server decides whether this
// person may give it, and a device that is added with the key waits for a person like any other.
func (self *SidecarTeamAddViewController) SetKeyTag(id int64, tagId string, name string) {
	tagId = idDigitsOf(tagId)
	self.edit(id, func(form *sidecarTeamAddForm) {
		switch {
		case tagId == "":
			form.asked.keyRole = nil
		case sidecarTeamWayTakesRole(form.asked.way) && sidecarTeamTagIdValid(tagId):
			// the browser's own device offers only what this person may give
			form.asked.keyRole = &sidecarTeamKeyRole{key: sidecarTeamPageTagKey + tagId, name: name, tagId: tagId, owned: true}
		}
	})
}

// See sidecarTeamAddSource: only a device of the network signs what lets others in.
func (self *sidecarTeamCoreSource) letsInReason(ctx context.Context) string {
	return SidecarTeamNotHere
}

// See sidecar_team_access_source.go. The server knows a role by its tag's id.
func (self *sidecarTeamCoreSource) keyTagIds(ctx context.Context, chosen *sidecarTeamKeyRole) ([]string, error) {
	if chosen == nil {
		return nil, nil
	}
	return []string{chosen.tagId}, nil
}

// See sidecarTeamAskSource: a browser asks for no device.
func (self *sidecarTeamCoreSource) wholeInvite(invite string) bool {
	return false
}

// See sidecarTeamAskSource.
func (self *sidecarTeamCoreSource) askDevice(ctx context.Context) (*sidecarTeamAskDevice, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamAskSource.
func (self *sidecarTeamCoreSource) ask(ctx context.Context, invite string) error {
	return errSidecarTeamNotBuilt()
}

// See sidecarTeamOverviewSource. A browser that is no device of the network reads no rules and signs none.
func (self *sidecarTeamCoreSource) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	return &sidecarTeamOwnKeysNow{absent: true}, nil
}

func (self *sidecarTeamCoreSource) setOwnKeys(ctx context.Context, allowed bool) error {
	return errSidecarTeamNotBuilt()
}

// The browser that made the invite keeps what it has of it in the key origin, where it opens nothing without the server's
// word.
func (self *sidecarTeamCoreSource) forgetInvite(ctx context.Context, inviteId *Id) {}

func (self *sidecarTeamCoreSource) listenOwnKeys(changed func()) Sub {
	return newSub(func() {})
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) listenAdmissions(changed func(admissions []sidecarTeamAdmission)) Sub {
	return newSub(func() {})
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) admissions(ctx context.Context) ([]sidecarTeamAdmission, error) {
	return nil, errSidecarTeamNotBuilt()
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) approve(ctx context.Context, admission *sidecarTeamAdmission) error {
	return errSidecarTeamNotBuilt()
}

// A browser that is no device of the network has no admissions, and so none that signs others out.
func (self *SidecarTeamWaitingRequest) setSignsOut(admission *sidecarTeamAdmission) {
	self.SignsOutBrowsers = &SidecarTeamSignedOutBrowserList{}
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) refuse(ctx context.Context, sidecarId string) error {
	return errSidecarTeamNotBuilt()
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) admitted(ctx context.Context, sidecarId string) bool {
	return false
}
