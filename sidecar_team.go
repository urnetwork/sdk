//go:build !ios_extension && (!js || !sidecar_page)

// The Account and Team screens' view controller (DESIGN-UI.md's A1's Team row, A3, A4, TM1 to TM4, TM8 and TM9, and
// B17's invitation; DESIGN.md §7.5-§7.11, §7.17; UI-HANDOFF.md section 5.4's sdk-team-surface): Team(), made once per
// Sidecar, over the server's team routes (api_team.go) with the network credential of the Api the app sets, the
// person's own sign-in and never the sidecar role's token (I-6), and over the member device's side (sidecar_team_core.go)
// for what only a member device holds: the role the network's verified config signs and a removal's MemberRevoke.
// Every structure is JSON text, as gomobile binds strings, int64, bool, errors and listener interfaces alone.
//
//	SetApi(api)               the Api whose network credential the calls carry: the app's device's, which keeps the
//	                          sign-in beside its client token, or its network space's before a device starts. Every
//	                          call reads its credential when it runs, so a sign-out or a new sign-in takes effect at once
//	Networks()                the person's own memberships for A3's switcher, from GET /account/networks: each network's
//	                          id, name, role and tier (sidecar_team_reads.go)
//	State()                   the team as last read, at once and never waiting on the network: the network and its name,
//	                          whether it is a team (the credential names a membership), the person's member, the tier
//	                          (the plan), the person's role and whether the config signs it, the people (the first page,
//	                          with members_more), the removals whose MemberRevoke is owed, the devices, the auth keys,
//	                          the OAuth clients, the domains and the network's DNS, and each part that could not be read
//	                          with its code; for a signed Owner or Admin on a local enrollment, also the team's settings
//	                          from GET /network/team-settings (the IdPs, SCIM on or off, every domain with its TXT
//	                          record, and the seats paid and used), else the IdP and SCIM as this session's actions left
//	                          them; for a network that is no team, every domain with its TXT record from
//	                          GET /network/domains, for its owner. It carries no credential: no bearer, key or secret an action answered
//	Refresh()                 reads every part again in the background; the listeners hear a change
//	AddListener(listener)     OnTeamChanged once a read differs from the one before: after Refresh, an action, a new
//	                          Api, the Sidecar's member_added, member_removed and approval_pending events, and every
//	                          RefreshInterval while a listener is held; on a Go thread, so hop to the UI's
//
// The actions (sidecar_team_actions.go) each run one route, or for a removal the route and then the MemberRevoke, and
// answer {"ok": true, ...} with what the route answered, or {"ok": false, "code", "message"} for a refusal, the code
// one of the sidecarTeamCode values or a route's own (team-create's already_team, not_owner and rate_limited; checkout's
// not_team and its purchase codes). The answers that carry a credential, shown to the person once (an invite's bearer,
// an auth key, an OAuth client's secret, a SCIM bearer, a webhook's signing key, a switched network's sign-in token, a
// checkout's client secret), are in that action's answer alone: the state never holds one, and nothing here logs an
// answer, a request or a credential (I-7, I-13). An action's error is for a request that does not parse alone; a
// refusal is an answer. MembersForMemberWithApi (sidecar_team_member_reader.go) reads one page of the people on an Api
// the caller passes, under this Sidecar's verified enrollment of the member the app expects.
//
// No MCP session, hook or harness reaches this: it is the app's own, its every call the person's act in the app's UI,
// so a removal's MemberRevoke goes confirmed (D-CORE-13). The server's role gate decides what each route answers; a role
// that may not read a part leaves it unavailable with code role, and the person stays signed in (RolePermissionRefused).
// A credential of another network than this Sidecar's is refused before anything is sent (wrong_network), since its
// state and a removal's MemberRevoke would describe two networks.
//
// The team's settings are read only where a check can say, without waiting on the network, that the view is still the
// signed Owner's or Admin's: on a local enrollment. Through ur daemon they stay unavailable (fail closed), since its
// events cannot fence a later State against a role-only change (AN-124). DESIGN-UI.md's own roles with address
// ranges (TM5, TM6), an auth key taking a role by its tag, and the rules one by one (TM7) are read and changed apart from this
// state, in the Team's pages (sidecar_team_own_roles.go, sidecar_team_rules_view_controller.go), and so is the network's
// policy document whole (sidecar_team_policy.go). Safe for concurrent use.

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"
)

// A listener of the team.
type SidecarTeamListener interface {
	// The team's state changed: State answers anew.
	OnTeamChanged()
}

// The team view controller's tunables.
type sidecarTeamSettings struct {
	// The bound of one action, its route call and a removal's MemberRevoke together: 30 s, a control call's bound.
	CallTimeout time.Duration
	// The person's time for a presence check, beside CallTimeout, in an act that may stop for one: 2 min, past the 60 s
	// ur daemon's own prompt waits and what it signs and sends after it.
	PresenceTimeout time.Duration
	// The bound of one read of the whole state, its routes read side by side: 30 s.
	ReadTimeout time.Duration
	// How long IsOwnerForMemberWithApi makes its check again while other work holds a lock it reads: 3 s. Non-positive
	// checks once.
	OwnerCheckTimeout time.Duration
	// The wait before each check it makes again: 20 ms.
	OwnerCheckPause time.Duration
	// The wait before an invitation makes a check again that met a lock other work holds, within CallTimeout: 20 ms.
	InviteCheckPause time.Duration
	// The wait before Networks reads again, within CallTimeout, after a read that met a lock other work holds or a signed
	// config that moved on: 20 ms.
	NetworksReadPause time.Duration
	// While a listener is held, how often the state is read again for what other admins and devices changed: 60 s.
	// Non-positive reads only on Refresh, an action, a new Api and the Sidecar's team events.
	RefreshInterval time.Duration
	// The least time from one read's end to the next read, so a burst of events and actions reads once: 2 s.
	// Non-positive reads again at once.
	RefreshMinInterval time.Duration

	// The days an invite lives when the request names none: 7, as ur admin members invite's. The server bounds it.
	InviteDefaultExpireDays int
	// The longest refusal message from the server that an answer or the state repeats, in bytes: 512; a longer one is
	// cut at a character boundary.
	MessageMaxByteCount int
	// The day rows GET /network/usage reads beside the tier: 1, the fewest it takes.
	UsageDayCount int
	// The admin events a page asks for when the request names none: 100. The server bounds it.
	AdminEventPageCount int
	// The pages of invited people's requests one read takes, 100 a page: 10, as many as a device checks at once.
	JoinPageCount int
	// The most pages of the member list that the people of a policy document are looked up in: 20.
	PolicyMemberPageCount int
	// An approved DNS host display name, in bytes.
	MailDnsProviderNameMaxBytes int
	// Five minutes to read the CAA disclosure. Nonpositive disables new approvals.
	MailPolicyReviewLifetime time.Duration
	// DNS presentation limits without the final dot. Nonpositive rejects every name.
	MailPolicyNameMaxBytes  int
	MailPolicyLabelMaxBytes int
	// How long a pre-approved auth key's Delegation may take to land and its bundle to be made, beside CallTimeout
	// (sidecar.PreApprovalSettings, its defaults). Must not be nil.
	PreApproval *sidecarTeamPreApprovalSettings
}

// The defaults, a fresh value each call.
func defaultSidecarTeamSettings() *sidecarTeamSettings {
	return &sidecarTeamSettings{
		CallTimeout:        30 * time.Second,
		PresenceTimeout:    2 * time.Minute,
		ReadTimeout:        30 * time.Second,
		OwnerCheckTimeout:  3 * time.Second,
		OwnerCheckPause:    20 * time.Millisecond,
		InviteCheckPause:   20 * time.Millisecond,
		NetworksReadPause:  20 * time.Millisecond,
		RefreshInterval:    60 * time.Second,
		RefreshMinInterval: 2 * time.Second,

		InviteDefaultExpireDays:     7,
		MessageMaxByteCount:         512,
		UsageDayCount:               1,
		AdminEventPageCount:         100,
		JoinPageCount:               10,
		PolicyMemberPageCount:       20,
		MailDnsProviderNameMaxBytes: 80,
		MailPolicyReviewLifetime:    5 * time.Minute,
		MailPolicyNameMaxBytes:      253,
		MailPolicyLabelMaxBytes:     63,
		PreApproval:                 defaultSidecarTeamPreApprovalSettings(),
	}
}

// Why a part or an action could not be had, beside a route's own codes.
const (
	// No Api is set, or the Api holds no network credential (ErrNetworkCredentialRequired): sign in.
	sidecarTeamCodeCredential = "credential"
	// The Api's network credential names another network than this Sidecar's.
	sidecarTeamCodeWrongNetwork = "wrong_network"
	// The credential does not name the member a bound call expects.
	sidecarTeamCodeWrongMember = "wrong_member"
	// The server rejected a credential from a superseded session.
	sidecarTeamCodeSessionChanged = "session_changed"
	// The person's role does not permit the route (RolePermissionRefused, or the route's own 403); still signed in.
	sidecarTeamCodeRole = "role"
	// A limit that a purchase lifts, a 402 QuotaRefusal: the team tier the network is not on, or a seat (§20.9). The
	// message is the limit's sentence (sidecar.LimitSentence).
	sidecarTeamCodeUpgrade = "upgrade"
	// The server confirmed the credential is no longer good, a 401: sign in again.
	sidecarTeamCodeSignedOut = "signed_out"
	// Teams are not available at this server yet, a 503.
	sidecarTeamCodeUnavailable = "unavailable"
	// The server asks the caller to wait, a 429.
	sidecarTeamCodeRateLimited = "rate_limited"
	// The route refused the request, and its message says why.
	sidecarTeamCodeRefused = "refused"
	// No answer says whether the act took effect, as an invitation or an IdP's removal may have.
	sidecarTeamCodeAmbiguous = "ambiguous"
	// The request is malformed: a field missing, or one the action does not take.
	sidecarTeamCodeRequest = "request"
	// This sdk does not build the request's kind yet; nothing was sent.
	sidecarTeamCodeNotBuilt = "not_built"
	// The Sidecar closed.
	sidecarTeamCodeClosed = "closed"
	// Anything else: the network failed, or an answer did not parse.
	sidecarTeamCodeError = "error"
)

// The state's parts, as Unavailable names them.
const (
	sidecarTeamPartNetwork      = "network"
	sidecarTeamPartUsage        = "usage"
	sidecarTeamPartMembers      = "members"
	sidecarTeamPartDevices      = "devices"
	sidecarTeamPartAuthKeys     = "auth_keys"
	sidecarTeamPartOauthClients = "oauth_clients"
	sidecarTeamPartDns          = "dns"
	sidecarTeamPartSettings     = "team_settings"
	// the own domains of a network that is no team
	sidecarTeamPartDomains = "domains"
	// the invited people's requests, for those who may invite
	sidecarTeamPartJoins = "joins"
)

// The Account and Team screens' view controller (the file's comment). Safe for concurrent use.
type SidecarTeam struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *sidecarTeamSettings
	core     sidecarTeamCore
	// the Sidecar whose Team() made this, whose core a member-bound read captures (sidecar_team_member_reader.go); nil
	// for a team a test made, whose member-bound reads answer unavailable
	owner *Sidecar
	// takes one word that the state should be read again, dropped while one waits
	wake chan struct{}
	// the refresh's wait, time.After but where a test drives it
	after func(d time.Duration) <-chan time.Time
	// the clock a read's time is read on
	now func() time.Time
	// ends the subscription to the Sidecar's events; nil for none
	removeEventListener func()
	// a test's look at each owner check that settled nothing, before its pause; nil outside tests
	testingOwnerCheckUnsettled func()
	// the same for each check of an invitation
	testingInviteCheckUnsettled func()
	// the same for each read of the person's networks
	testingNetworksReadUnsettled func()

	stateLock sync.Mutex
	api       *Api
	// moves at every SetApi that changes the Api and at close, so a read opened on an earlier Api never publishes
	apiEpoch uint64
	// Each new review or decision invalidates any older disclosure on this Team handle.
	mailPolicyEpoch  uint64
	mailPolicyReview *sidecarTeamMailPolicyReview
	// The guided DMARC copy decision is independent of a certificate disclosure.
	guidedMailEpoch  uint64
	guidedMailReview *sidecarTeamGuidedReview
	listeners        map[*sidecarTeamListen]bool
	// the JSON of the state last read, and the hash of that JSON without its read time
	stateJson   string
	stateSha256 [sha256.Size]byte
	// for a state that holds the team's settings: whether the read that made it still stands, checked without waiting
	// on the network or a busy lock, and the state's JSON without those settings, which State answers when it does not
	stateCurrent     func() bool
	stateStaleJson   string
	stateStaleSha256 [sha256.Size]byte
	// ends what follows the head stateCurrent stands on; nil for none
	stateUnfollow context.CancelFunc
	// the state last read as it was read, for the view controllers' source (sidecar_team_view_source.go), with the sign-in
	// it was read with; nil before the first read
	viewState  *sidecarTeamState
	viewSignIn sidecarTeamSignIn
	// what this session's actions learned that no route reads back
	session *sidecarTeamSession

	// told at the end of every read, whether or not it moved the state
	viewListeners *connect.CallbackList[func()]
}

// One sign-in of one Api: another number at each sign-in, the same one through its credential's renewals.
type sidecarTeamSignIn struct {
	api        *Api
	generation uint64
}

// The sign-in api holds now.
func sidecarTeamSignInOf(api *Api) sidecarTeamSignIn {
	if api == nil {
		return sidecarTeamSignIn{}
	}
	api.mutex.Lock()
	defer api.mutex.Unlock()
	return sidecarTeamSignIn{api: api, generation: api.networkByJwtGeneration}
}

// QD-1766's sentence for a personal network.
const sidecarTeamInviteNotice = "Create a team to add people"

// One AddListener's listener.
type sidecarTeamListen struct {
	listener SidecarTeamListener
}

// What the actions learned that no route reads back (the file's comment): the IdP this session added, SCIM's state as
// its last token call left it, and the domains it added or verified, by name, each with its TXT challenge. A removal
// takes a domain out.
type sidecarTeamSession struct {
	idp     *sidecarTeamIdp
	scim    *sidecarTeamScim
	domains map[string]*sidecarTeamDomain
}

// The team's state (the file's comment).
type sidecarTeamState struct {
	// for a state that holds the team's settings, the check that the read still stands, and the state without them
	current func() bool
	stale   *sidecarTeamState
	// where that check needs one, what keeps it true until its ctx ends (sidecar_team_head_watch.go)
	follow func(ctx context.Context)
	// An Api holding a network credential is set.
	SignedIn    bool   `json:"signed_in"`
	NetworkId   *Id    `json:"network_id,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	// The person's credential names a membership: this network is a team, and MemberId is the person's member.
	Team     bool `json:"team"`
	MemberId *Id  `json:"member_id,omitempty"`
	// The person signed in through the team's IdP.
	Sso bool `json:"sso,omitempty"`
	// The network's plan: free (Community), pro or team; empty until read.
	Tier string `json:"tier,omitempty"`
	// What the people pickers of a new group (B15) and Add people (B17) say beside the owner alone in a personal
	// network, where only a Team invites (QD-1766); empty in a team and until the plan is read.
	InviteNotice string `json:"invite_notice,omitempty"`
	// The person's role in the team (owner, admin, network_admin, it_admin, billing_admin, auditor or member); empty
	// outside a team and until read.
	Role string `json:"role,omitempty"`
	// Role is the one the network's verified config signs; else it is the server's mirror.
	RoleSigned bool `json:"role_signed,omitempty"`
	// The team's people, the first page in member_id order; MembersMore says more follow, which Members reads.
	Members     []*sidecarTeamMember `json:"members"`
	MembersMore bool                 `json:"members_more,omitempty"`
	// The members the verified config holds that the server no longer lists: denials whose MemberRevoke no device has
	// signed, so members still encrypt to their devices. Read only where the whole member list fit one page.
	RemovalsOwed []*Id `json:"removals_owed,omitempty"`
	// How the team's admins stand, a SidecarTeamAdmins* value, empty for a team that can lose one of them.
	AdminsStanding string `json:"admins_standing,omitempty"`
	// The network's connection key was due to change and no Owner's or Admin's device has changed it for a day, so a
	// removed device still holds it: since when, unix milliseconds, and the words the screen shows.
	SocketKeyOverdueMillis int64                 `json:"socket_key_overdue_millis,omitempty"`
	SocketKeyOverdueNotice string                `json:"socket_key_overdue_notice,omitempty"`
	Devices                []*sidecarTeamDevice  `json:"devices"`
	AuthKeys               []*sidecarTeamAuthKey `json:"auth_keys"`
	// The Delegations of pre-approved keys that may still admit a device by a copy of their key, a revoked key's among
	// them, as this device's verified config holds them; RevokeAuthKey ends one by its delegation_id.
	PreApprovals []*sidecarTeamPreApproval `json:"pre_approvals,omitempty"`
	OauthClients []*sidecarTeamOauthClient `json:"oauth_clients"`
	// The team's IdPs as GET /network/team-settings reads them, or the IdP this session added where that is not read.
	Idp *sidecarTeamIdp `json:"idp,omitempty"`
	// The members whose access ended with an IdP that the team removed since, from the settings read alone;
	// LateMembersMore says more follow.
	LateMembers     []*sidecarTeamLateMember `json:"late_members,omitempty"`
	LateMembersMore bool                     `json:"late_members_more,omitempty"`
	// SCIM on or off as the settings read it, or as this session's last token call left it. Never its bearer.
	Scim *sidecarTeamScim `json:"scim,omitempty"`
	// The seats paid and used, the server's counts from the settings read; nil where that is not read, never 0.
	Seats *sidecarTeamSeats `json:"seats,omitempty"`
	// The read that names every domain named more than it listed.
	MoreDomains bool `json:"more_domains,omitempty"`
	// Every domain the settings read, or a personal network's GET /network/domains, names, verified or not, with its
	// TXT record, and DomainsWhole says so; else the verified domains GET /network/dns names, with the domains this
	// session added or verified.
	Domains      []*sidecarTeamDomain `json:"domains"`
	DomainsWhole bool                 `json:"domains_whole,omitempty"`
	// The network's zone, its quota, its custom hosts and its verified domains, as GET /network/dns answers them.
	Dns         *sidecarTeamDns           `json:"dns,omitempty"`
	Unavailable []*sidecarTeamUnavailable `json:"unavailable,omitempty"`
	// When this state was read, unix milliseconds; 0 before the first read.
	ReadMillis int64 `json:"read_millis"`
}

// One of the team's people.
type sidecarTeamMember struct {
	MemberId *Id    `json:"member_id"`
	UserId   *Id    `json:"user_id,omitempty"`
	Email    string `json:"email,omitempty"`
	// The role the verified config signs where this device reads it, else the server's mirror.
	Role       string `json:"role"`
	RoleSigned bool   `json:"role_signed,omitempty"`
	// The server's mirror where it differs from the signed role.
	ServerRole string `json:"server_role,omitempty"`
	// §7.6's JIT state: an IdP sign-in made the member, and no admin device has admitted it yet.
	Pending bool `json:"pending,omitempty"`
	// The member joined while every paid seat was taken, and waits for one: nothing an admin's device admits.
	WaitingForSeat bool `json:"waiting_for_seat,omitempty"`
	// Their access was ended and can be given back (§7.10), and whether it is the IdP's end of the membership, which
	// waits: nothing an admin's device admits either.
	Suspended    bool `json:"suspended,omitempty"`
	RemovalWaits bool `json:"removal_waits,omitempty"`
	// §7.6: without SCIM, the member's access ends here unless the IdP signs it in again; 0 for none.
	ReauthDeadlineMillis int64 `json:"reauth_deadline_millis,omitempty"`
	// The person's own membership.
	Me bool `json:"me,omitempty"`
}

// One of the network's devices.
type sidecarTeamDevice struct {
	ClientId    *Id    `json:"client_id"`
	DeviceId    *Id    `json:"device_id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Spec        string `json:"spec,omitempty"`
	// One of its connections is open.
	Connected    bool  `json:"connected"`
	CreateMillis int64 `json:"create_millis,omitempty"`
	AuthMillis   int64 `json:"auth_millis,omitempty"`
}

// One unexpired auth key, without its secret.
type sidecarTeamAuthKey struct {
	AuthKeyId *Id `json:"auth_key_id"`
	// What the network's encrypted config calls it, which the server does not know (QD-1763).
	Name          string `json:"name,omitempty"`
	CreatorUserId *Id    `json:"creator_user_id,omitempty"`
	Mine          bool   `json:"mine,omitempty"`
	// Opaque tag ids, 32 digits each as the server answers them.
	Tags         []string `json:"tags"`
	CreateMillis int64    `json:"create_millis,omitempty"`
	ExpireMillis int64    `json:"expire_millis,omitempty"`
	Uses         int      `json:"uses"`
	MaxUses      int      `json:"max_uses"`
	Ephemeral    bool     `json:"ephemeral,omitempty"`
	PreApproved  bool     `json:"pre_approved,omitempty"`
	// The standing Delegation that lets its devices in, which RevokeAuthKey ends with the key; empty for none.
	DelegationId string `json:"delegation_id,omitempty"`

	// the network's config names its Delegation beside its name, whether or not that still stands
	named bool
}

// A Delegation that still admits devices without anyone approving them (§7.9).
type sidecarTeamPreApproval struct {
	// 64 lowercase hex characters.
	DelegationId string `json:"delegation_id"`
	// Opaque tag ids, as an auth key's.
	Tags []string `json:"tags"`
	// How many more devices it admits, and until when.
	AdmissionsLeft int   `json:"admissions_left"`
	ExpireMillis   int64 `json:"expire_millis"`
}

// One of the team's CI credentials, without its secret.
type sidecarTeamOauthClient struct {
	OauthClientId   *Id      `json:"oauth_client_id"`
	ClientId        string   `json:"client_id"`
	Scopes          []string `json:"scopes"`
	CreatorMemberId *Id      `json:"creator_member_id,omitempty"`
	Mine            bool     `json:"mine,omitempty"`
}

// A team's seats: the server's counts, never inferred from the people the first page lists.
type sidecarTeamSeats struct {
	Paid int64 `json:"paid"`
	Used int64 `json:"used"`
}

// The team's IdPs as the settings read them, or the IdP this session added; never a secret. The single-IdP fields name
// the one this session added where the settings still list it, else the first listed.
type sidecarTeamIdp struct {
	// From the settings read alone: an IdP is connected, sign-in through it is required, and the IdPs, with more
	// saying the read listed only the first of them.
	Connected   *bool                   `json:"connected,omitempty"`
	SsoRequired *bool                   `json:"sso_required,omitempty"`
	Providers   *[]*sidecarTeamProvider `json:"providers,omitempty"`
	More        bool                    `json:"more,omitempty"`
	// for how many days a sign-in through an IdP gives access, 0 from a server that doesn't say
	AccessDays int64 `json:"access_days,omitempty"`
	// the public halves of the keys the Team signs in to its IdP with, and where the IdP reads them
	Keys       []*sidecarTeamIdpKey `json:"keys,omitempty"`
	KeyUrl     string               `json:"key_url,omitempty"`
	IdpId      *Id                  `json:"idp_id"`
	Issuer     string               `json:"issuer"`
	ClientId   string               `json:"client_id"`
	ClientAuth string               `json:"client_auth"`
}

// One of the team's IdPs, its public fields alone.
type sidecarTeamProvider struct {
	IdpId      *Id    `json:"idp_id"`
	Issuer     string `json:"issuer"`
	ClientId   string `json:"client_id"`
	ClientAuth string `json:"client_auth"`
	// the one the team's sign-ins go to
	Used bool `json:"used,omitempty"`
}

// A member whose access ended with an IdP that the team removed since.
type sidecarTeamLateMember struct {
	MemberId  *Id    `json:"member_id"`
	Email     string `json:"email,omitempty"`
	Role      string `json:"role"`
	EndMillis int64  `json:"end_millis"`
}

// SCIM as the settings read it, or as a token call left it.
type sidecarTeamScim struct {
	// From the settings read alone.
	Enabled *bool `json:"enabled,omitempty"`
	On      bool  `json:"on"`
	// The base URL the team's IdP calls with the bearer.
	Url string `json:"url,omitempty"`
}

// One of the team's domains.
type sidecarTeamDomain struct {
	Domain   string `json:"domain"`
	Verified bool   `json:"verified"`
	// The TXT record to keep, where this session's add or verify answered it.
	TxtName  string `json:"txt_name,omitempty"`
	TxtValue string `json:"txt_value,omitempty"`
	// When the network proved it, the newest lookup, and the start of a failing run, unix milliseconds; 0 for none.
	VerifyMillis int64 `json:"verify_millis,omitempty"`
	CheckMillis  int64 `json:"check_millis,omitempty"`
	FailMillis   int64 `json:"fail_millis,omitempty"`
	// A verified domain's one-time _acme-challenge CNAME target and the DKIM CNAMEs it owes, from GET /network/dns.
	AcmeChallengeTarget string                 `json:"acme_challenge_target,omitempty"`
	DkimCnames          []sidecarTeamDkimCname `json:"dkim_cnames,omitempty"`
	// The zone that takes the place of those CNAMEs, nil where the network's name servers don't answer it. Never changed.
	MailZone *sidecarTeamDnsMailZone `json:"mail_zone,omitempty"`
}

// A part of the state that could not be read, and why.
type sidecarTeamUnavailable struct {
	// network, usage, members, devices, auth_keys, oauth_clients, dns, domains, team_settings or joins.
	Part    string `json:"part"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// An upgrade's QuotaRefusal names the limit it lifts.
	LimitKey string `json:"limit_key,omitempty"`
}

// What every action's answer starts with (the file's comment).
type sidecarTeamRefusal struct {
	Ok      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// A QuotaRefusal's limit and its number, for an app that words it in the person's language; Message names both in
	// English.
	LimitKey string `json:"limit_key,omitempty"`
	Limit    int64  `json:"limit,omitempty"`
	// The wait a 429 asks for, in milliseconds.
	RetryAfterMs int64 `json:"retry_after_ms,omitempty"`
	// Why this device's key didn't confirm it, for SidecarTeamErrorPresence: a SidecarPresenceKey* value.
	PresenceId string `json:"presence_id,omitempty"`
	// Set by a member-bound read (sidecar_team_member_reader.go) that met a lock other work held at that instant, or
	// whose signed config moved on meanwhile: it says nothing of the member, and a new read can. No app hears it.
	unsettled bool
}

// A team over core, reading in its own goroutine until ctx ends or close, and woken by what follow hears of it until
// the call it answers; nil for none. Only builds and starts, so it may run under the Sidecar's stateLock.
func newSidecarTeam(ctx context.Context, core sidecarTeamCore, follow func(team *SidecarTeam) func(), settings *sidecarTeamSettings) *SidecarTeam {
	self := newSidecarTeamWith(ctx, core, follow, settings, time.After, time.Now)
	go connect.HandleError(self.run)
	return self
}

// newSidecarTeam with a test's wait and clock, and no reader running: a test runs run itself, or reads with refresh.
func newSidecarTeamWith(
	ctx context.Context,
	core sidecarTeamCore,
	follow func(team *SidecarTeam) func(),
	settings *sidecarTeamSettings,
	after func(d time.Duration) <-chan time.Time,
	now func() time.Time,
) *SidecarTeam {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &SidecarTeam{
		ctx:       cancelCtx,
		cancel:    cancel,
		settings:  settings,
		core:      core,
		wake:      make(chan struct{}, 1),
		after:     after,
		now:       now,
		listeners: map[*sidecarTeamListen]bool{},
		session:   &sidecarTeamSession{domains: map[string]*sidecarTeamDomain{}},

		viewListeners: connect.NewCallbackList[func()](),
	}
	self.stateJson, self.stateSha256 = sidecarTeamStateJson(self.emptyState())
	if follow != nil {
		self.removeEventListener = follow(self)
	}
	return self
}

// The state before any read: nothing known.
func (self *SidecarTeam) emptyState() *sidecarTeamState {
	return &sidecarTeamState{
		Members:      []*sidecarTeamMember{},
		Devices:      []*sidecarTeamDevice{},
		AuthKeys:     []*sidecarTeamAuthKey{},
		OauthClients: []*sidecarTeamOauthClient{},
		Domains:      []*sidecarTeamDomain{},
	}
}

// Ends the team: its reader stops, no listener hears it again, every action answers closed, and it holds no Api.
func (self *SidecarTeam) close() {
	self.cancel()
	removeEventListener := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		removeEventListener := self.removeEventListener
		self.removeEventListener = nil
		if self.api != nil {
			self.api.dropClientRemovalSigner(self)
		}
		self.api = nil
		self.apiEpoch += 1
		self.dropSettingsWithLock()
		clear(self.listeners)
		return removeEventListener
	}()
	if removeEventListener != nil {
		removeEventListener()
	}
}

// Sets the Api whose network credential the team's calls carry (the file's comment), and reads the state again with
// it. nil clears it, after which every call answers credential.
func (self *SidecarTeam) SetApi(api *Api) {
	trace(func() {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.ctx.Err() != nil {
				return
			}
			if self.api != api {
				self.apiEpoch += 1
				self.dropSettingsWithLock()
			}
			self.api = api
			if api != nil {
				api.setClientRemovalSigner(self)
			}
		}()
		self.Refresh()
	})
}

// Forgets the team's settings the state holds, keeping the rest, once the Api they were read with is let go.
func (self *SidecarTeam) dropSettingsWithLock() {
	self.mailPolicyEpoch++
	self.mailPolicyReview = nil
	self.guidedMailEpoch++
	self.guidedMailReview = nil
	if self.stateCurrent != nil {
		self.stateJson, self.stateSha256 = self.stateStaleJson, self.stateStaleSha256
		self.forgetCurrentWithLock()
	}
	self.viewState = nil
}

// Lets go of the check the published settings stand on.
func (self *SidecarTeam) forgetCurrentWithLock() {
	self.stateCurrent, self.stateStaleJson = nil, ""
	if self.stateUnfollow != nil {
		self.stateUnfollow()
		self.stateUnfollow = nil
	}
}

// The Api set, nil for none or once closed.
func (self *SidecarTeam) currentApi() *Api {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.api
}

// The team as last read (the file's comment), as JSON. Never waits on the network. A state holding the team's settings
// answers without them, the part team_settings unavailable with session_changed, once the read that made it no longer
// stands: a new sign-in, Api or GET, a moved config or role, an ended enrollment, or a lock busy at this instant.
func (self *SidecarTeam) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		stateJson, staleJson, current := func() (string, string, func() bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.stateJson, self.stateStaleJson, self.stateCurrent
		}()
		if current != nil && !current() {
			return staleJson, nil
		}
		return stateJson, nil
	})
}

// Reads the state again in the background (the file's comment). Returns at once.
func (self *SidecarTeam) Refresh() {
	trace(func() {
		select {
		case self.wake <- struct{}{}:
		default:
		}
	})
}

// Adds listener (the file's comment); the Sub removes it. Adding one reads the state again, so a screen that opens
// hears the team as it stands.
func (self *SidecarTeam) AddListener(listener SidecarTeamListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil || self.ctx.Err() != nil {
			return newSub(func() {})
		}
		listen := &sidecarTeamListen{listener: listener}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.listeners[listen] = true
		}()
		self.Refresh()
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.listeners, listen)
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Whether a listener is held.
func (self *SidecarTeam) listening() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < len(self.listeners) || 0 < len(self.viewListeners.Get())
}

// Calls changed at the end of every read, until the answer closes, and reads the state now.
func (self *SidecarTeam) addViewListener(changed func()) Sub {
	listenerId := self.viewListeners.Add(changed)
	self.Refresh()
	return newSub(func() {
		self.viewListeners.Remove(listenerId)
	})
}

// The state last read with the sign-in of api now, only to be read, and nil for none. As State does, it answers without
// the team's settings once the read that made them no longer stands.
func (self *SidecarTeam) viewStateOf(api *Api) *sidecarTeamState {
	signIn := sidecarTeamSignInOf(api)
	state := func() *sidecarTeamState {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.viewSignIn != signIn {
			return nil
		}
		return self.viewState
	}()
	if state != nil && state.current != nil && state.stale != nil && !state.current() {
		return state.stale
	}
	return state
}

// The reader: reads the state at each wake, and every RefreshInterval while a listener is held, at most once per
// RefreshMinInterval, until the team ends.
func (self *SidecarTeam) run() {
	for {
		var wait <-chan time.Time
		if interval := self.settings.RefreshInterval; 0 < interval && self.listening() {
			wait = self.after(interval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-wait:
		}
		self.refresh()
		if interval := self.settings.RefreshMinInterval; 0 < interval {
			select {
			case <-self.ctx.Done():
				return
			case <-self.after(interval):
			}
		}
	}
}

// Reads the state once and keeps it, telling the listeners when it moved.
func (self *SidecarTeam) refresh() {
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
	api := self.currentApi()
	signIn := sidecarTeamSignInOf(api)
	state := self.read(ctx, api)
	cancel()
	if self.ctx.Err() != nil {
		return
	}
	self.publish(state)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.api == api && self.ctx.Err() == nil {
			self.viewState, self.viewSignIn = state, signIn
		}
	}()
	for _, changed := range self.viewListeners.Get() {
		connect.HandleError(changed)
	}
}

// Keeps state as the one State answers, and tells the listeners when its JSON without its read time moved.
func (self *SidecarTeam) publish(state *sidecarTeamState) {
	stateJson, stateSha256 := sidecarTeamStateJson(state)
	listeners := func() []SidecarTeamListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return nil
		}
		moved := self.stateSha256 != stateSha256
		self.stateJson, self.stateSha256 = stateJson, stateSha256
		self.forgetCurrentWithLock()
		if state.current != nil && state.stale != nil {
			self.stateCurrent = state.current
			self.stateStaleJson, self.stateStaleSha256 = sidecarTeamStateJson(state.stale)
			if state.follow != nil {
				ctx, cancel := context.WithCancel(self.ctx)
				self.stateUnfollow = cancel
				go connect.HandleError(func() { state.follow(ctx) })
			}
		}
		if !moved {
			return nil
		}
		listeners := []SidecarTeamListener{}
		for listen := range self.listeners {
			listeners = append(listeners, listen.listener)
		}
		return listeners
	}()
	for _, listener := range listeners {
		if self.ctx.Err() != nil {
			return
		}
		connect.HandleError(listener.OnTeamChanged)
	}
}

// The state's JSON, and the hash of its JSON with no read time, which says whether anything but the time moved.
func sidecarTeamStateJson(state *sidecarTeamState) (string, [sha256.Size]byte) {
	encoded, err := json.Marshal(state)
	if err != nil {
		// every field marshals; a failure leaves a state that says so
		encoded = []byte(`{"signed_in":false,"team":false,"members":[],"devices":[],"auth_keys":[],"oauth_clients":[],"domains":[],"unavailable":[{"part":"network","code":"error"}],"read_millis":0}`)
	}
	timeless := *state
	timeless.ReadMillis = 0
	hashed, err := json.Marshal(&timeless)
	if err != nil {
		hashed = encoded
	}
	return string(encoded), sha256.Sum256(hashed)
}

// The credential's claims the state reads, unverified: the server checks them, and these only say which network and
// membership the calls act as.
type sidecarTeamCredential struct {
	networkId   *Id
	networkName string
	userId      *Id
	memberId    *Id
	sso         bool
}

// The claims of the Api's network credential, the zero value for an API key, whose claims only the server knows.
func sidecarTeamCredentialOf(networkCredential string) *sidecarTeamCredential {
	credential := &sidecarTeamCredential{}
	claims, ok := unverifiedCredentialClaims(networkCredential)
	if !ok {
		return credential
	}
	idOf := func(name string) *Id {
		text, ok := claims[name].(string)
		if !ok {
			return nil
		}
		id, err := ParseId(text)
		if err != nil {
			return nil
		}
		return id
	}
	credential.networkId = idOf("network_id")
	credential.userId = idOf("user_id")
	credential.memberId = idOf("member_id")
	credential.networkName, _ = claims["network_name"].(string)
	credential.sso, _ = claims["team_sso"].(bool)
	return credential
}

// The Api's network credential, if it is one this Sidecar's team may act with: a refusal when no Api is set, it holds
// no network credential, or the credential names another network than this Sidecar's.
func (self *SidecarTeam) credentialOf(api *Api) (string, *sidecarTeamRefusal) {
	if self.ctx.Err() != nil {
		return "", &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: "the Sidecar closed"}
	}
	if api == nil {
		return "", &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: "no api is set: the team calls carry the network credential of the api SetApi names"}
	}
	networkCredential := api.networkCredential()
	if networkCredential == "" {
		return "", &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()}
	}
	if sidecarNetworkId, ok := self.core.networkId(); ok {
		if credentialNetworkId, ok := credentialNetworkId(networkCredential); ok && credentialNetworkId != sidecarNetworkId {
			return "", &sidecarTeamRefusal{
				Code:    sidecarTeamCodeWrongNetwork,
				Message: "the api's network credential names another network than this sidecar's",
			}
		}
	}
	return networkCredential, nil
}

// Captures the configured API's session and requires positive identity for
// both the expected member and this Sidecar's network.
func (self *SidecarTeam) memberSession(expectedMemberId string) (*apiTeamMemberSession, *sidecarTeamCredential, *sidecarTeamRefusal) {
	expectedId, err := ParseId(expectedMemberId)
	if err != nil || expectedId.id == [16]byte{} {
		return nil, nil, sidecarTeamRequestRefusal("a member-bound call needs a valid expected member id")
	}
	session, credential, refusal := self.boundNetworkSession()
	if refusal != nil {
		return nil, nil, refusal
	}
	if credential.memberId == nil || credential.memberId.Cmp(expectedId) != 0 {
		return nil, nil, &sidecarTeamRefusal{Code: sidecarTeamCodeWrongMember, Message: "the api's network credential does not match the expected member"}
	}
	return session, credential, nil
}

// Capture just this Sidecar's network sign-in and installed transport.
// Each caller must then bind its expected member or personal identity.
func (self *SidecarTeam) boundNetworkSession() (*apiTeamMemberSession, *sidecarTeamCredential, *sidecarTeamRefusal) {
	session := func() *apiTeamMemberSession {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.api == nil {
			return nil
		}
		return self.api.captureTeamMemberSession()
	}()
	if self.ctx.Err() != nil {
		return nil, nil, &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: "the Sidecar closed"}
	}
	if session == nil || !isNetworkCredential(session.target.byJwt) {
		return nil, nil, &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()}
	}
	credential := sidecarTeamCredentialOf(session.target.byJwt)
	networkOf := self.core.networkId
	if followed, ok := self.core.(interface{ followedNetworkId() (connect.Id, bool) }); ok {
		networkOf = followed.followedNetworkId
	}
	sidecarNetworkId, known := networkOf()
	if !known || sidecarNetworkId == (connect.Id{}) || credential.networkId == nil || connect.Id(credential.networkId.id) != sidecarNetworkId {
		return nil, nil, &sidecarTeamRefusal{Code: sidecarTeamCodeWrongNetwork, Message: "the api's network credential does not match the sidecar's network"}
	}
	return session, credential, nil
}

// message cut to the settings' bound, at a character boundary.
func (self *SidecarTeam) boundedMessage(message string) string {
	message = strings.TrimSpace(message)
	limit := self.settings.MessageMaxByteCount
	if limit <= 0 || len(message) <= limit {
		return message
	}
	cut := limit
	for 0 < cut && !utf8.RuneStart(message[cut]) {
		cut -= 1
	}
	return message[:cut]
}

// The refusal err is: its code from the route's status and body, and the server's message, never the request.
func (self *SidecarTeam) refusalOf(err error) *sidecarTeamRefusal {
	if errors.Is(err, ErrNetworkCredentialRequired) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()}
	}
	if self.ctx.Err() != nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: "the Sidecar closed"}
	}
	var status *connect.HttpStatusError
	if !errors.As(err, &status) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: self.boundedMessage(err.Error())}
	}
	refusal, limitKey := sidecarTeamStatusError(status)
	message := refusal.message
	limitCount := int64(0)
	if limit, ok := sidecarTeamLimitOf(status.Body); ok && limitKey != "" {
		message, limitCount = limit.sentence, limit.limit
	}
	return &sidecarTeamRefusal{
		Code: refusal.code, Message: self.boundedMessage(message), LimitKey: limitKey, Limit: limitCount,
		RetryAfterMs: refusal.retryAfterMillis,
	}
}

// Reads every part of the state with api (the file's comment), each part a route refuses named in Unavailable rather
// than failing the rest. The usage is read first, since its tier and the credential decide whether the team's own
// parts are read; those then run side by side.
func (self *SidecarTeam) read(ctx context.Context, api *Api) *sidecarTeamState {
	state := self.emptyState()
	state.ReadMillis = self.now().UnixMilli()
	unavailable := func(part string, refusal *sidecarTeamRefusal) {
		state.Unavailable = append(state.Unavailable, &sidecarTeamUnavailable{
			Part: part, Code: refusal.Code, Message: refusal.Message, LimitKey: refusal.LimitKey,
		})
	}
	session := self.sessionCopy()
	state.Idp, state.Scim = session.idp, session.scim

	networkCredential, refusal := self.credentialOf(api)
	if refusal != nil {
		unavailable(sidecarTeamPartNetwork, refusal)
		state.Domains = sidecarTeamDomainsOf(nil, session.domains)
		return state
	}
	credential := sidecarTeamCredentialOf(networkCredential)
	state.SignedIn = true
	state.NetworkId, state.NetworkName = credential.networkId, credential.networkName
	state.MemberId, state.Sso = credential.memberId, credential.sso
	state.Team = credential.memberId != nil
	// the settings read pins the Api, its sign-in and the enrollment before the other reads can race a new sign-in
	var settings func() *sidecarTeamRefusal
	if state.Team && self.readsSettings() {
		settings = self.prepareSettings(ctx, api, networkCredential, state)
	}

	usage := &struct {
		Limits *struct {
			Tier string `json:"tier"`
		} `json:"limits"`
	}{}
	if refusal := self.get(ctx, func(ctx context.Context) ([]byte, error) {
		return api.teamUsage(ctx, self.settings.UsageDayCount)
	}, usage); refusal != nil {
		unavailable(sidecarTeamPartUsage, refusal)
		// a sign-in the server no longer takes, which its 401 rejected, reads nothing more
		if refusal.Code == sidecarTeamCodeSignedOut || refusal.Code == sidecarTeamCodeCredential {
			state.Domains = sidecarTeamDomainsOf(nil, session.domains)
			return state
		}
	} else if usage.Limits != nil {
		state.Tier = usage.Limits.Tier
	}
	// an API key names no membership: the tier says whether this network is a team
	if state.Tier == "team" {
		state.Team = true
	}
	if !state.Team && state.Tier != "" {
		state.InviteNotice = sidecarTeamInviteNotice
	}

	var partsLock sync.Mutex
	part := func(name string, read func() *sidecarTeamRefusal) func() {
		return func() {
			if refusal := read(); refusal != nil {
				partsLock.Lock()
				defer partsLock.Unlock()
				unavailable(name, refusal)
			}
		}
	}
	var members *sidecarTeamMembersPage
	var dns *sidecarTeamDns
	var domains *teamReadDomains
	reads := []func(){
		part(sidecarTeamPartDevices, func() *sidecarTeamRefusal {
			devices, refusal := self.readDevices(ctx, api)
			state.Devices = devices
			return refusal
		}),
		part(sidecarTeamPartAuthKeys, func() *sidecarTeamRefusal {
			authKeys, refusal := self.readAuthKeys(ctx, api, credential)
			state.AuthKeys, state.PreApprovals = authKeys, self.matchPreApprovals(ctx, authKeys)
			return refusal
		}),
		part(sidecarTeamPartDns, func() *sidecarTeamRefusal {
			read := &sidecarTeamDns{}
			if refusal := self.get(ctx, api.teamDns, read); refusal != nil {
				return refusal
			}
			dns = read
			return nil
		}),
	}
	if state.Team {
		reads = append(reads,
			part(sidecarTeamPartMembers, func() *sidecarTeamRefusal {
				page, refusal := self.readMembers(ctx, api, "")
				members = page
				return refusal
			}),
			part(sidecarTeamPartOauthClients, func() *sidecarTeamRefusal {
				oauthClients, refusal := self.readOauthClients(ctx, api, credential)
				state.OauthClients = oauthClients
				return refusal
			}),
		)
	} else {
		reads = append(reads, part(sidecarTeamPartDomains, func() *sidecarTeamRefusal {
			read, refusal := self.readDomains(ctx, api)
			domains = read
			return refusal
		}))
	}
	var group sync.WaitGroup
	for _, read := range reads {
		group.Go(func() { connect.HandleError(read) })
	}
	group.Wait()

	state.Dns = dns
	// without the zone the session's word on verification stands; a zone read with none verified is an empty list
	var verified []sidecarTeamCustomDomain
	if dns != nil {
		verified = append([]sidecarTeamCustomDomain{}, dns.CustomDomains...)
	}
	state.Domains = sidecarTeamDomainsOf(verified, session.domains)
	if domains != nil && !domains.project(state) {
		unavailable(sidecarTeamPartDomains, teamReadMalformed())
	}

	self.readRoles(state, members, credential)
	self.readOwed(ctx, state, members)
	if state.Team && sidecarTeamRoleHas(state.Role, sidecarTeamActInvite) {
		if refusal := self.readJoins(ctx, api); refusal != nil {
			unavailable(sidecarTeamPartJoins, refusal)
		}
	}
	if overdueMillis := self.core.socketKeyOverdueSinceMs(ctx); overdueMillis != 0 {
		state.SocketKeyOverdueMillis, state.SocketKeyOverdueNotice = overdueMillis, sidecarTeamSocketKeyOverdueNotice(overdueMillis)
	}
	if settings != nil {
		// without the settings, a refused read shows none of the session's word on the IdP, SCIM or domains either:
		// the person may no longer be an Owner or Admin
		withoutSettings := func(target *sidecarTeamState) {
			target.Idp, target.Scim, target.Seats, target.MoreDomains, target.DomainsWhole = nil, nil, nil, false, false
			target.LateMembers, target.LateMembersMore = nil, false
			target.Domains = sidecarTeamDomainsOf(verified, nil)
		}
		stale := *state
		if refusal := settings(); refusal != nil {
			withoutSettings(state)
			unavailable(sidecarTeamPartSettings, refusal)
		} else {
			withoutSettings(&stale)
			stale.current, stale.stale, stale.follow = nil, nil, nil
			stale.Unavailable = append(slices.Clone(state.Unavailable), &sidecarTeamUnavailable{
				Part: sidecarTeamPartSettings, Code: sidecarTeamCodeSessionChanged,
				Message: "the team's settings were read under a sign-in, config or role that no longer stands",
			})
			sidecarTeamSortUnavailable(stale.Unavailable)
			state.stale = &stale
		}
	}
	sidecarTeamSortUnavailable(state.Unavailable)
	return state
}

// Sorts the unavailable parts by name, so a state's JSON does not move with the order its reads ended in.
func sidecarTeamSortUnavailable(unavailable []*sidecarTeamUnavailable) {
	slices.SortFunc(unavailable, func(a *sidecarTeamUnavailable, b *sidecarTeamUnavailable) int {
		return strings.Compare(a.Part, b.Part)
	})
}

// The roles of the people and the person, and the removals the config holds that the server no longer lists: each
// member's role the verified config signs where this device reads one, else the server's mirror, and the person's own
// from the config even where the server's list is refused it.
func (self *SidecarTeam) readRoles(state *sidecarTeamState, members *sidecarTeamMembersPage, credential *sidecarTeamCredential) {
	signed, signedOk := self.core.signedMembers()
	if members != nil {
		state.MembersMore = members.More
		state.AdminsStanding = members.AdminsStanding
		serverMemberIds := []sidecarTeamId{}
		var signedRole func(sidecarTeamId) (string, bool)
		if signedOk {
			signedRole = signed.role
		}
		for _, member := range members.Members {
			bound := sidecarTeamMemberOf(member, credential.memberId, signedRole)
			if bound == nil {
				continue
			}
			serverMemberIds = append(serverMemberIds, sidecarTeamId(bound.MemberId.id))
			state.Members = append(state.Members, bound)
			if bound.Me {
				state.Role, state.RoleSigned = bound.Role, bound.RoleSigned
			}
		}
		if signedOk && !members.More {
			for _, memberId := range signed.unsignedRemovals(serverMemberIds) {
				state.RemovalsOwed = append(state.RemovalsOwed, newId([16]byte(memberId)))
			}
		}
	}
	if state.Team && credential.memberId != nil && !state.RoleSigned && signedOk {
		if role, ok := signed.role(sidecarTeamId(credential.memberId.id)); ok {
			state.Role, state.RoleSigned = role, true
		}
	}
}

// The removals that nobody signed yet, by a core that reads no config itself: those whom the server's whole list lacks. One that
// answers nothing now is asked again at the next read.
func (self *SidecarTeam) readOwed(ctx context.Context, state *sidecarTeamState, members *sidecarTeamMembersPage) {
	core, ok := self.core.(sidecarTeamOwedCore)
	if !ok || members == nil || members.More {
		return
	}
	serverMemberIds := []sidecarTeamId{}
	for _, member := range state.Members {
		serverMemberIds = append(serverMemberIds, sidecarTeamId(member.MemberId.id))
	}
	owed, err := core.removalsOwed(ctx, serverMemberIds)
	if err != nil {
		return
	}
	for _, memberId := range owed {
		state.RemovalsOwed = append(state.RemovalsOwed, newId([16]byte(memberId)))
	}
}

// One GET of a team route into result, or its refusal.
func (self *SidecarTeam) get(ctx context.Context, route func(ctx context.Context) ([]byte, error), result any) *sidecarTeamRefusal {
	body, err := route(ctx)
	if err != nil {
		return self.refusalOf(err)
	}
	if err := json.Unmarshal(body, result); err != nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer did not parse"}
	}
	return nil
}

// Every domain of a network that is no team. nil with no refusal where the server has no such route, or lets this
// sign-in read none: the verified domains of the zone stand then.
func (self *SidecarTeam) readDomains(ctx context.Context, api *Api) (*teamReadDomains, *sidecarTeamRefusal) {
	body, err := api.teamDomains(ctx)
	if err != nil {
		var status *connect.HttpStatusError
		if errors.As(err, &status) && (status.StatusCode == http.StatusNotFound || status.StatusCode == http.StatusForbidden) {
			return nil, nil
		}
		return nil, self.refusalOf(err)
	}
	read := &teamReadDomains{}
	if err := json.Unmarshal(body, read); err != nil {
		return nil, teamReadMalformed()
	}
	return read, nil
}

// A page of GET /network/members, as the server's GetNetworkMembersResult names it.
type sidecarTeamMembersPage struct {
	Members []*sidecarTeamServerMember `json:"members"`
	More    bool                       `json:"more,omitempty"`
	// A SidecarTeamAdmins* value on the first page, empty for a team that can lose an admin.
	AdminsStanding string `json:"admins_standing,omitempty"`
}

// One member on the server's wire. The viewer is established locally.
type sidecarTeamServerMember struct {
	MemberId *Id     `json:"member_id"`
	UserId   *Id     `json:"user_id"`
	Email    *string `json:"email,omitempty"`
	Role     string  `json:"role"`
	// The member reaches nothing yet: no admin admitted it, or it waits for a seat.
	Pending        bool       `json:"pending,omitempty"`
	WaitingForSeat bool       `json:"waiting_for_seat,omitempty"`
	Suspended      bool       `json:"suspended,omitempty"`
	RemovalWaits   bool       `json:"removal_waits,omitempty"`
	ReauthDeadline *time.Time `json:"reauth_deadline,omitempty"`
}

// Projects a server row under the captured member identity and signed role lookup.
func sidecarTeamMemberOf(member *sidecarTeamServerMember, memberId *Id, signedRole func(sidecarTeamId) (string, bool)) *sidecarTeamMember {
	if member == nil || member.MemberId == nil {
		return nil
	}
	bound := &sidecarTeamMember{
		MemberId: member.MemberId, UserId: member.UserId, Role: member.Role,
		Pending: member.Pending && !member.WaitingForSeat && !member.Suspended, WaitingForSeat: member.WaitingForSeat,
		Suspended: member.Suspended, RemovalWaits: member.RemovalWaits,
		Me: memberId != nil && member.MemberId.Cmp(memberId) == 0,
	}
	if member.Email != nil {
		bound.Email = *member.Email
	}
	if member.ReauthDeadline != nil {
		bound.ReauthDeadlineMillis = member.ReauthDeadline.UnixMilli()
	}
	if signedRole != nil {
		if role, ok := signedRole(sidecarTeamId(member.MemberId.id)); ok {
			if role != bound.Role {
				bound.ServerRole = bound.Role
			}
			bound.Role, bound.RoleSigned = role, true
		}
	}
	return bound
}

// A page of the members after after, "" for the first.
func (self *SidecarTeam) readMembers(ctx context.Context, api *Api, after string) (*sidecarTeamMembersPage, *sidecarTeamRefusal) {
	page := &sidecarTeamMembersPage{}
	if refusal := self.get(ctx, func(ctx context.Context) ([]byte, error) {
		return api.teamMembers(ctx, after)
	}, page); refusal != nil {
		return nil, refusal
	}
	return page, nil
}

// The network's devices, as GET /network/clients names them: none of a connection's hosts, only whether one is open.
func (self *SidecarTeam) readDevices(ctx context.Context, api *Api) ([]*sidecarTeamDevice, *sidecarTeamRefusal) {
	result := &struct {
		Clients []*struct {
			ClientId    *Id        `json:"client_id"`
			DeviceId    *Id        `json:"device_id"`
			Description string     `json:"description"`
			DeviceName  string     `json:"device_name"`
			DeviceSpec  string     `json:"device_spec"`
			CreateTime  *time.Time `json:"create_time"`
			AuthTime    *time.Time `json:"auth_time"`
			Connections []*struct {
				DisconnectTime *time.Time `json:"disconnect_time,omitempty"`
			} `json:"connections"`
		} `json:"clients"`
	}{}
	if refusal := self.get(ctx, api.teamClients, result); refusal != nil {
		return []*sidecarTeamDevice{}, refusal
	}
	devices := []*sidecarTeamDevice{}
	for _, client := range result.Clients {
		if client == nil || client.ClientId == nil {
			continue
		}
		device := &sidecarTeamDevice{
			ClientId: client.ClientId, DeviceId: client.DeviceId, Name: client.DeviceName,
			Description: client.Description, Spec: client.DeviceSpec,
		}
		if client.CreateTime != nil {
			device.CreateMillis = client.CreateTime.UnixMilli()
		}
		if client.AuthTime != nil {
			device.AuthMillis = client.AuthTime.UnixMilli()
		}
		for _, connection := range client.Connections {
			if connection != nil && connection.DisconnectTime == nil {
				device.Connected = true
			}
		}
		devices = append(devices, device)
	}
	return devices, nil
}

// The auth keys the person may list, each marked mine where the person's user made it.
func (self *SidecarTeam) readAuthKeys(ctx context.Context, api *Api, credential *sidecarTeamCredential) ([]*sidecarTeamAuthKey, *sidecarTeamRefusal) {
	result := &struct {
		AuthKeys []*struct {
			AuthKeyId   *Id       `json:"auth_key_id"`
			Creator     *Id       `json:"creator"`
			Tags        []string  `json:"tags"`
			CreateTime  time.Time `json:"create_time"`
			ExpireTime  time.Time `json:"expire_time"`
			Uses        int       `json:"uses"`
			MaxUses     int       `json:"max_uses"`
			Ephemeral   bool      `json:"ephemeral"`
			PreApproved bool      `json:"pre_approved"`
		} `json:"auth_keys"`
	}{}
	if refusal := self.get(ctx, api.teamAuthKeys, result); refusal != nil {
		return []*sidecarTeamAuthKey{}, refusal
	}
	authKeys := []*sidecarTeamAuthKey{}
	names := self.core.authKeyNames(ctx)
	for _, key := range result.AuthKeys {
		if key == nil || key.AuthKeyId == nil {
			continue
		}
		named := names[sidecarTeamId(key.AuthKeyId.id)]
		authKeys = append(authKeys, &sidecarTeamAuthKey{
			AuthKeyId:     key.AuthKeyId,
			Name:          named.name,
			DelegationId:  hex.EncodeToString(named.delegationId),
			named:         len(named.delegationId) != 0,
			CreatorUserId: key.Creator,
			Mine:          key.Creator != nil && credential.userId != nil && key.Creator.Cmp(credential.userId) == 0,
			Tags:          append([]string{}, key.Tags...),
			CreateMillis:  key.CreateTime.UnixMilli(),
			ExpireMillis:  key.ExpireTime.UnixMilli(),
			Uses:          key.Uses,
			MaxUses:       key.MaxUses,
			Ephemeral:     key.Ephemeral,
			PreApproved:   key.PreApproved,
		})
	}
	return authKeys, nil
}

// How much earlier than its key a Delegation may end: one of a key of the log's longest lifetime ends a margin inside it
// (sidecar's PreApprovalSettings.LifetimeMargin), by the clock of the device that signed it.
const sidecarTeamPreApprovalSlack = 30 * time.Minute

// The Delegations that may still admit a device now, each named on the key it belongs to: the one that the key's name says,
// else a pre-approved one of its tags and expiry, where no other key and no other Delegation has both.
func (self *SidecarTeam) matchPreApprovals(ctx context.Context, authKeys []*sidecarTeamAuthKey) []*sidecarTeamPreApproval {
	preApprovals := []*sidecarTeamPreApproval{}
	for _, state := range self.core.preApprovals(ctx) {
		if !self.now().Before(state.NotAfter) {
			continue
		}
		preApproval := &sidecarTeamPreApproval{
			DelegationId:   hex.EncodeToString(state.DelegationId),
			Tags:           []string{},
			AdmissionsLeft: int(state.AdmissionsLeft),
			ExpireMillis:   state.NotAfter.UnixMilli(),
		}
		for _, tagId := range state.TagIds {
			preApproval.Tags = append(preApproval.Tags, hex.EncodeToString(tagId.Bytes()))
		}
		preApprovals = append(preApprovals, preApproval)
	}
	taken := map[string]bool{}
	for _, authKey := range authKeys {
		// readAuthKeys has it from the key's name, whether or not it still stands
		if !slices.ContainsFunc(preApprovals, func(preApproval *sidecarTeamPreApproval) bool {
			return preApproval.DelegationId == authKey.DelegationId
		}) {
			authKey.DelegationId = ""
		}
		taken[authKey.DelegationId] = true
	}
	match := func(slack time.Duration) {
		of := func(authKey *sidecarTeamAuthKey, preApproval *sidecarTeamPreApproval) bool {
			early := authKey.ExpireMillis - preApproval.ExpireMillis
			return authKey.PreApproved && authKey.DelegationId == "" && !authKey.named && !taken[preApproval.DelegationId] && 0 <= early && early <= slack.Milliseconds() &&
				slices.Equal(slices.Sorted(slices.Values(authKey.Tags)), slices.Sorted(slices.Values(preApproval.Tags)))
		}
		found := map[*sidecarTeamAuthKey]string{}
		for _, authKey := range authKeys {
			for _, preApproval := range preApprovals {
				if !of(authKey, preApproval) {
					continue
				}
				if _, more := found[authKey]; more {
					// two of them could be this key's
					found[authKey] = ""
					continue
				}
				keyCount := 0
				for _, other := range authKeys {
					if of(other, preApproval) {
						keyCount += 1
					}
				}
				if found[authKey] = preApproval.DelegationId; keyCount != 1 {
					found[authKey] = ""
				}
			}
		}
		for authKey, delegationId := range found {
			if delegationId != "" {
				authKey.DelegationId, taken[delegationId] = delegationId, true
			}
		}
	}
	match(0)
	match(sidecarTeamPreApprovalSlack)
	return preApprovals
}

// The team's OAuth clients, each marked mine where the person's membership made it.
func (self *SidecarTeam) readOauthClients(ctx context.Context, api *Api, credential *sidecarTeamCredential) ([]*sidecarTeamOauthClient, *sidecarTeamRefusal) {
	result := &struct {
		OauthClients []*struct {
			OauthClientId   *Id      `json:"oauth_client_id"`
			ClientId        string   `json:"client_id"`
			Scopes          []string `json:"scopes"`
			CreatorMemberId *Id      `json:"creator_member_id"`
		} `json:"oauth_clients"`
	}{}
	if refusal := self.get(ctx, api.teamOauthClients, result); refusal != nil {
		return []*sidecarTeamOauthClient{}, refusal
	}
	oauthClients := []*sidecarTeamOauthClient{}
	for _, client := range result.OauthClients {
		if client == nil || client.OauthClientId == nil {
			continue
		}
		oauthClients = append(oauthClients, &sidecarTeamOauthClient{
			OauthClientId:   client.OauthClientId,
			ClientId:        client.ClientId,
			Scopes:          append([]string{}, client.Scopes...),
			CreatorMemberId: client.CreatorMemberId,
			Mine: client.CreatorMemberId != nil && credential.memberId != nil &&
				client.CreatorMemberId.Cmp(credential.memberId) == 0,
		})
	}
	return oauthClients, nil
}

// The domains: each verified one GET /network/dns names, with what this session's add or verify answered of it, then
// each other domain this session added, its own word on its verification standing, in name order. A nil verified list
// is a zone that was not read.
func sidecarTeamDomainsOf(verified []sidecarTeamCustomDomain, session map[string]*sidecarTeamDomain) []*sidecarTeamDomain {
	byName := map[string]*sidecarTeamDomain{}
	for name, domain := range session {
		copied := *domain
		copied.DkimCnames = slices.Clone(domain.DkimCnames)
		if verified != nil {
			// the zone names every verified domain, so one it lacks is not verified now
			copied.Verified = false
		}
		byName[name] = &copied
	}
	for _, custom := range verified {
		domain := byName[custom.Domain]
		if domain == nil {
			domain = &sidecarTeamDomain{Domain: custom.Domain}
			byName[custom.Domain] = domain
		}
		domain.Verified = true
		domain.AcmeChallengeTarget = custom.AcmeChallengeTarget
		domain.DkimCnames = slices.Clone(custom.DkimCnames)
		domain.MailZone = custom.MailZone
	}
	domains := make([]*sidecarTeamDomain, 0, len(byName))
	for _, domain := range byName {
		domains = append(domains, domain)
	}
	slices.SortFunc(domains, func(a *sidecarTeamDomain, b *sidecarTeamDomain) int {
		return strings.Compare(a.Domain, b.Domain)
	})
	return domains
}

// A copy of what this session's actions learned, for a read.
func (self *SidecarTeam) sessionCopy() *sidecarTeamSession {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	copied := &sidecarTeamSession{domains: map[string]*sidecarTeamDomain{}}
	if self.session.idp != nil {
		idp := *self.session.idp
		copied.idp = &idp
	}
	if self.session.scim != nil {
		scim := *self.session.scim
		copied.scim = &scim
	}
	for name, domain := range self.session.domains {
		copiedDomain := *domain
		copiedDomain.DkimCnames = slices.Clone(domain.DkimCnames)
		copied.domains[name] = &copiedDomain
	}
	return copied
}

// Changes what this session learned under the lock, then reads the state again.
func (self *SidecarTeam) learn(change func(session *sidecarTeamSession)) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change(self.session)
	}()
	self.Refresh()
}

// value as JSON text.
func sidecarTeamJson(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// requestJson into request, strictly: a field it does not name refuses. An empty request is {}.
func sidecarTeamDecode(requestJson string, request any) error {
	if strings.TrimSpace(requestJson) == "" {
		requestJson = "{}"
	}
	decoder := json.NewDecoder(strings.NewReader(requestJson))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		return fmt.Errorf("team: the request is malformed: %w", err)
	}
	return nil
}
