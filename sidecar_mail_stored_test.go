//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// sidecar_mail_stored_test.go -- where the person's choice "Send when approved"
// is kept: on this device, for them alone, and gone with their sign-in
// (local_state_send_when_approved.go).

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSendWhenApprovedIsOnePersonsOnThisDevice(t *testing.T) {
	const network, member = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	home := t.TempDir()
	store := newLocalState(t.Context(), home)
	defer store.Close()
	if err := store.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)); err != nil {
		t.Fatal(err)
	}
	set := func(on bool) {
		t.Helper()
		if err := store.setSendWhenApproved(network, member, on); err != nil {
			t.Fatal(err)
		}
	}
	if store.getSendWhenApproved(network, member) {
		t.Fatal("it is on before anybody chose it")
	}
	set(true)
	if !store.getSendWhenApproved(network, member) {
		t.Error("the choice was not kept")
	}
	for _, other := range [][2]string{{network, network}, {member, member}, {"", ""}, {network, ""}} {
		if store.getSendWhenApproved(other[0], other[1]) {
			t.Errorf("another person, %q of %q, has the choice", other[1], other[0])
		}
	}
	set(false)
	if store.getSendWhenApproved(network, member) {
		t.Error("the choice was not taken back")
	}
	// a record that cannot be read is no choice
	path := filepath.Join(store.localStorageDir, sendWhenApprovedFileName)
	for _, text := range []string{"", "true", "{", `{}`, `{"network_id":"` + network + `"}`} {
		if err := os.WriteFile(path, []byte(text), LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
		if store.getSendWhenApproved(network, member) || store.getSendWhenApproved("", "") || store.getSendWhenApproved(network, "") {
			t.Errorf("the record %q is a choice", text)
		}
	}
	set(true)
	if err := store.Logout(); err != nil {
		t.Fatal(err)
	}
	if store.getSendWhenApproved(network, member) {
		t.Error("the choice outlived the sign-out")
	}
	// written late, for a sign-in that ended
	if set(true); store.getSendWhenApproved(network, member) {
		t.Error("the choice came back after the sign-out")
	}
}

// Offered where this device finishes what a person approves, and keeps a choice.
func TestMailOffersSendWhenApproved(t *testing.T) {
	member := newTestViewMember(t)
	store := newLocalState(t.Context(), t.TempDir())
	defer store.Close()
	open := func(backend sidecarMailBackend) *sidecarMailOwnerSource {
		source := newTestMailOwnerSource(t, backend)
		source.sidecarViewMember = member.open()
		return source
	}
	choiceOf := func(source *sidecarMailOwnerSource) sidecarDeskSendChoice {
		t.Helper()
		choice, err := source.readSendWhenApproved(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return *choice
	}
	none := open(newTestMailCompletionBackend())
	if choice := choiceOf(none); choice.offered || none.setSendWhenApproved(t.Context(), true) == nil {
		t.Error("a sign-in kept nowhere has a choice")
	}
	member.keepIn(store)
	if choice := choiceOf(open(&testMailBackend{})); choice != (sidecarDeskSendChoice{}) {
		t.Errorf("mail that cannot finish on an approval offers %+v", choice)
	}
	source := open(newTestMailCompletionBackend())
	if choice := choiceOf(source); !choice.offered || choice.on {
		t.Errorf("before anybody chose it is %+v", choice)
	}
	if err := source.setSendWhenApproved(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if choice := choiceOf(open(newTestMailCompletionBackend())); !choice.offered || !choice.on {
		t.Errorf("a later visit has %+v", choice)
	}
}
