//go:build !ios_extension && !js && !ios && !android

// The Burner inbox settings API through the app's controllers and a daemon control connection.

package sdk

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Both methods agree on their wire names and share the core's update type.
func TestMailInboxSettingsWireMatchesDaemon(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "daemon_mail.go"))
	for method, declaration := range map[string]string{
		sidecarControlMethodInboxSettings:    "urMethodMailInboxSettings",
		sidecarControlMethodInboxSettingsSet: "urMethodMailInboxSettingsSet",
	} {
		if !strings.Contains(declarations[declaration], strconv.Quote(method)) {
			t.Errorf("daemon method %s does not match %q", declaration, method)
		}
	}
	if params := declarations["urMailInboxSettingsParams"]; !strings.Contains(params, `json:"network,omitempty"`) ||
		!strings.Contains(params, "sidecar.MailInboxPreferenceUpdate") {
		t.Fatal("daemon preference params have a different shape")
	}
}

// The paired daemon sees both confirmations, partial requests, and the paired network.
// Burner shows the saved preferences and supplies the legacy defaults for unset inboxes.
func TestMailInboxSettingsRemoteBook(t *testing.T) {
	const own = "sam@net.example"
	const unset = "admin@net.example"
	const group = "family@net.example"
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	ownId := sidecar.Id{1}
	aliases := []*sidecarControlIdAddress{
		{Address: own, Kind: "id", Known: true},
		{Address: unset, Kind: "admin", Known: true},
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodInboxSettings:
			return map[string]*sidecar.MailInboxPreference{
				own: {DisplayName: "Receipts"}, group: {DisplayName: "Family", InAllInboxes: true, Notify: true},
			}, nil, true
		case sidecarControlMethodInboxSettingsSet:
			params := &sidecarControlInboxSettingsParams{}
			if err := json.Unmarshal(request.Params, params); err != nil || params.Address != own {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailClientInvalid.Error()}, true
			}
			return struct{}{}, nil, true
		case sidecarControlMethodIdList:
			return &sidecarControlIdListReply{Addresses: aliases}, nil, true
		case sidecarControlMethodMailPeople:
			return map[string]any{"people": []any{
				map[string]any{"member_id": ownId, "role": "owner", "me": true, "addresses": []string{own, unset}},
			}}, nil, true
		case sidecarControlMethodIdGroups:
			return map[string]any{"groups": []any{
				map[string]any{"address": group, "member_ids": []sidecar.Id{ownId}, "known": true},
			}}, nil, true
		case sidecarControlMethodMailCoverage:
			return &sidecarControlMailCoverageReply{Coverage: SidecarReceiverCoverageForegroundOnly}, nil, true
		case sidecarControlMethodMailVaultList, sidecarControlMethodBurnerList:
			return struct{}{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	backend.stateLock.Lock()
	backend.networkId = newId([16]byte(daemon.networkId))
	backend.stateLock.Unlock()
	book := remote.GetMail().Book()
	answer, err := book.SetInboxSettings(`{"address":"sam@net.example","in_all_inboxes":false,"notify":false}`)
	if err != nil || !strings.Contains(answer, `"ok":true`) {
		t.Fatalf("change: %s, %v", answer, err)
	}
	answer, err = book.SetInboxSettings(`{"address":"unknown@net.example","notify":false}`)
	if err != nil || !strings.Contains(answer, `"code":"MAIL_INVALID"`) {
		t.Fatalf("unknown inbox: %s, %v", answer, err)
	}
	if _, err := book.SetInboxSettings(`{"address":"sam@net.example","network":"other"}`); !errors.Is(err, errSidecarMailBookRequest) {
		t.Fatalf("out-of-shape request: %v", err)
	}

	state, body := testMailBookState(t, book)
	if len(state.Unavailable) != 0 || len(state.Addresses) != 2 || len(state.Groups) != 1 {
		t.Fatalf("book: %s", body)
	}
	first, second := state.Addresses[0], state.Addresses[1]
	if first.Address != own || !first.Mine || first.MailInboxPreference == nil ||
		*first.MailInboxPreference != (sidecar.MailInboxPreference{DisplayName: "Receipts"}) {
		t.Fatalf("configured address: %s", body)
	}
	if second.Address != unset || second.MailInboxPreference == nil ||
		*second.MailInboxPreference != (sidecar.MailInboxPreference{InAllInboxes: true, Notify: true}) {
		t.Fatalf("unset address: %s", body)
	}
	if preference := state.Groups[0].MailInboxPreference; preference == nil || preference.DisplayName != "Family" || !preference.Notify {
		t.Fatalf("shared inbox: %s", body)
	}
	readCount, writeCount := 0, 0
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodInboxSettings:
			readCount += 1
			var params sidecarControlMailParams
			if err := json.Unmarshal(request.Params, &params); err != nil || !request.UrConfirmed || params.Network != daemon.networkId.String() {
				t.Fatalf("read request: %+v, %v", request, err)
			}
		case sidecarControlMethodInboxSettingsSet:
			writeCount += 1
			var params sidecarControlInboxSettingsParams
			if err := json.Unmarshal(request.Params, &params); err != nil || !request.UrConfirmed || params.Network != daemon.networkId.String() {
				t.Fatalf("change request: %+v, %v", request, err)
			}
			if params.Address == own && (params.DisplayName != nil || params.InAllInboxes == nil || *params.InAllInboxes || params.Notify == nil || *params.Notify) {
				t.Fatalf("partial change: %s", request.Params)
			}
		}
	}
	if readCount != 1 || writeCount != 2 {
		t.Fatalf("control calls: %d reads, %d writes", readCount, writeCount)
	}
}

// On a native core without mail yet, the settings use the usual unavailable result.
func TestMailInboxSettingsNativeUnavailable(t *testing.T) {
	mail := newTestSidecarMail(t, &sidecarMailCoreBackend{})
	answer, err := mail.Book().SetInboxSettings(`{"address":"sam@net.example","notify":false}`)
	if err != nil || !strings.Contains(answer, `"code":"MAIL_UNAVAILABLE"`) {
		t.Fatalf("unbound change: %s, %v", answer, err)
	}
	state, body := testMailBookState(t, mail.Book())
	for _, unavailable := range state.Unavailable {
		if unavailable.Part == "inbox_settings" && unavailable.Code == sidecarMailCodeUnavailable {
			return
		}
	}
	t.Fatalf("unbound state: %s", body)
}
