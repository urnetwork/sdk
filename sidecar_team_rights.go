//go:build !ios_extension

package sdk

// sidecar_team_rights.go -- which of a team's actions an app offers a person
// (DESIGN-UI.md's Account › Team; DESIGN.md §7.5's roles), in one table for
// every Team screen, with why an action is not offered.
//
// It decides what is shown and nothing else. The server's role gate
// (server/model/network_member_role_model.go, which the table repeats) and the
// core's authority statements (§7.9) decide what is done, and a refusal of
// theirs reaches the screen as its own id.
//
// A role counts when the network's verified config signs it. Where this device
// reads no config, as an app over ur daemon does, the server's word on the role
// is enough to offer what the server or the daemon then decides, and never the
// team's deletion.

// The roles of a team (§7.5), as every answer names them. Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarTeamRoleOwner        = "owner"
	SidecarTeamRoleAdmin        = "admin"
	SidecarTeamRoleNetworkAdmin = "network_admin"
	SidecarTeamRoleItAdmin      = "it_admin"
	SidecarTeamRoleBillingAdmin = "billing_admin"
	SidecarTeamRoleAuditor      = "auditor"
	SidecarTeamRoleMember       = "member"
)

// Why an action is not offered, "" where it is. An app says it beside what is
// off. SidecarViewNotBuilt and SidecarViewUpdateRequired are too.
const (
	// the person's role does not have it
	SidecarTeamNotRole = "role"
	// this device has not verified the person's role yet
	SidecarTeamNotUnsigned = "unsigned"
	SidecarTeamNotOffline  = "offline"
	// the Team did not answer yet, or could not be read
	SidecarTeamNotUnread = "unread"
	// the network is not a team, or the sign-in names no membership of it
	SidecarTeamNotTeam = "not_team"
	// another action of the same kind is running
	SidecarTeamNotBusy = "busy"
	// it needs a device of the network, which signs it, keeps its secret or
	// verified what it reads, and a browser is none: an app does it
	SidecarTeamNotHere = "not_here"
)

// What a person can do with a team.
type sidecarTeamAct int

const (
	sidecarTeamActReadPeople sidecarTeamAct = iota
	sidecarTeamActInvite
	sidecarTeamActRemovePeople
	// admitting another member's device; everyone may admit their own
	sidecarTeamActApproveDevices
	// an auth key for the person's own devices
	sidecarTeamActOwnKeys
	// everyone's keys, and OAuth clients
	sidecarTeamActManageKeys
	// a key with the tags the person owns, which the server decides
	sidecarTeamActTagKeys
	// a key that lets devices in without a question, made and ended: a device of
	// an owner of its tag signs it
	sidecarTeamActLettingKeys
	// what the Team calls a key, which its encrypted settings keep
	sidecarTeamActNameKeys
	sidecarTeamActReadSettings
	// letting in again whom a removed provider left outside, which the server does
	sidecarTeamActReadmit
	sidecarTeamActManageSignIn
	sidecarTeamActManageDomains
	sidecarTeamActReadAudit
	// what this device took from a shortened log
	sidecarTeamActReadDecided
	// the roles and the access rules, which this device holds
	sidecarTeamActReadRules
	sidecarTeamActEditRules
	sidecarTeamActManageWebhooks
	sidecarTeamActBuySeats
	sidecarTeamActDelete
)

// Every act, for the table's tests.
const sidecarTeamActCount = int(sidecarTeamActDelete) + 1

// Whether §7.5 gives role the act.
func sidecarTeamRoleHas(role string, act sidecarTeamAct) bool {
	switch act {
	case sidecarTeamActOwnKeys:
		return sidecarTeamRoleKnown(role)
	case sidecarTeamActReadPeople, sidecarTeamActInvite, sidecarTeamActRemovePeople, sidecarTeamActManageKeys,
		sidecarTeamActNameKeys, sidecarTeamActReadSettings, sidecarTeamActReadmit:
		return role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin
	case sidecarTeamActTagKeys, sidecarTeamActLettingKeys, sidecarTeamActEditRules:
		return role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin || role == SidecarTeamRoleNetworkAdmin
	case sidecarTeamActApproveDevices:
		return role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin || role == SidecarTeamRoleItAdmin
	case sidecarTeamActReadAudit, sidecarTeamActReadRules:
		return sidecarTeamRoleKnown(role) && role != SidecarTeamRoleMember
	case sidecarTeamActBuySeats:
		return role == SidecarTeamRoleOwner || role == SidecarTeamRoleBillingAdmin
	case sidecarTeamActManageSignIn, sidecarTeamActManageDomains, sidecarTeamActManageWebhooks, sidecarTeamActReadDecided,
		sidecarTeamActDelete:
		return role == SidecarTeamRoleOwner
	}
	return false
}

// Whether only a device of the network can do the act: it signs, it keeps the
// secret that lets an invited person in, or it reads the log it verified.
func sidecarTeamActNeedsDevice(act sidecarTeamAct) bool {
	switch act {
	case sidecarTeamActInvite, sidecarTeamActRemovePeople, sidecarTeamActApproveDevices, sidecarTeamActReadRules, sidecarTeamActEditRules,
		sidecarTeamActLettingKeys, sidecarTeamActNameKeys, sidecarTeamActReadDecided:
		return true
	}
	return false
}

// Whether role is one of the seven.
func sidecarTeamRoleKnown(role string) bool {
	switch role {
	case SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin,
		SidecarTeamRoleBillingAdmin, SidecarTeamRoleAuditor, SidecarTeamRoleMember:
		return true
	}
	return false
}

// What is known of the person in the network, which says what an app offers.
type sidecarTeamStanding struct {
	// the sign-in names a membership of a team
	member bool
	role   string
	// the network's verified config signs role
	roleSigned bool
	// this device reads a verified config, so an unsigned role is one it has
	// not verified yet
	readsConfig bool
	// this is a browser that signs nothing for the network
	signsNothing bool
	offline      bool
	// the sign-in names no membership, and nothing says that the network is a
	// team: it is the person's own
	personal bool
	// the network's plan was read, so that it is known to be no team
	planRead bool
}

// The person's role as it may be told: one of the seven, and on a device that
// reads the config only the one it signs. "" for none.
func (self *sidecarTeamStanding) shownRole() string {
	if !self.member || !sidecarTeamRoleKnown(self.role) || self.readsConfig && !self.roleSigned {
		return ""
	}
	return self.role
}

// Whether the person sees that the act exists, on a device with a connection or
// without: a role that has not got it is not shown it. A browser says of an
// invite that an app makes it, beside the ways to add that it has.
func (self *sidecarTeamStanding) sees(act sidecarTeamAct) bool {
	switch self.not(act) {
	case "", SidecarTeamNotOffline:
		return true
	case SidecarTeamNotHere:
		return act == sidecarTeamActInvite
	}
	return false
}

// Why the act is not offered, "" where it is.
func (self *sidecarTeamStanding) not(act sidecarTeamAct) string {
	switch {
	case !self.member && self.personal && act == sidecarTeamActManageDomains:
		// the one act that is not a team's alone: every plan has its own domains,
		// which the server lets the network's owner change
		switch {
		case !self.planRead:
			return SidecarTeamNotUnread
		case self.offline:
			return SidecarTeamNotOffline
		}
		return ""
	case !self.member:
		return SidecarTeamNotTeam
	case self.role == "":
		return SidecarTeamNotUnread
	case !sidecarTeamRoleKnown(self.role):
		return SidecarTeamNotRole
	case !self.roleSigned && (self.readsConfig || act == sidecarTeamActDelete) && act != sidecarTeamActOwnKeys:
		// every member has its own keys, whatever its role
		return SidecarTeamNotUnsigned
	case !sidecarTeamRoleHas(self.role, act):
		return SidecarTeamNotRole
	case self.signsNothing && sidecarTeamActNeedsDevice(act):
		return SidecarTeamNotHere
	case self.offline:
		return SidecarTeamNotOffline
	}
	return ""
}
