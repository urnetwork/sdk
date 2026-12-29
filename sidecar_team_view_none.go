//go:build !ios_extension && (sidecar_http || (js && sidecar_page))

package sdk

// sidecar_team_view_none.go -- the Team screens' sources where no sidecar and no
// Team route is linked: every read answers not_built, so the screens draw what
// the design has for a surface that is not there. ur.io's page Worker reads the
// roles and the access rules, and nothing else of a Team
// (sidecar_team_access_source_page.go).

import (
	"context"
	"time"
)

type sidecarTeamNoSource struct{}

func errSidecarTeamNotBuilt() error {
	return &sidecarTeamError{code: SidecarViewNotBuilt}
}

func (self *sidecarTeamNoSource) listen(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarTeamNoSource) facts() (*sidecarTeamFacts, time.Time) {
	return &sidecarTeamFacts{refused: &sidecarTeamError{code: SidecarViewNotBuilt}}, time.Unix(0, 0)
}

func (self *sidecarTeamNoSource) refresh() {
}

func (self *sidecarTeamNoSource) listenWaiting(waiting func(count int64)) Sub {
	return newSub(func() {})
}

func (self *sidecarTeamNoSource) listenChecking(changed func(checking *SidecarTeamChecking)) Sub {
	return newSub(func() {})
}

func (self *sidecarTeamNoSource) decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) networks(ctx context.Context) (sidecarTeamNetworks, error) {
	return sidecarTeamNetworks{}, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) switchNetwork(ctx context.Context, networkId string) (sidecarTeamSwitched, error) {
	return sidecarTeamSwitched{}, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) repairSignIn(ctx context.Context, networkId string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) owns(ctx context.Context, target sidecarTeamTarget) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) deleteTeam(ctx context.Context, target sidecarTeamTarget) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) leaveTeam(ctx context.Context, target sidecarTeamTarget) error {
	return errSidecarTeamNotBuilt()
}

// See sidecarTeamLeaveSource.
func (self *sidecarTeamNoSource) teamLeft(target sidecarTeamTarget) {}

func (self *sidecarTeamNoSource) holdSignIn() (release func()) {
	return func() {}
}

func (self *sidecarTeamNoSource) stillIn(ctx context.Context, target sidecarTeamTarget) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) charges(ctx context.Context, memberId string) (*sidecarTeamChargesNow, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) setCharges(ctx context.Context, memberId string, allowed bool) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) setOwnKeys(ctx context.Context, allowed bool) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) listenOwnKeys(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarTeamNoSource) people(ctx context.Context, after string) (*sidecarTeamPeoplePage, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planRemoval(ctx context.Context, memberId string) (*sidecarTeamRemovalPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) removePerson(ctx context.Context, memberId string, planId string, losesKeys bool) (*sidecarTeamRemovalOutcome, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) setSuspended(ctx context.Context, memberId string, suspended bool) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) listenAdmissions(changed func(admissions []sidecarTeamAdmission)) Sub {
	return newSub(func() {})
}

func (self *sidecarTeamNoSource) admitted(ctx context.Context, sidecarId string) bool {
	return false
}

func (self *sidecarTeamNoSource) admissions(ctx context.Context) ([]sidecarTeamAdmission, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) approve(ctx context.Context, admission *sidecarTeamAdmission) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) refuse(ctx context.Context, sidecarId string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) bills(ctx context.Context) (*sidecarTeamBills, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) add(ctx context.Context, asked *sidecarTeamAsked) (*sidecarTeamMade, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) seeRulesTaken(ctx context.Context, version uint64) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string) (*sidecarTeamRulesPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) saveRules(ctx context.Context, edits []*sidecarTeamRulesEdit, members map[string]string, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) turnRolesOn(ctx context.Context, digest string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) ruleWords(kind string, fieldId string) []string {
	return nil
}

func (self *sidecarTeamNoSource) rulePart(kind string, fieldId string, text string) (string, *SidecarTeamRuleProblem) {
	return "", &SidecarTeamRuleProblem{FieldId: fieldId, ReasonId: SidecarTeamRuleProblemOther}
}

func (self *sidecarTeamNoSource) checkRule(kind string, fields *sidecarTeamRuleFields) *SidecarTeamRuleProblem {
	return &SidecarTeamRuleProblem{ReasonId: SidecarTeamRuleProblemOther}
}

func (self *sidecarTeamNoSource) planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) oneOwner(ctx context.Context) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) projectCount(ctx context.Context) (int64, error) {
	return 0, errSidecarViewUnavailable
}

func (self *sidecarTeamNoSource) agentCount(ctx context.Context) (int64, error) {
	return 0, errSidecarViewUnavailable
}

func (self *sidecarTeamNoSource) waitingChanges(ctx context.Context) (int64, error) {
	return 0, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) letsInReason(ctx context.Context) string {
	return SidecarViewNotBuilt
}

func (self *sidecarTeamNoSource) end(ctx context.Context, way string, id string, delegationId string) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) addDomain(ctx context.Context, domain string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) checkDomain(ctx context.Context, domain string) (bool, error) {
	return false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) removeDomain(ctx context.Context, domain string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) connectProvider(ctx context.Context, asked *sidecarTeamProviderAsked) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) renewSecret(ctx context.Context, providerId string, secret *sidecarTeamSecret) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) planRemoveProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) removeProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) setRequired(ctx context.Context, required bool) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) readmit(ctx context.Context, memberIds []string) (int, error) {
	return 0, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) makeKey(ctx context.Context, next bool) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) useKey(ctx context.Context, keyId string) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) newSyncToken(ctx context.Context) (*sidecarTeamSecret, string, error) {
	return nil, "", errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) turnSyncOff(ctx context.Context) error {
	return errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) events(ctx context.Context, after int64, count int) ([]*SidecarTeamAuditRow, bool, error) {
	return nil, false, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) webhooks(ctx context.Context) ([]SidecarTeamWebhookRow, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) addWebhook(ctx context.Context, webhookUrl string) (*sidecarTeamSecret, error) {
	return nil, errSidecarTeamNotBuilt()
}

func (self *sidecarTeamNoSource) removeWebhook(ctx context.Context, id string) error {
	return errSidecarTeamNotBuilt()
}
