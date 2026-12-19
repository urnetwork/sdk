//go:build !ios_extension && !js && !sidecar_http && !ios && !android && !sdk_mobile_bind

// QD-2244. A real local enrollment and API publication. Only the membership wire and the native
// assessment use scripted answers. The SDK receives no report body, evidence source or key.
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/sidecar"
)

const testGuidedMailDomain = "customer.example"
const testGuidedMailPreview = `{"domain":"customer.example","guided_policy":"preview"}`

// Each call uses a fresh signed scope on the same private enrollment.
type testGuidedMail struct {
	team                *SidecarTeam
	owner               *testTeamEnrolledOwner
	client              *sidecar.MailClient
	api                 *Api
	jwt, tier, role     string
	personal            bool
	gets, reads, copies int
	now                 time.Time
	result              func(*sidecar.GuidedMailPolicy)
	networks            func([]byte) []byte
}

// Script only the person's membership route. The inherited fixture refuses every post.
func newTestGuidedMail(t *testing.T, personal bool) *testGuidedMail {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, t.Context(), nil)
	api.networkRenewer = nil
	fixture := &testGuidedMail{owner: owner, api: api, jwt: jwt, tier: "team", role: "owner", personal: personal, now: teamTestNow}
	// Publish the same enrollment's real client without starting a receiver or a service.
	// Its absent binding must still refuse on the actual public entry point.
	client, err := owner.local.Core().Mail()
	if err != nil {
		t.Fatal(err)
	}
	fixture.client = client
	t.Cleanup(client.Close)
	owner.local.stateLock.Lock()
	owner.local.components[SidecarComponentMail] = client
	owner.local.stateLock.Unlock()
	if personal {
		fixture.jwt = credentialTestJwt(t, gojwt.MapClaims{"network_id": owner.wire.networkId.String(), "user_id": owner.memberId.String()})
		fixture.tier = "pro"
		api.SetByJwt(fixture.jwt)
	}
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		if url != teamMemberTestApiUrl+"/account/networks" || token != fixture.jwt {
			t.Error("unexpected membership request")
			return nil, errors.New("wrong request")
		}
		fixture.gets++
		body, err := json.Marshal(map[string]any{"networks": []map[string]any{{
			"network_id": owner.wire.networkId.String(), "network_name": "demo", "role": fixture.role, "tier": fixture.tier,
		}}})
		if fixture.networks != nil {
			body = fixture.networks(body)
		}
		return body, err
	})
	fixture.team = newTeamReadFixture(t, owner.local, api)
	fixture.team.now = func() time.Time { return fixture.now }
	awaitTestTeamInviteScope(t, ctx, owner)
	return fixture
}

// These two calls use the same authenticated native network. A preview has no review input.
// The independent native controls cover sealed reads and consumption against fresh evidence.
func (self *testGuidedMail) ask(t *testing.T, request string, ok bool) *sidecarTeamGuidedAnswer {
	t.Helper()
	review := strings.Repeat("d", hex.EncodedLen(sha256.Size))
	raw, err := self.team.guidedMailPolicy(self.owner.memberId.String(), request, self.personal, func(client *sidecar.MailClient, _ context.Context, got *sidecar.GuidedMailPolicyRequest) (*sidecar.GuidedMailPolicy, error) {
		self.reads++
		if client != self.client || got.Network != self.owner.wire.networkId.String() || got.Domain != testGuidedMailDomain {
			t.Fatal("another mailbox was selected")
		}
		answer := &sidecar.GuidedMailPolicy{Domain: testGuidedMailDomain, Current: "none", Next: "quarantine"}
		if got.Review == "" {
			answer.Review = review
		} else {
			if got.Review != review {
				t.Fatal("app input reached the native reviewer")
			}
			self.copies++
			answer.Record = "v=DMARC1; p=quarantine; sp=reject; np=reject; adkim=s; rua=mailto:reports@customer.example"
		}
		if self.result != nil {
			self.result(answer)
		}
		return answer, nil
	})
	answer := &sidecarTeamGuidedAnswer{}
	if err != nil || json.Unmarshal([]byte(raw), answer) != nil || answer.Ok != ok || strings.Contains(raw, review) || strings.Contains(raw, self.jwt) {
		t.Fatalf("invalid response or disallowed data after %d reads", self.reads)
	}
	if !ok {
		var refusal sidecarTeamRefusal
		if json.Unmarshal([]byte(raw), &refusal) != nil || refusal.Code == "" || *answer != (sidecarTeamGuidedAnswer{}) {
			t.Fatal("refusal disclosed the offer")
		}
	} else {
		encoded, err := json.Marshal(answer)
		if err != nil || raw != string(encoded) || answer.Domain != testGuidedMailDomain {
			t.Fatal("unexpected extra fields or answer order")
		}
	}
	return answer
}

// Form the same affirmative decision as the app using only a returned challenge.
func (self *testGuidedMail) preview(t *testing.T) string {
	t.Helper()
	answer := self.ask(t, testGuidedMailPreview, true)
	if answer.Record != "" || len(answer.Challenge) != 32 || strings.ToLower(answer.Challenge) != answer.Challenge {
		t.Fatal("the preview is not an opaque SDK challenge")
	}
	return `{"domain":"customer.example","guided_policy":"copy","accepted":true,"challenge":"` + answer.Challenge + `"}`
}

// The first transition preserves stronger subdomain settings and all reporting tags.
func TestTeamGuidedMailOwner(t *testing.T) {
	fixture := newTestGuidedMail(t, false)
	decision := fixture.preview(t)
	answer := fixture.ask(t, decision, true)
	if answer.Challenge != "" || answer.Current != "none" || answer.Next != "quarantine" ||
		answer.Record != "v=DMARC1; p=quarantine; sp=reject; np=reject; adkim=s; rua=mailto:reports@customer.example" {
		t.Fatal("the exact confirmed TXT was not preserved")
	}
	fixture.ask(t, decision, false)
	if fixture.copies != 1 || fixture.reads != 2 || fixture.gets != 4 {
		t.Fatal("a confirmation was reused or a tier was not checked")
	}
}

// The implicit personal owner can confirm exactly one second step.
func TestTeamGuidedMailPersonalOwner(t *testing.T) {
	fixture := newTestGuidedMail(t, true)
	for _, tier := range []string{"free", "team"} {
		fixture.tier = tier
		fixture.ask(t, testGuidedMailPreview, false)
	}
	if fixture.reads != 0 {
		t.Fatal("a personal owner without the pro tier opened local evidence")
	}
	fixture.tier = "pro"
	fixture.result = func(reply *sidecar.GuidedMailPolicy) {
		reply.Current = "quarantine"
		reply.Next = "reject"
		if reply.Record != "" {
			reply.Record = "v=DMARC1; p=reject; adkim=s;"
		}
	}
	decision := fixture.preview(t)
	answer := fixture.ask(t, decision, true)
	if answer.Current != "quarantine" || answer.Next != "reject" || answer.Record != "v=DMARC1; p=reject; adkim=s;" {
		t.Fatal("wrong second step")
	}
	if raw, err := fixture.team.ChangeMailDomain(fixture.owner.memberId.String(), testGuidedMailPreview); err != nil || !strings.Contains(raw, `"ok":false`) {
		t.Fatal("a Team route accepted a personal sign-in")
	}
}

// The public routes reject other authority and combinations before a membership GET or a native read.
func TestTeamGuidedMailRequest(t *testing.T) {
	f := newTestGuidedMail(t, false)
	actor := f.owner.memberId.String()
	denied := func(body string, err error) {
		t.Helper()
		var refusal sidecarTeamRefusal
		if err != nil || json.Unmarshal([]byte(body), &refusal) != nil || refusal.Ok || refusal.Code == "" {
			t.Fatal("the public entry did not refuse")
		}
	}
	for _, request := range []string{
		`{"domain":"customer.example","guided_policy":"preview","mail_policy":"preview"}`,
		`{"domain":"customer.example","guided_policy":"preview","manage":false}`,
		`{"domain":"customer.example","guided_policy":"preview","groups":["dmarc"]}`,
		`{"domain":"customer.example","guided_policy":"preview","accepted":null}`,
		`{"domain":"customer.example","guided_policy":"preview","challenge":""}`,
		`{"domain":"customer.example","guided_policy":"preview","network":"other"}`,
		`{"domain":"customer.example","guided_policy":"preview","sources":[]}`,
		`{"domain":"customer.example","guided_policy":"preview","record":"v=DMARC1; p=none"}`,
		`{"domain":"customer.example","guided_policy":"preview","guided_policy":"preview"}`,
		`{"domain":"customer.example","Guided_Policy":"preview"}`,
		`{"domain":"customer.example","guided_policy":null}`,
		`{"domain":"customer.example","guided_policy":"apply"}`,
		`{"domain":"CUSTOMER.example","guided_policy":"preview"}`,
		`{"domain":"customer.example.","guided_policy":"preview"}`,
		`{"domain":"customer.example","guided_policy":"copy","accepted":true}`,
		`{"domain":"customer.example","guided_policy":"copy","challenge":"someone"}`,
	} {
		denied(f.team.ChangeMailDomain(actor, request))
	}
	denied(f.team.ChangePersonalMailDomain(actor, testGuidedMailPreview))
	denied(f.team.ChangeMailDomain(sidecar.NewId().String(), testGuidedMailPreview))
	if f.gets != 0 {
		t.Fatal("unreviewed request dispatched")
	}
}

// The same-user daemon may read roles but may never open the device's evidence.
func TestTeamGuidedMailRemote(t *testing.T) {
	f := newTestTeamMailPolicy(t, false)
	raw, err := f.change(f.identity, testGuidedMailPreview)
	var refusal sidecarTeamRefusal
	if err != nil || json.Unmarshal([]byte(raw), &refusal) != nil || refusal.Ok || refusal.Code != sidecarTeamCodeUnavailable || f.gets.Load() != 0 || f.posts.Load() != 0 {
		t.Fatal("a desktop daemon received the guided read")
	}
}

// Exercise the actual unbound reader, a disappearing component and a missing one.
func TestTeamGuidedMailRequiresComponent(t *testing.T) {
	f := newTestGuidedMail(t, false)
	actor := f.owner.memberId.String()
	unavailable := func(gets int) {
		t.Helper()
		raw, err := f.team.ChangeMailDomain(actor, testGuidedMailPreview)
		var refusal sidecarTeamRefusal
		if err != nil || json.Unmarshal([]byte(raw), &refusal) != nil || refusal.Ok || refusal.Code != sidecarTeamCodeUnavailable || f.gets != gets || f.team.guidedMailReview != nil {
			t.Fatal("the device offered a policy without a current mail binding")
		}
	}
	unavailable(1)
	decision := f.preview(t)
	f.networks = func(body []byte) []byte {
		if f.copies == 1 {
			f.owner.local.stateLock.Lock()
			delete(f.owner.local.components, SidecarComponentMail)
			f.owner.local.stateLock.Unlock()
		}
		return body
	}
	f.ask(t, decision, false)
	unavailable(5)
}

// Each disclosure has a separate challenge and lifecycle.
func TestTeamGuidedMailIndependentConsent(t *testing.T) {
	f := newTestGuidedMail(t, false)
	held := &sidecarTeamMailPolicyReview{}
	f.team.mailPolicyReview = held
	before := f.team.mailPolicyEpoch
	decision := f.preview(t)
	if f.team.mailPolicyReview != held || f.team.mailPolicyEpoch != before {
		t.Fatal("a certificate disclosure was replaced")
	}
	actor := f.owner.memberId.String()
	raw, err := f.team.ChangeMailDomain(actor, `{"domain":"customer.example","mail_policy":"accept"}`)
	if err != nil || !strings.Contains(raw, `"ok":false`) || f.team.mailPolicyReview != nil {
		t.Fatal("malformed certificate consent did not retire only its own review")
	}
	f.ask(t, decision, true)
}

// Replaced, malformed or declined decisions cannot be repaired by replay.
func TestTeamGuidedMailConsent(t *testing.T) {
	f := newTestGuidedMail(t, false)
	first := f.preview(t)
	second := f.preview(t)
	if first == second {
		t.Fatal("reused the retired challenge")
	}
	f.ask(t, first, false)
	f.ask(t, second, false)
	for _, change := range [][2]string{
		{`"accepted":true`, `"accepted":false`},
		{`"accepted":true,`, ``},
		{`"accepted":true`, `"accepted":true,"accepted":true`},
		{`"challenge":"`, `"challenge":"extra`},
		{testGuidedMailDomain, "other.example"},
		{`"guided_policy":"copy"`, `"guided_policy":"copy","manage":true`},
	} {
		decision := f.preview(t)
		f.ask(t, strings.Replace(decision, change[0], change[1], 1), false)
		f.ask(t, decision, false)
	}
	if f.copies != 0 {
		t.Fatal("an altered or replayed decision reached the device")
	}
}

// Expiry, rollback and restored identities or transports invalidate the original review.
func TestTeamGuidedMailLifetime(t *testing.T) {
	f := newTestGuidedMail(t, false)
	expired := f.preview(t)
	f.now = f.now.Add(sidecar.DefaultMailGuidedSettings().ReviewLifetime)
	f.ask(t, expired, false)
	rollback := f.preview(t)
	f.now = f.now.Add(-time.Nanosecond)
	f.ask(t, rollback, false)
	restored := f.preview(t)
	f.team.SetApi(nil)
	f.team.SetApi(f.api)
	f.ask(t, restored, false)
	replaced := f.preview(t)
	f.api.setHttpGetRaw(f.api.transportHttpGetRaw())
	f.ask(t, replaced, false)
	signedOut := f.preview(t)
	f.api.SetByJwt("")
	f.api.SetByJwt(f.jwt)
	f.ask(t, signedOut, false)
	if f.copies != 0 {
		t.Fatal("a retired authority reached the device")
	}
}

// Current role and complete membership evidence must agree before a device read.
func TestTeamGuidedMailTier(t *testing.T) {
	f := newTestGuidedMail(t, false)
	for _, tier := range []string{"free", "pro", "", "future"} {
		f.tier = tier
		f.ask(t, testGuidedMailPreview, false)
	}
	f.tier = "team"
	f.role = "admin"
	f.ask(t, testGuidedMailPreview, false)
	f.role = "owner"
	f.networks = func([]byte) []byte { return []byte(`{"networks":[]}`) }
	f.ask(t, testGuidedMailPreview, false)
	f.networks = func(body []byte) []byte {
		return []byte(strings.Replace(string(body), `{"networks":`, `{"more":true,"networks":`, 1))
	}
	f.ask(t, testGuidedMailPreview, false)
	f.networks = func(body []byte) []byte {
		return []byte(strings.Replace(string(body), `"tier":"team"`, `"tier":"free","tier":"team"`, 1))
	}
	f.ask(t, testGuidedMailPreview, false)
	f.networks = func(body []byte) []byte {
		row := strings.TrimSuffix(strings.TrimPrefix(string(body), `{"networks":[`), `]}`)
		return []byte(`{"networks":[` + row + "," + row + `]}`)
	}
	f.ask(t, testGuidedMailPreview, false)
	if f.reads != 0 {
		t.Fatal("unproven membership opened local evidence")
	}
	f.networks = nil
	decision := f.preview(t)
	f.tier = "free"
	f.ask(t, decision, false)
	f.tier = "team"
	f.ask(t, decision, false)
	if f.copies != 0 {
		t.Fatal("authority loss did not retire the approval")
	}
}

// Retire a completed native answer on tier, request or sign-in changes.
func TestTeamGuidedMailChangedAtRelease(t *testing.T) {
	f := newTestGuidedMail(t, false)
	decision := f.preview(t)
	f.result = func(*sidecar.GuidedMailPolicy) { f.tier = "free" }
	f.ask(t, decision, false)
	f.result = nil
	f.tier = "team"
	f.ask(t, decision, false)
	late := f.preview(t)
	f.result = func(*sidecar.GuidedMailPolicy) { f.team.takeGuidedMailReview() }
	f.ask(t, late, false)
	f.result = nil
	closed := f.preview(t)
	f.networks = func(body []byte) []byte {
		if f.copies == 3 {
			f.team.SetApi(nil)
		}
		return body
	}
	f.ask(t, closed, false)
	if f.copies != 3 {
		t.Fatal("a release guard was not exercised")
	}
}

// A preview must name exactly the reviewed domain and one step, without a copyable record.
func TestTeamGuidedMailOffer(t *testing.T) {
	f := newTestGuidedMail(t, false)
	for _, change := range []func(*sidecar.GuidedMailPolicy){
		func(r *sidecar.GuidedMailPolicy) { *r = sidecar.GuidedMailPolicy{} },
		func(r *sidecar.GuidedMailPolicy) { r.Domain = "alias.example" },
		func(r *sidecar.GuidedMailPolicy) { r.Next = "reject" },
		func(r *sidecar.GuidedMailPolicy) { r.Current = "reject" },
		func(r *sidecar.GuidedMailPolicy) { r.Review = "" },
		func(r *sidecar.GuidedMailPolicy) { r.Review = strings.Repeat("d", hex.EncodedLen(sha256.Size-1)) },
		func(r *sidecar.GuidedMailPolicy) { r.Review = strings.Repeat("d", hex.EncodedLen(sha256.Size+1)) },
		func(r *sidecar.GuidedMailPolicy) { r.Review = strings.Repeat("g", hex.EncodedLen(sha256.Size)) },
		func(r *sidecar.GuidedMailPolicy) { r.Review = strings.Repeat("D", hex.EncodedLen(sha256.Size)) },
		func(r *sidecar.GuidedMailPolicy) { r.Record = "v=DMARC1; p=quarantine; adkim=s" },
	} {
		f.result = change
		f.ask(t, testGuidedMailPreview, false)
		if f.team.guidedMailReview != nil {
			t.Fatal("an invalid device suggestion left a challenge")
		}
	}
	if f.reads != 10 || f.copies != 0 {
		t.Fatal("the device reply controls did not all run")
	}
}

// The final device answer must match the offer and lifetime without returning a review.
func TestTeamGuidedMailCopy(t *testing.T) {
	f := newTestGuidedMail(t, false)
	wrong := f.preview(t)
	f.result = func(r *sidecar.GuidedMailPolicy) {
		r.Current, r.Next = "quarantine", "reject"
		r.Record = "v=DMARC1; p=reject; adkim=s"
	}
	f.ask(t, wrong, false)
	f.result = nil
	echo := f.preview(t)
	f.result = func(r *sidecar.GuidedMailPolicy) { r.Review = strings.Repeat("d", hex.EncodedLen(sha256.Size)) }
	f.ask(t, echo, false)
	f.result = nil
	expired := f.preview(t)
	f.result = func(r *sidecar.GuidedMailPolicy) {
		f.now = f.now.Add(sidecar.DefaultMailGuidedSettings().ReviewLifetime)
	}
	f.ask(t, expired, false)
	f.result = nil
	altered := f.preview(t)
	f.result = func(r *sidecar.GuidedMailPolicy) { r.Record = "v=DMARC1; p=none; adkim=s" }
	f.ask(t, altered, false)
	if f.copies != 4 {
		t.Fatal("one of the invalid copies did not reach validation")
	}
}

// Allow extensions without permitting a second policy, relaxed alignment or injected text.
func TestTeamGuidedMailRecord(t *testing.T) {
	limit := sidecar.DefaultMailGuidedSettings().RecordBytes
	line := "v=DMARC1; P = quarantine ; sp=reject; adkim=s; rua=mailto:ops@customer.example?x=y&l=c;"
	if !guidedMailRecord(line, "quarantine", len(line)) {
		t.Fatal("a valid extended record was refused")
	}
	for _, record := range []string{
		"", strings.Repeat(" ", limit) + line, line + "\n", line + "\x00", line + "z=é",
		"v=DMARC1; p=none; adkim=s", "v=DMARC1; p=quarantine; P=reject; adkim=s",
		"p=quarantine; v=DMARC1; adkim=s", "v=DMARC1; adkim=s",
		"v=DMARC1; p=quarantine; adkim=r", "v=DMARC1; p=quarantine; adkim=s; broken",
		"v=DMARC1; p=quarantine; adkim=s; rua=",
	} {
		if guidedMailRecord(record, "quarantine", limit) {
			t.Fatal("allowed a malformed or weakened answer")
		}
	}
}
