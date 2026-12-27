//go:build !ios_extension

package sdk

// sidecar_account_sign_in_pages.go -- the pages that show or change the account or the Team, or let a device into its
// network. The server answers only the account's own sign-in there, never a device's. An app that keeps that sign-in for its
// session alone, as the desktops do since other programs of the same user could read it, asks for it in the page's place
// while its host says NeedsAccountSignIn, once until it ends. Everything else works by this device's own client.
//
// What costs money asks by itself, at the press (sidecar_compute_account_sign_in.go).

import "slices"

const (
	// Keep these untyped so gomobile exports them on every app platform. They are the desktops' names of the pages.

	SidecarPageTeam             = "TM1"
	SidecarPageTeamAdd          = "TM2"
	SidecarPageTeamWaiting      = "TM3"
	SidecarPageTeamAuthKeys     = "TM4"
	SidecarPageTeamRoles        = "TM5"
	SidecarPageTeamRules        = "TM7"
	SidecarPageTeamSignIn       = "TM8"
	SidecarPageTeamDomains      = "TM9"
	SidecarPageTeamPlan         = "A4"
	SidecarPageTeamNetworks     = "team_networks"
	SidecarPageTeamPeople       = "team_people"
	SidecarPageTeamInvites      = "team_invites"
	SidecarPageTeamJoin         = "team_join"
	SidecarPageTeamAsk          = "team_ask"
	SidecarPageTeamRoleEdit     = "team_role_edit"
	SidecarPageTeamRoleRights   = "team_role_rights"
	SidecarPageTeamGroup        = "team_group"
	SidecarPageTeamOauthClients = "team_oauth_clients"
	SidecarPageTeamAudit        = "team_audit"
	SidecarPageTeamWebhooks     = "team_webhooks"
	SidecarPageConnectedApps    = "A5"
	SidecarPageDeviceApproval   = "device_approval"
	SidecarPageSetUp            = "set_up"
	SidecarPageStorageRestore   = "storage_restore"
	SidecarPageTakeBack         = "take_back"
)

var sidecarAccountSignInPages = []string{
	SidecarPageTeam, SidecarPageTeamAdd, SidecarPageTeamWaiting, SidecarPageTeamAuthKeys, SidecarPageTeamRoles, SidecarPageTeamRules,
	SidecarPageTeamSignIn, SidecarPageTeamDomains, SidecarPageTeamPlan, SidecarPageTeamNetworks, SidecarPageTeamPeople,
	SidecarPageTeamInvites, SidecarPageTeamJoin, SidecarPageTeamAsk, SidecarPageTeamRoleEdit, SidecarPageTeamRoleRights,
	SidecarPageTeamGroup, SidecarPageTeamOauthClients, SidecarPageTeamAudit, SidecarPageTeamWebhooks, SidecarPageConnectedApps,
	SidecarPageDeviceApproval, SidecarPageSetUp, SidecarPageStorageRestore, SidecarPageTakeBack,
}

// Whether the page pageId needs the account's own sign-in, a SidecarPage* value. No for any other page.
func SidecarPageAsksAccountSignIn(pageId string) bool {
	return slices.Contains(sidecarAccountSignInPages, pageId)
}
