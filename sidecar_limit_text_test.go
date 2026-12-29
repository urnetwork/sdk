//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/urnetwork/sidecar"
)

// Every key that a refusal can carry has its words in the store the apps draw from, in English the core's own, which ur
// says, and in every other language with the same placeholders.
func TestEveryLimitHasItsWordsInTheApps(t *testing.T) {
	if _, err := os.Stat("../localizations/keys"); err != nil {
		t.Skip("no localizations beside this module")
	}
	now := time.UnixMilli(1_790_000_000_000)
	sentences := map[string]string{}
	for _, sentence := range sidecar.QuotaSentences() {
		sentences[sentence.Key] = sentence.English
	}
	for _, key := range append([]sidecar.QuotaRefusalKey{{Key: "a_limit_of_later"}}, sidecar.QuotaRefusalKeys...) {
		for _, refusal := range []*sidecar.QuotaRefusal{
			{LimitKey: key.Key, Limit: 5, Used: 5},
			{LimitKey: key.Key, Limit: 5, Used: 5, Upgrade: true, RetryAfterMs: 1000},
			{LimitKey: key.Key, Limit: 5, Used: 5, UntilMs: now.Add(time.Hour).UnixMilli()},
		} {
			text := sidecarLimitTextOf(refusal, now)
			if text.FactKey == "" || sentences[text.FactKey] == "" || text.HelpKey != "" && sentences[text.HelpKey] == "" || text.OfferKey != "" && sentences[text.OfferKey] == "" {
				t.Errorf("%s: %+v", key.Key, text)
			}
			if (text.OfferKey == "") != (text.OfferId == "") || (text.UsedSize == nil) != (text.LimitSize == nil) {
				t.Errorf("%s: %+v", key.Key, text)
			}
		}
	}
	placeholder := regexp.MustCompile(`\{[a-z]+\}`)
	held := func(text string) string {
		names := []string{}
		for _, name := range []string{"{used}", "{limit}", "{time}", "{date}"} {
			if count := strings.Count(text, name); count != 0 {
				names = append(names, strings.Repeat(name, count))
			}
		}
		if len(placeholder.FindAllString(text, -1)) != strings.Count(strings.Join(names, ""), "{") {
			return "another"
		}
		return strings.Join(names, " ")
	}
	for key, english := range sentences {
		data, err := os.ReadFile("../localizations/keys/" + key + ".yaml")
		if err != nil {
			t.Errorf("%s has no words: %v", key, err)
			continue
		}
		var store struct {
			Localizations map[string]string `yaml:"localizations"`
		}
		if err := yaml.Unmarshal(data, &store); err != nil {
			t.Errorf("%s: %v", key, err)
			continue
		}
		if store.Localizations["en"] != english {
			t.Errorf("%s reads %q in the apps and %q in ur", key, store.Localizations["en"], english)
		}
		if len(store.Localizations) < 20 {
			t.Errorf("%s is in %d languages", key, len(store.Localizations))
		}
		for language, text := range store.Localizations {
			if held(text) != held(english) {
				t.Errorf("%s in %s holds %q, not %q", key, language, held(text), held(english))
			}
		}
	}
}

// A name that a limit ended says which and what helps; from a ur that names no limit, that there is one.
func TestSidecarPublishNameSaysItsLimit(t *testing.T) {
	state := &sidecarPublishNameState{}
	until := time.Now().Add(72 * time.Hour).UnixMilli()
	for _, c := range []struct {
		limit *sidecar.QuotaRefusal
		fact  string
		help  string
		offer string
	}{
		{limit: &sidecar.QuotaRefusal{LimitKey: sidecar.AclTlsEndpointsLimitKey, Limit: 1, Used: 1, Upgrade: true}, fact: "limit_fact_addresses", help: "limit_help_stop", offer: "limit_help_stop_plan"},
		{limit: &sidecar.QuotaRefusal{LimitKey: sidecar.AclTlsEndpointsLimitKey, Limit: 1, Used: 1, UntilMs: until}, fact: "limit_fact_addresses", help: "limit_help_new"},
		{fact: "limit_fact_other", help: "limit_help_later"},
	} {
		name := state.nameOf(&sidecar.TlsName{Key: "a", State: sidecar.TlsNameEnded, Ended: sidecar.TlsNameEndLimit, Limit: c.limit})
		if name.EndedId != SidecarPublishNameEndedLimit || name.Limit == nil || name.Limit.FactKey != c.fact || name.Limit.HelpKey != c.help || name.Limit.OfferKey != c.offer {
			t.Fatalf("%+v, %+v", name, name.Limit)
		}
		if c.limit != nil && (name.Limit.Used != 1 || name.Limit.Limit != 1 || name.Limit.UntilMillis != c.limit.UntilMs) {
			t.Fatalf("%+v", name.Limit)
		}
	}
	if name := state.nameOf(&sidecar.TlsName{Key: "a", State: sidecar.TlsNameEnded, Ended: sidecar.TlsNameEndTime}); name.Limit != nil {
		t.Fatalf("%+v", name.Limit)
	}
}

// Mail that waits at a limit of the plan says which and until when, as the daemon's reply carries it, and mail that a
// new network keeps inside says until which day.
func TestSidecarMailSaysItsLimit(t *testing.T) {
	now := time.UnixMilli(1_790_000_000_000)
	reply := &sidecarControlMailSendResultReply{}
	if err := json.Unmarshal([]byte(`{"domains":[
		{"domain":"a.example","outcome":3,"retry_after_ms":3600000,"update_time_ms":1789998200000,"limit":{"limit_key":"smtp_bytes_per_day","limit":5242880,"used":5300000,"retry_after_ms":0,"upgrade":true}},
		{"domain":"b.example","outcome":3,"retry_after_ms":3600000,"update_time_ms":1789998200000}]}`), reply); err != nil {
		t.Fatal(err)
	}
	outcomes := sidecarDeskOutcomesOf(reply.smtpSendResult())
	if len(outcomes) != 2 || outcomes[0].limit == nil || outcomes[1].limit != nil {
		t.Fatalf("%+v", outcomes)
	}
	limit := sidecarSendResultDomainsOf(reply.smtpSendResult(), now).Get(0).Limit
	if limit.FactKey != "limit_fact_mail_size_day" || limit.OfferKey != "limit_help_wait_plan" || limit.OfferId != SidecarLimitOfferPlan || limit.UntilMillis != now.Add(30*time.Minute).UnixMilli() || limit.UntilIsDay ||
		limit.UsedSize == nil || limit.UsedSize.Tenths != 53 || limit.UsedSize.Unit != SidecarMailSizeMegabyte || limit.LimitSize.Tenths != 52 {
		t.Fatalf("%+v, %+v of %+v", limit, limit.UsedSize, limit.LimitSize)
	}

	until := time.Now().Add(72 * time.Hour).UnixMilli()
	_, err := sidecarMailSubmitted(&sidecar.MailSendResult{Recipients: []*sidecar.MailSendRecipient{
		{Outcome: sidecar.MailSendInternetRefused, Limit: &sidecar.QuotaRefusal{LimitKey: sidecar.QuotaTextMailOutside, UntilMs: until}},
	}})
	if limit := sidecarMailLimitOf(err); err == nil || limit == nil || limit.FactKey != "limit_fact_mail_outside" || limit.HelpKey != "limit_help_new_mail" || limit.UntilMillis != until || !limit.UntilIsDay {
		t.Fatalf("%v, %+v", err, limit)
	}
	if _, err := sidecarMailSubmitted(&sidecar.MailSendResult{Recipients: []*sidecar.MailSendRecipient{{Outcome: sidecar.MailSendUnknown}}}); err == nil || sidecarMailLimitOf(err) != nil {
		t.Fatalf("%v", err)
	}
}

// A new device refused at the network's number of connected devices says so.
func TestSidecarLimitTextOfDevice(t *testing.T) {
	refusal := &AuthNetworkClientError{}
	if err := json.Unmarshal([]byte(`{"client_limit_exceeded":true,"message":"","limit_key":"concurrent_clients","limit":2000,"used":2000}`), refusal); err != nil {
		t.Fatal(err)
	}
	if text := sidecarLimitTextOf(sidecarDeviceLimitOf(refusal), time.Now()); text.FactKey != "limit_fact_devices" || text.HelpKey != "limit_help_disconnect" || text.OfferKey != "" || text.Used != 2000 || text.Limit != 2000 {
		t.Fatalf("%+v", text)
	}
}

// A mail that was sent before is told as not sent, with when.
func TestSidecarMailSentBeforeIsNotSent(t *testing.T) {
	at := time.Date(2026, 12, 26, 15, 4, 5, 0, time.UTC)
	sendId, err := sidecarMailSubmitted(&sidecar.MailSendResult{SentBefore: at})
	result := sidecarMailResultOf(sendId, err)
	if result.Ok || result.Code != SidecarMailErrorSentBefore || result.Value != strconv.FormatInt(at.UnixMilli(), 10) || sidecarMailMayHaveSent(sidecarMailRefusalOf(err)) {
		t.Fatalf("%+v", result)
	}
}
