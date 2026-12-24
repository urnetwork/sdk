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

// Words of the server's work for owner decision 1145, which this branch's server
// doesn't have yet. They go with the others once it does.
var testTeamAuditComingActions = strings.Fields(`team_charges.on team_charges.off application.end`)

// What the server writes, as its source says it: the AdminEventAction* constants,
// the two of an abuse case and of a restore, config_log_effects.go's statements,
// and the mail records' actions.
var testTeamAuditServerActions = strings.Fields(`
	api_key.create api_key.delete auth_key.create auth_key.revoke oauth_client.create oauth_client.revoke
	audit_webhook.add audit_webhook.remove audit_webhook.skip client.remove_signed
	dns.alias_claim dns.alias_release dns.alias_tombstone dns.custom_host_add dns.custom_host_caa
	dns.custom_host_remove dns.dkim_key dns.dkim_key_delete dns.key_record dns.label_reclaim
	dns.quota_withhold dns.records dns.restore tls.custom
	domain.add domain.drop domain.remove domain.verify idp.add
	member.add member.remove member_invite.create network.rename team.create
	scim.deactivate scim.group scim.user_create scim.user_withdraw scim_token.issue scim_token.remove
	restore.repo_not_reseeded restore.repo_under_reseed abuse.action abuse.lift
	config.tick config.sidecar_revoke config.member_revoke config.admin_set config.member_admit
	config.sponsor_set config.delegation config.authority_proposal config.authority_cosign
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
		// the result makes it another thing, which the word says
		{"dns.quota_withhold", "withheld", SidecarTeamAuditRecordsPaused, true},
		{"dns.quota_withhold", "released", SidecarTeamAuditRecordsResumed, true},
		{"tls.custom", "tls_custom_renewal_due", SidecarTeamAuditCertificateDue, true},
		{"restore.repo_not_reseeded", "listed", SidecarTeamAuditProjectNotRestored, true},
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

// The server's source beside this one says the same words as the list above, so a
// new one is noticed here.
func TestTeamAuditWordsOfTheServer(t *testing.T) {
	const server = "../server"
	if _, err := os.Stat(server); err != nil {
		t.Skipf("the server's source isn't beside this one: %v", err)
	}
	constant := regexp.MustCompile(`(?m)^\s*(?:const )?(?:Admin|admin|closeAdmin)EventAction\w+ *= *"([^"]+)"`)
	statements := regexp.MustCompile(`(?s)configLogEffectTypes = map\[bridge\.SignedType\]bool\{(.*?)\n\}`)
	statement := regexp.MustCompile(`SignedType_SIGNED_([A-Z_]+): *true`)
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
	for _, action := range testTeamAuditServerActions {
		// a mail action is built from its step and the policy
		if !slices.Contains(found, action) && !strings.HasPrefix(action, sidecarTeamAuditMailRecords) {
			t.Errorf("the server no longer writes %s", action)
		}
	}
	t.Logf("%d words in the server's source", len(found))
}
