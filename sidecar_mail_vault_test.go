//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The core's entry crosses with its fields, its password and notes, and without its TOTP secret or earlier passwords.
func TestMailVaultEntryCrossesWithoutItsTotpSecret(t *testing.T) {
	entryId := sidecar.Id{0x21}
	entry := sidecarVaultEntryOf(&protocol.VaultEntry{
		EntryId: entryId.Bytes(), Address: "you@otter-4821.net.example", Title: "Shop", Username: "you", Password: "synthetic-password",
		PasswordHistory: []string{"synthetic-earlier-password"},
		Totp:            &protocol.VaultTotp{Secret: []byte("synthetic-totp-secret"), Digits: 6, Period: 30},
		Urls:            []string{"https://shop.example"}, Notes: "a synthetic note", Created: 1000, Updated: 2000,
		State: protocol.VaultEntryState_VAULT_ENTRY_BURNED,
	})
	if entry.EntryId == nil || entry.EntryId.id != [16]byte(entryId) || entry.Address != "you@otter-4821.net.example" || entry.Password != "synthetic-password" ||
		entry.Notes != "a synthetic note" || !entry.HasTotp || entry.State != "burned" || entry.CreatedMillis != 1000 || entry.UpdatedMillis != 2000 ||
		entry.Urls.Len() != 1 {
		t.Errorf("entry %+v", entry)
	}
	encoded, _ := json.Marshal(entry)
	for _, secret := range []string{"synthetic-totp-secret", base64.StdEncoding.EncodeToString([]byte("synthetic-totp-secret")), "synthetic-earlier-password"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("the entry carries %q", secret)
		}
	}
}

// GetVaultEntries and GetUsedAt read through the backend, and a device that is not the owner's consented one answers
// MAIL_NOT_CONSENTED for both.
func TestMailVaultReadsAndRefusals(t *testing.T) {
	backend := newTestMailBookBackend()
	backend.usedAtAnswer = map[sidecar.Id][]*SidecarUsedAt{{0x21}: {{RegistrableDomain: "shop.example", FirstMillis: 10, LastMillis: 20}}}
	mail := newTestSidecarMail(t, backend)
	entries := newTestEvsCallback[*SidecarVaultEntries]()
	mail.GetVaultEntries(entries)
	if result, err := entries.await(t); err != nil || !result.Ok || result.Entries.Len() != 2 || result.Entries.Get(0).Password != "a synthetic password" {
		t.Fatalf("entries %+v, %v", result, err)
	}
	usedAt := newTestEvsCallback[*SidecarUsedAtResult]()
	mail.GetUsedAt(newId([16]byte{0x21}), usedAt)
	if result, err := usedAt.await(t); err != nil || !result.Ok || result.UsedAt.Len() != 1 ||
		*result.UsedAt.Get(0) != (SidecarUsedAt{RegistrableDomain: "shop.example", FirstMillis: 10, LastMillis: 20}) {
		t.Errorf("used at %+v, %v", result, err)
	}

	backend.set(func() { backend.vaultErr = sidecar.ErrMailVaultNotConsented })
	refused := newTestEvsCallback[*SidecarVaultEntries]()
	mail.GetVaultEntries(refused)
	if result, err := refused.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeNotConsented {
		t.Errorf("a device that is not consented read %+v, %v", result, err)
	}
	refusedUsedAt := newTestEvsCallback[*SidecarUsedAtResult]()
	mail.GetUsedAt(newId([16]byte{0x21}), refusedUsedAt)
	if result, err := refusedUsedAt.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeNotConsented {
		t.Errorf("a device that is not consented read Used at %+v, %v", result, err)
	}
}

// On the remote backend every vault call goes to its daemon method sent confirmed, the person's act in the app's UI;
// an update carries only the fields it names and a new TOTP's secret with its algorithm's word; the replies map back,
// which secrets an entry holds with them, and a daemon that sent one anyway would show none.
func TestMailVaultRemoteCallsAreConfirmed(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	entryId := sidecar.Id{0x21}
	entryReply := map[string]any{
		"entry_id": entryId, "address": "shop@otter-4821.net.example", "title": "shop.example", "password": "a synthetic password",
		"urls": []string{"https://shop.example"}, "has_password": true, "has_notes": true, "has_totp": true, "created_ms": 1000, "state": "live",
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailVaultList:
			return map[string]any{"entries": []any{entryReply}}, nil, true
		case sidecarControlMethodMailVaultGet, sidecarControlMethodMailVaultPut:
			return map[string]any{"entry": entryReply}, nil, true
		case sidecarControlMethodMailVaultRemove:
			return map[string]any{}, nil, true
		case sidecarControlMethodMailVaultUsedAt:
			return map[string]any{"used_at": []any{map[string]any{"registrable_domain": "shop.example", "first_ms": 10, "last_ms": 20}}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail()
	book := mail.Book()

	entries := newTestEvsCallback[*SidecarVaultEntries]()
	mail.GetVaultEntries(entries)
	if result, err := entries.await(t); err != nil || !result.Ok || result.Entries.Len() != 1 || result.Entries.Get(0).Password != "" ||
		!result.Entries.Get(0).HasPassword || !result.Entries.Get(0).HasNotes || !result.Entries.Get(0).HasTotp || result.Entries.Get(0).Urls.Len() != 1 {
		t.Fatalf("entries %+v, %v", result, err)
	}
	if entryJson, err := book.Entry(entryId.String()); err != nil || !strings.Contains(entryJson, `"has_password":true`) ||
		strings.Contains(entryJson, "a synthetic password") {
		t.Fatalf("an entry %s, %v", entryJson, err)
	}
	if putJson, err := book.PutEntry(`{"title":"a new title","rotate":true,"totp":{"secret_base32":"GEZDGNBVGY3TQOJQ","algorithm":"sha256","digits":8,"period":60}}`); err != nil ||
		!strings.Contains(putJson, `"ok":true`) {
		t.Fatalf("a put %s, %v", putJson, err)
	}
	if deleteJson, err := book.DeleteEntry(entryId.String()); err != nil || !strings.Contains(deleteJson, `"ok":true`) {
		t.Fatalf("a delete %s, %v", deleteJson, err)
	}
	if usedAtJson, err := book.UsedAt(entryId.String()); err != nil || !strings.Contains(usedAtJson, `"registrable_domain":"shop.example"`) {
		t.Fatalf("used at %s, %v", usedAtJson, err)
	}

	vaultMethods := map[string]bool{
		sidecarControlMethodMailVaultList: true, sidecarControlMethodMailVaultGet: true, sidecarControlMethodMailVaultPut: true,
		sidecarControlMethodMailVaultRemove: true, sidecarControlMethodMailVaultUsedAt: true,
	}
	seen := 0
	for _, request := range daemon.seen() {
		if !vaultMethods[request.Method] {
			continue
		}
		seen += 1
		if !request.UrConfirmed {
			t.Errorf("%s went unconfirmed", request.Method)
		}
		if request.Method != sidecarControlMethodMailVaultPut {
			continue
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		// the network rides along where the pairing bound one
		delete(params, "network")
		totp, _ := params["totp"].(map[string]any)
		if len(params) != 3 || params["title"] != "a new title" || params["rotate"] != true || totp == nil || totp["algorithm"] != "sha256" ||
			totp["digits"] != float64(8) || totp["secret"] != base64.StdEncoding.EncodeToString([]byte("1234567890")) {
			t.Errorf("the put's params %s", request.Params)
		}
	}
	if seen != 5 {
		t.Errorf("%d vault calls reached the daemon", seen)
	}
}
