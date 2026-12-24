//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The page's calls against ur daemon's own methods (the root's
// provider_key_daemon.go, which builds on computers alone, as this file does):
// the names, which of them the person confirms, and every params whole.

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func TestSidecarTeamOwnKeysOfTheCoresAnswer(t *testing.T) {
	members := &sidecar.MemberProviderKeys{Allowed: sidecar.MemberProviderKeysSome, Reason: sidecar.MemberProviderKeysNotDevice}
	now, err := sidecarTeamOwnKeysOf(members, nil)
	if err != nil || *now != (sidecarTeamOwnKeysNow{allowed: true, some: true, reason: SidecarTeamNotHere}) {
		t.Errorf("it is %+v, %v", now, err)
	}
	// a network that takes no such rules isn't one whose rules this device couldn't read, here or through the daemon
	for _, test := range []struct {
		err    error
		absent bool
	}{
		{sidecar.ErrAuthFeatureOff, true},
		{&sidecarControlError{Message: sidecar.ErrAuthFeatureOff.Error()}, true},
		{&sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}, true},
		{sidecar.ErrComputePolicyUnread, false},
		{&sidecarControlError{Message: sidecar.ErrComputePolicyUnread.Error()}, false},
	} {
		now, err := sidecarTeamOwnKeysOf(nil, test.err)
		if test.absent != (err == nil && now != nil && now.absent) || !test.absent && err == nil {
			t.Errorf("%v: it is %+v, %v", test.err, now, err)
		}
	}
}

func TestSidecarProviderKeysWireMatchesTheDaemon(t *testing.T) {
	draft := sidecar.ProviderKeyDraft{Provider: "custom", Label: "work", Address: "https://models.example.net/v1", Key: []byte(testProviderKeyTyped), Unchecked: true}
	for _, test := range []struct {
		own     string
		daemon  string
		confirm bool
		params  any
		into    any
	}{
		{own: sidecarControlMethodProviderKeyList, daemon: sidecar.DaemonMethodProviderKeyList, params: &sidecarProviderKeyListParams{Network: "acme"}, into: &sidecar.DaemonProviderKeyListParams{}},
		{own: sidecarControlMethodProviderKeyUsage, daemon: sidecar.DaemonMethodProviderKeyUsage, params: &sidecarProviderKeyListParams{Network: "acme"}, into: &sidecar.DaemonProviderKeyListParams{}},
		{
			own: sidecarControlMethodProviderKeyText, daemon: sidecar.DaemonMethodProviderKeyText,
			params: &sidecarProviderKeyTextParams{Network: "acme", Provider: "xai", Locale: "de"}, into: &sidecar.DaemonProviderKeyTextParams{},
		},
		{
			own: sidecarControlMethodProviderKeyCheck, daemon: sidecar.DaemonMethodProviderKeyCheck, confirm: true,
			params: &sidecarProviderKeyDraftParams{Network: "acme", ProviderKeyDraft: draft}, into: &sidecar.DaemonProviderKeyDraftParams{},
		},
		{
			own: sidecarControlMethodProviderKeyConnect, daemon: sidecar.DaemonMethodProviderKeyConnect, confirm: true,
			params: &sidecarProviderKeyDraftParams{Network: "acme", ProviderKeyDraft: draft}, into: &sidecar.DaemonProviderKeyDraftParams{},
		},
		{
			own: sidecarControlMethodProviderKeyChoose, daemon: sidecar.DaemonMethodProviderKeyChoose, confirm: true,
			params: &sidecarProviderKeyChooseParams{Network: "acme", Slug: "workkey", Choice: &sidecar.ProviderKeyChoice{NoLimit: true}}, into: &sidecar.DaemonProviderKeyChooseParams{},
		},
		{
			own: sidecarControlMethodProviderKeyAnswer, daemon: sidecar.DaemonMethodProviderKeyAnswer, confirm: true,
			params: &sidecarProviderKeyAnswerParams{Network: "acme", Slug: "workkey", SavedMs: 5, Keep: true}, into: &sidecar.DaemonProviderKeyAnswerParams{},
		},
		{
			own: sidecarControlMethodProviderKeyKeep, daemon: sidecar.DaemonMethodProviderKeyKeep, confirm: true,
			params: &sidecarProviderKeyKeepParams{Network: "acme", Slug: "workkey", SidecarIds: []sidecar.Id{sidecar.NewId()}}, into: &sidecar.DaemonProviderKeyKeepParams{},
		},
		{
			own: sidecarControlMethodProviderKeyRecheck, daemon: sidecar.DaemonMethodProviderKeyRecheck,
			params: &sidecarProviderKeySlugParams{Network: "acme", Slug: "workkey"}, into: &sidecar.DaemonProviderKeySlugParams{},
		},
		{
			own: sidecarControlMethodProviderKeyGateway, daemon: sidecar.DaemonMethodProviderKeyGateway, confirm: true,
			params: &sidecarProviderKeyGatewayParams{Network: "acme", Slug: "workkey", Harness: "codex", On: true, Warning: "text"}, into: &sidecar.DaemonProviderKeyGatewayParams{},
		},
		{
			own: sidecarControlMethodProviderKeyRemove, daemon: sidecar.DaemonMethodProviderKeyRemove, confirm: true,
			params: &sidecarProviderKeySlugParams{Network: "acme", Slug: "workkey"}, into: &sidecar.DaemonProviderKeySlugParams{},
		},
		{
			own: sidecarControlMethodProviderKeyMembers, daemon: sidecar.DaemonMethodProviderKeyMembers,
			params: &sidecarProviderKeyListParams{Network: "acme"}, into: &sidecar.DaemonProviderKeyListParams{},
		},
		{
			own: sidecarControlMethodProviderKeySetMembers, daemon: sidecar.DaemonMethodProviderKeySetMembers, confirm: true,
			params: &sidecarTeamOwnKeysParams{Network: "acme", Allowed: true}, into: &sidecar.DaemonProviderKeyMembersParams{},
		},
	} {
		connect.AssertEqual(t, test.own, test.daemon)
		found := false
		for _, method := range (&sidecar.ProviderKeyDaemonArgs{}).Methods() {
			if method.Name == test.daemon {
				found = true
				connect.AssertEqual(t, []any{test.own, method.Confirm}, []any{test.own, test.confirm})
			}
		}
		connect.AssertEqual(t, []any{test.own, found}, []any{test.own, true})
		sent, err := json.Marshal(test.params)
		connect.AssertEqual(t, err, nil)
		decoder := json.NewDecoder(bytes.NewReader(sent))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(test.into); err != nil {
			t.Errorf("%s: %v", test.own, err)
			continue
		}
		again, err := json.Marshal(test.into)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, string(again), string(sent))
	}
}
