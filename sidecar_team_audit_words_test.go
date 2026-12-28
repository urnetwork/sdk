//go:build !ios_extension

package sdk

// sidecar_team_audit_words_test.go -- each word the server writes in a Team's
// audit log has a sentence, and one it doesn't write shows as it is.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Words the server doesn't write yet: whether a role follows a group is signed into
// the log (owner decision 1593), and the server keeps no event of it.
var testTeamAuditComingActions = strings.Fields(`config.role_follow`)

// What the server writes, as its source says it: the AdminEventAction* constants,
// the two of an abuse case and of a restore, config_log_effects.go's statements,
// and the mail records' actions.
var testTeamAuditServerActions = strings.Fields(`
	api_key.create api_key.delete auth_key.create auth_key.revoke oauth_client.create oauth_client.revoke
	audit_webhook.add audit_webhook.remove audit_webhook.skip client.remove_signed
	dns.alias_claim dns.alias_release dns.alias_tombstone dns.custom_host_add dns.custom_host_caa
	dns.custom_host_remove dns.dkim_key dns.dkim_key_delete dns.key_record dns.label_reclaim
	dns.quota_withhold dns.records dns.restore tls.custom
	domain.add domain.drop domain.remove domain.verify
	idp.add idp.secret idp.remove idp.key_make idp.key_use idp.repair_sign_in sso_required.on sso_required.off member.readmit
	member.add member.leave member.remove member.restore member.suspend member.reauth_clear member_invite.create
	member_invite.revoke network.rename sidecar.waiting_refuse team.create team_charges.on team_charges.off application.end
	network.name_claim network.name_claim_cancel network.name_claim_object network.name_move network.name_case_answer network.name_case_appeal
	billing.checkout billing.seats billing.seats_remove compute.indexer_restart
	scim.deactivate scim.group scim.user_create scim.user_withdraw scim_token.issue scim_token.remove
	restore.repo_not_reseeded restore.repo_under_reseed restore.repo_content_lost abuse.action abuse.lift
	config.tick config.sidecar_revoke config.member_revoke config.admin_set config.member_admit
	config.role_rights config.role_leave config.sponsor_set config.delegation config.delegation_revoke config.suspend
	config.authority_proposal config.authority_cosign
	mail.disable mail.enable
	mail.records.requested mail.records.fault mail.records.clear mail.records.repair
	mail.records.connect.policy mail.records.manage.none mail.records.leave.reject mail.records.stop
`)

func TestTeamAuditWords(t *testing.T) {
	for _, action := range slices.Concat(testTeamAuditServerActions, testTeamAuditComingActions) {
		if word, resultTold := sidecarTeamAuditWord(action, "ok"); word == "" || !resultTold {
			t.Errorf("%s: %q, result told %t", action, word, resultTold)
		}
	}
	for _, each := range []struct {
		action     string
		result     string
		word       string
		resultTold bool
	}{
		{"auth_key.create", "ok", SidecarTeamAuditAuthKeyCreated, true},
		{"member.remove", "", SidecarTeamAuditPersonRemoved, true},
		{"member.leave", "", SidecarTeamAuditPersonLeft, true},
		{"member.suspend", "", SidecarTeamAuditPersonSuspended, true},
		{"member.restore", "", SidecarTeamAuditPersonRestored, true},
		{"member_invite.revoke", "ok", SidecarTeamAuditInviteRevoked, true},
		{"sidecar.waiting_refuse", "ok", SidecarTeamAuditDeviceRefused, true},
		// the result makes it another thing, which the word says
		{"dns.quota_withhold", "withheld", SidecarTeamAuditRecordsPaused, true},
		{"dns.quota_withhold", "released", SidecarTeamAuditRecordsResumed, true},
		{"tls.custom", "tls_custom_renewal_due", SidecarTeamAuditCertificateDue, true},
		{"restore.repo_not_reseeded", "listed", SidecarTeamAuditProjectNotRestored, true},
		{"restore.repo_content_lost", "listed", SidecarTeamAuditProjectPartlyRestored, true},
		// the result stands beside a word that doesn't say it
		{"tls.custom", "tls_custom_queue_stalled", SidecarTeamAuditCertificateChanged, false},
		{"dns.custom_host_add", "weak_mode", SidecarTeamAuditWebNameAdded, false},
		{"mail.records.step.quarantine", "ok", SidecarTeamAuditMailRecordsChanged, true},
		// not known here: the server's word shows
		{"member.role_set", "ok", "", true},
		{"config.genesis", "refused", "", false},
		{"", "", "", true},
	} {
		if word, resultTold := sidecarTeamAuditWord(each.action, each.result); word != each.word || resultTold != each.resultTold {
			t.Errorf("%s %s: %q, result told %t", each.action, each.result, word, resultTold)
		}
	}
}

// The row says of a failure that it failed, and of no other result: not of one
// that the word tells, of one that is no failure, or of one that nobody knows.
func TestTeamAuditFailures(t *testing.T) {
	for _, each := range []struct {
		action string
		result string
		failed bool
	}{
		{"tls.custom", "tls_custom_ca_refused", true},
		{"dns.custom_host_caa", "custom_host_caa_exposed", true},
		{"auth_key.create", "ok", false},
		{"dns.quota_withhold", "withheld", false},
		{"tls.custom", "tls_custom_renewal_due", false},
		{"tls.custom", "tls_custom_queue_stalled", false},
		{"tls.custom", "tls_custom_superseded", false},
		{"dns.custom_host_add", "weak_mode", false},
		{"auth_key.create", "a_result_of_tomorrow", false},
	} {
		row := sidecarTeamAuditRowOf(&sidecarTeamAdminEvent{Action: each.action, Result: each.result}, nil, nil)
		if row.ResultFailed != each.failed || row.ResultId != each.result {
			t.Errorf("%s %s: failed %t, %q", each.action, each.result, row.ResultFailed, row.ResultId)
		}
	}
}

// Results of the server that are no failure.
var testTeamAuditServerResults = strings.Fields(`
	ok withheld released listed weak_mode tls_account_rollover_due
	tls_custom_renewal_due tls_custom_renewal_late tls_custom_one_orderer tls_custom_queue_stalled
`)

// The server's source beside this one says the same words as the lists above, so a
// new one is noticed here.
func TestTeamAuditWordsOfTheServer(t *testing.T) {
	const server = "../server"
	if _, err := os.Stat(server); err != nil {
		t.Skipf("the server's source isn't beside this one: %v", err)
	}
	constant := regexp.MustCompile(`(?m)^\s*(?:const )?(?:Admin|admin|closeAdmin)EventAction\w+ *= *"([^"]+)"`)
	statements := regexp.MustCompile(`(?s)configLogEffectTypes = map\[bridge\.SignedType\]bool\{(.*?)\n\}`)
	statement := regexp.MustCompile(`SignedType_SIGNED_([A-Z_]+): *true`)
	result := regexp.MustCompile(`(?m)^\s*(?:const )?(?:Admin|admin|closeAdmin)EventResult\w+ *= *"([^"]+)"`)
	mail := regexp.MustCompile(`mailDns(?:Target)?Event\(ctx, tx, [\w.]+, "([a-z.]+)"`)
	found := []string{"config.tick"}
	for _, pattern := range []string{"model/*.go", "controller/*.go", "sidecarrestore/*.go", "scim/*.go"} {
		paths, err := filepath.Glob(filepath.Join(server, pattern))
		if err != nil || len(paths) == 0 {
			t.Fatalf("%s: %d files, %v", pattern, len(paths), err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, match := range constant.FindAllSubmatch(source, -1) {
				// the prefix of the statements
				if action := string(match[1]); action != "config." {
					found = append(found, action)
				}
			}
			for _, match := range result.FindAllSubmatch(source, -1) {
				// the prefix of a certificate's reasons
				if each := string(match[1]); each != "tls_custom_" && sidecarTeamAuditFailures[each] == slices.Contains(testTeamAuditServerResults, each) {
					t.Errorf("the server writes the result %s: say here whether it is a failure", each)
				}
			}
			for _, match := range mail.FindAllSubmatch(source, -1) {
				found = append(found, sidecarTeamAuditMailRecords+strings.TrimSuffix(string(match[1]), "."))
			}
			if match := statements.FindSubmatch(source); match != nil {
				for _, each := range statement.FindAllSubmatch(match[1], -1) {
					found = append(found, "config."+strings.ToLower(string(each[1])))
				}
			}
		}
	}
	for _, action := range found {
		if word, _ := sidecarTeamAuditWord(action, "ok"); word == "" {
			t.Errorf("the server writes %s, which has no sentence", action)
		}
	}
	for _, action := range testTeamAuditComingActions {
		if slices.Contains(found, action) {
			t.Errorf("the server writes %s now: it goes with the others", action)
		}
	}
	for _, action := range testTeamAuditServerActions {
		// a mail action is built from its step and the policy
		if !slices.Contains(found, action) && !strings.HasPrefix(action, sidecarTeamAuditMailRecords) {
			t.Errorf("the server no longer writes %s", action)
		}
	}
	t.Logf("%d words in the server's source", len(found))
}
