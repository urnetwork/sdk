//go:build !ios_extension

package sdk

// sidecar_team_audit_words.go -- what the events of a Team's audit log are
// called. The server's words, such as auth_key.create, are a program's. The table
// gives each a SidecarTeamAudit* value, which the apps have a sentence for. An
// event the table doesn't know has none, and shows the server's word.
//
// The server's words are the AdminEventAction* constants of its model, the
// statements in model/config_log_effects.go, and the mail records' in
// model/mail_dns_store_model.go. TestTeamAuditWordsOfTheServer reads them.

import (
	"strings"
)

// Who did it (SidecarTeamAuditRow.ActorKindId).
const (
	SidecarTeamAuditActorUser   = "user"
	SidecarTeamAuditActorClient = "client"
	SidecarTeamAuditActorApiKey = "api_key"
	// a device that signed it
	SidecarTeamAuditActorSidecar = "sidecar"
	// the identity provider's directory
	SidecarTeamAuditActorDirectory = "scim"
	// URnetwork itself
	SidecarTeamAuditActorSystem = "system"
)

// What an event was (SidecarTeamAuditRow.WordId).
const (
	SidecarTeamAuditTeamCreated    = "team_created"
	SidecarTeamAuditNetworkRenamed = "network_renamed"
	// its earlier name came back to the network
	SidecarTeamAuditNetworkNameReturned = "network_name_returned"
	// another name of the network was claimed, released or ended
	SidecarTeamAuditNetworkAliasChanged = "network_alias_changed"
	// a name was claimed for the network, such a claim was taken back, and one of
	// another network was objected to
	SidecarTeamAuditNameClaimed        = "name_claimed"
	SidecarTeamAuditNameClaimWithdrawn = "name_claim_withdrawn"
	SidecarTeamAuditNameClaimObjected  = "name_claim_objected"
	// the network got a name, or another one in its place, by a claim or a decision
	SidecarTeamAuditNameMoved = "name_moved"
	// what the network said in a dispute about a name: its answer or more time for it,
	// and its appeal
	SidecarTeamAuditNameCaseAnswered = "name_case_answered"
	SidecarTeamAuditNameCaseAppealed = "name_case_appealed"

	SidecarTeamAuditPersonInvited = "person_invited"
	// an open invite was taken back
	SidecarTeamAuditInviteRevoked = "invite_revoked"
	// a device that waited to be let in was refused, and can ask again
	SidecarTeamAuditDeviceRefused = "device_refused"
	SidecarTeamAuditPersonAdded   = "person_added"
	// an admin signed the person into the network
	SidecarTeamAuditPersonApproved = "person_approved"
	SidecarTeamAuditPersonRemoved  = "person_removed"
	// the person left by themselves
	SidecarTeamAuditPersonLeft = "person_left"
	// the person's access was ended while they stay in the Team, and given back
	SidecarTeamAuditPersonSuspended = "person_suspended"
	SidecarTeamAuditPersonRestored  = "person_restored"
	// no deadline of the sign-in provider ends the person's access any more
	SidecarTeamAuditPersonDeadlineCleared = "person_deadline_cleared"
	// the directory asks for a person, and for one no more
	SidecarTeamAuditPersonAsked     = "person_asked"
	SidecarTeamAuditPersonWithdrawn = "person_withdrawn"
	// a group of the directory, which can give a role
	SidecarTeamAuditGroupChanged = "group_changed"
	SidecarTeamAuditRolesChanged = "roles_changed"
	// whether a role follows a group at the sign-in provider, and somebody who left the
	// group and lost its role
	SidecarTeamAuditRoleFollow = "role_follow"
	SidecarTeamAuditRoleLeave  = "role_leave"
	// a signed removal of a person or a device
	SidecarTeamAuditRemovalSigned     = "removal_signed"
	SidecarTeamAuditPersonAccessEnded = "person_access_ended"
	SidecarTeamAuditDeviceAccessEnded = "device_access_ended"
	// a signed suspension of a person or a device, which can be lifted
	SidecarTeamAuditAccessSuspended = "access_suspended"
	// a device has another member who answers for it
	SidecarTeamAuditDeviceOwnerChanged = "device_owner_changed"
	// a key or a client may approve devices
	SidecarTeamAuditPreapprovalAdded = "preapproval_added"
	// it may no longer
	SidecarTeamAuditPreapprovalRemoved = "preapproval_removed"
	SidecarTeamAuditChangeProposed     = "change_proposed"
	SidecarTeamAuditChangeSigned       = "change_signed"
	// a proposed change whose time came, or devices that were gone too long
	SidecarTeamAuditChangeDue = "change_due"

	SidecarTeamAuditAuthKeyCreated     = "auth_key_created"
	SidecarTeamAuditAuthKeyRevoked     = "auth_key_revoked"
	SidecarTeamAuditApiKeyCreated      = "api_key_created"
	SidecarTeamAuditApiKeyDeleted      = "api_key_deleted"
	SidecarTeamAuditOauthClientCreated = "oauth_client_created"
	SidecarTeamAuditOauthClientRevoked = "oauth_client_revoked"

	SidecarTeamAuditProviderAdded         = "provider_added"
	SidecarTeamAuditProviderSecretChanged = "provider_secret_changed"
	SidecarTeamAuditProviderRemoved       = "provider_removed"
	// the key the Team signs in to its provider with: made, and switched to
	SidecarTeamAuditProviderKeyMade = "provider_key_made"
	SidecarTeamAuditProviderKeyUsed = "provider_key_used"
	// only the provider's sign-in is taken, and other ways are taken again
	SidecarTeamAuditSignInRequired    = "sign_in_required"
	SidecarTeamAuditSignInNotRequired = "sign_in_not_required"
	// an Owner whom the provider kept out opened its page alone
	SidecarTeamAuditSignInRepaired = "sign_in_repaired"
	// their access had ended
	SidecarTeamAuditPersonLetBackIn = "person_let_back_in"

	SidecarTeamAuditSyncTokenCreated = "sync_token_created"
	SidecarTeamAuditSyncTurnedOff    = "sync_turned_off"
	SidecarTeamAuditWebhookAdded     = "webhook_added"
	SidecarTeamAuditWebhookRemoved   = "webhook_removed"
	// it did not answer for a day, and its events were left out
	SidecarTeamAuditWebhookSkipped = "webhook_skipped"

	SidecarTeamAuditDomainAdded    = "domain_added"
	SidecarTeamAuditDomainVerified = "domain_verified"
	SidecarTeamAuditDomainRemoved  = "domain_removed"
	// the daily check no longer found its record
	SidecarTeamAuditDomainDropped  = "domain_dropped"
	SidecarTeamAuditWebNameAdded   = "web_name_added"
	SidecarTeamAuditWebNameRemoved = "web_name_removed"
	SidecarTeamAuditWebNameChecked = "web_name_checked"
	SidecarTeamAuditRecordsChanged = "records_changed"
	// the plan's limit takes records out, and gives them back
	SidecarTeamAuditRecordsPaused      = "records_paused"
	SidecarTeamAuditRecordsResumed     = "records_resumed"
	SidecarTeamAuditRecordsRestored    = "records_restored"
	SidecarTeamAuditCertificateChanged = "certificate_changed"
	SidecarTeamAuditCertificateDue     = "certificate_due"

	// mail for the whole network, by an Owner or Admin
	SidecarTeamAuditMailOff            = "mail_off"
	SidecarTeamAuditMailOn             = "mail_on"
	SidecarTeamAuditMailRecordsChanged = "mail_records_changed"
	SidecarTeamAuditMailRecordsFault   = "mail_records_fault"
	SidecarTeamAuditMailRecordsFixed   = "mail_records_fixed"
	SidecarTeamAuditMailRecordsAsked   = "mail_records_asked"

	// after a site was lost: the project did not come back, or not whole
	SidecarTeamAuditProjectNotRestored    = "project_not_restored"
	SidecarTeamAuditProjectPartlyRestored = "project_partly_restored"
	// the Team's cloud computer that keeps its search index started again
	SidecarTeamAuditIndexerRestarted = "indexer_restarted"

	// a payment page for the Team's plan was opened, and its seats are more, or less
	// from the next period on
	SidecarTeamAuditCheckoutOpened = "checkout_opened"
	SidecarTeamAuditSeatsAdded     = "seats_added"
	SidecarTeamAuditSeatsRemoved   = "seats_removed"
	// the Team pays, or no longer, for data on other networks' sites
	SidecarTeamAuditChargesOn  = "charges_on"
	SidecarTeamAuditChargesOff = "charges_off"
	// an admin disconnected an app that the person had connected
	SidecarTeamAuditAppDisconnected   = "app_disconnected"
	SidecarTeamAuditRestrictionAdded  = "restriction_added"
	SidecarTeamAuditRestrictionLifted = "restriction_lifted"
)

// The result of an event that says nothing more.
const sidecarTeamAuditResultOk = "ok"

// The server's results that are failures. Every other one, a new one too, is no
// failure to a person: a waiting renewal, for one, or a step that was replaced.
var sidecarTeamAuditFailures = map[string]bool{
	// the check of a web name was refused, or a later one of it failed
	"custom_host_caa_operator_alias": true,
	"custom_host_caa_exposed":        true,
	// a certificate's order: the core's reasons of a custom certificate, and the
	// certificate authority's own
	"tls_custom_attestation":  true,
	"tls_custom_csr":          true,
	"tls_custom_ca_refused":   true,
	"tls_custom_foreign":      true,
	"tls_custom_no_route":     true,
	"tls_custom_no_path":      true,
	"tls_custom_caa":          true,
	"tls_custom_dns":          true,
	"tls_custom_connection":   true,
	"tls_custom_tls":          true,
	"tls_custom_unauthorized": true,
}

// By the server's word for the action. One with a result behind it is for that
// result.
var sidecarTeamAuditWords = map[string]string{
	"team.create":         SidecarTeamAuditTeamCreated,
	"team_charges.on":     SidecarTeamAuditChargesOn,
	"team_charges.off":    SidecarTeamAuditChargesOff,
	"application.end":     SidecarTeamAuditAppDisconnected,
	"network.rename":      SidecarTeamAuditNetworkRenamed,
	"dns.label_reclaim":   SidecarTeamAuditNetworkNameReturned,
	"dns.alias_claim":     SidecarTeamAuditNetworkAliasChanged,
	"dns.alias_release":   SidecarTeamAuditNetworkAliasChanged,
	"dns.alias_tombstone": SidecarTeamAuditNetworkAliasChanged,

	"network.name_claim":        SidecarTeamAuditNameClaimed,
	"network.name_claim_cancel": SidecarTeamAuditNameClaimWithdrawn,
	"network.name_claim_object": SidecarTeamAuditNameClaimObjected,
	"network.name_move":         SidecarTeamAuditNameMoved,
	"network.name_case_answer":  SidecarTeamAuditNameCaseAnswered,
	"network.name_case_appeal":  SidecarTeamAuditNameCaseAppealed,

	"billing.checkout":     SidecarTeamAuditCheckoutOpened,
	"billing.seats":        SidecarTeamAuditSeatsAdded,
	"billing.seats_remove": SidecarTeamAuditSeatsRemoved,

	"compute.indexer_restart": SidecarTeamAuditIndexerRestarted,

	"member_invite.create": SidecarTeamAuditPersonInvited,
	"member_invite.revoke": SidecarTeamAuditInviteRevoked,
	"member.add":           SidecarTeamAuditPersonAdded,
	"member.remove":        SidecarTeamAuditPersonRemoved,
	"member.leave":         SidecarTeamAuditPersonLeft,
	"member.suspend":       SidecarTeamAuditPersonSuspended,
	"member.restore":       SidecarTeamAuditPersonRestored,
	"member.reauth_clear":  SidecarTeamAuditPersonDeadlineCleared,
	"scim.deactivate":      SidecarTeamAuditPersonRemoved,
	"scim.user_create":     SidecarTeamAuditPersonAsked,
	"scim.user_withdraw":   SidecarTeamAuditPersonWithdrawn,
	"scim.group":           SidecarTeamAuditGroupChanged,
	"client.remove_signed": SidecarTeamAuditRemovalSigned,

	"sidecar.waiting_refuse": SidecarTeamAuditDeviceRefused,

	"config.member_admit":       SidecarTeamAuditPersonApproved,
	"config.member_revoke":      SidecarTeamAuditPersonAccessEnded,
	"config.sidecar_revoke":     SidecarTeamAuditDeviceAccessEnded,
	"config.suspend":            SidecarTeamAuditAccessSuspended,
	"config.admin_set":          SidecarTeamAuditRolesChanged,
	"config.role_rights":        SidecarTeamAuditRolesChanged,
	"config.role_follow":        SidecarTeamAuditRoleFollow,
	"config.role_leave":         SidecarTeamAuditRoleLeave,
	"config.sponsor_set":        SidecarTeamAuditDeviceOwnerChanged,
	"config.delegation":         SidecarTeamAuditPreapprovalAdded,
	"config.delegation_revoke":  SidecarTeamAuditPreapprovalRemoved,
	"config.authority_proposal": SidecarTeamAuditChangeProposed,
	"config.authority_cosign":   SidecarTeamAuditChangeSigned,
	"config.tick":               SidecarTeamAuditChangeDue,

	"auth_key.create":     SidecarTeamAuditAuthKeyCreated,
	"auth_key.revoke":     SidecarTeamAuditAuthKeyRevoked,
	"api_key.create":      SidecarTeamAuditApiKeyCreated,
	"api_key.delete":      SidecarTeamAuditApiKeyDeleted,
	"oauth_client.create": SidecarTeamAuditOauthClientCreated,
	"oauth_client.revoke": SidecarTeamAuditOauthClientRevoked,

	"idp.add":              SidecarTeamAuditProviderAdded,
	"idp.secret":           SidecarTeamAuditProviderSecretChanged,
	"idp.remove":           SidecarTeamAuditProviderRemoved,
	"idp.key_make":         SidecarTeamAuditProviderKeyMade,
	"idp.key_use":          SidecarTeamAuditProviderKeyUsed,
	"sso_required.on":      SidecarTeamAuditSignInRequired,
	"sso_required.off":     SidecarTeamAuditSignInNotRequired,
	"idp.repair_sign_in":   SidecarTeamAuditSignInRepaired,
	"member.readmit":       SidecarTeamAuditPersonLetBackIn,
	"scim_token.issue":     SidecarTeamAuditSyncTokenCreated,
	"scim_token.remove":    SidecarTeamAuditSyncTurnedOff,
	"audit_webhook.add":    SidecarTeamAuditWebhookAdded,
	"audit_webhook.remove": SidecarTeamAuditWebhookRemoved,
	"audit_webhook.skip":   SidecarTeamAuditWebhookSkipped,

	"domain.add":                  SidecarTeamAuditDomainAdded,
	"domain.verify":               SidecarTeamAuditDomainVerified,
	"domain.remove":               SidecarTeamAuditDomainRemoved,
	"domain.drop":                 SidecarTeamAuditDomainDropped,
	"dns.custom_host_add":         SidecarTeamAuditWebNameAdded,
	"dns.custom_host_remove":      SidecarTeamAuditWebNameRemoved,
	"dns.custom_host_caa":         SidecarTeamAuditWebNameChecked,
	"dns.records":                 SidecarTeamAuditRecordsChanged,
	"dns.key_record":              SidecarTeamAuditRecordsChanged,
	"dns.dkim_key":                SidecarTeamAuditRecordsChanged,
	"dns.dkim_key_delete":         SidecarTeamAuditRecordsChanged,
	"dns.quota_withhold":          SidecarTeamAuditRecordsPaused,
	"dns.quota_withhold withheld": SidecarTeamAuditRecordsPaused,
	"dns.quota_withhold released": SidecarTeamAuditRecordsResumed,
	"dns.restore":                 SidecarTeamAuditRecordsRestored,
	"dns.restore listed":          SidecarTeamAuditRecordsRestored,

	"tls.custom":                         SidecarTeamAuditCertificateChanged,
	"tls.custom tls_custom_renewal_due":  SidecarTeamAuditCertificateDue,
	"tls.custom tls_custom_renewal_late": SidecarTeamAuditCertificateDue,

	"mail.disable":                            SidecarTeamAuditMailOff,
	"mail.enable":                             SidecarTeamAuditMailOn,
	sidecarTeamAuditMailRecords:               SidecarTeamAuditMailRecordsChanged,
	sidecarTeamAuditMailRecords + "fault":     SidecarTeamAuditMailRecordsFault,
	sidecarTeamAuditMailRecords + "clear":     SidecarTeamAuditMailRecordsFixed,
	sidecarTeamAuditMailRecords + "repair":    SidecarTeamAuditMailRecordsFixed,
	sidecarTeamAuditMailRecords + "requested": SidecarTeamAuditMailRecordsAsked,

	"restore.repo_not_reseeded":        SidecarTeamAuditProjectNotRestored,
	"restore.repo_not_reseeded listed": SidecarTeamAuditProjectNotRestored,
	"restore.repo_under_reseed":        SidecarTeamAuditProjectPartlyRestored,
	"restore.repo_under_reseed listed": SidecarTeamAuditProjectPartlyRestored,
	"restore.repo_content_lost":        SidecarTeamAuditProjectPartlyRestored,
	"restore.repo_content_lost listed": SidecarTeamAuditProjectPartlyRestored,
	"abuse.action":                     SidecarTeamAuditRestrictionAdded,
	"abuse.lift":                       SidecarTeamAuditRestrictionLifted,
}

// The mail records' actions, whose rest names the step and the policy.
const sidecarTeamAuditMailRecords = "mail.records."

// What an event was, a SidecarTeamAudit* value or "" for one not known here, and
// whether that says its result too.
func sidecarTeamAuditWord(action string, result string) (word string, resultTold bool) {
	if word, ok := sidecarTeamAuditWords[action+" "+result]; ok {
		return word, true
	}
	resultTold = result == "" || result == sidecarTeamAuditResultOk
	if word, ok := sidecarTeamAuditWords[action]; ok {
		return word, resultTold
	}
	if strings.HasPrefix(action, sidecarTeamAuditMailRecords) {
		return sidecarTeamAuditWords[sidecarTeamAuditMailRecords], resultTold
	}
	return "", resultTold
}
