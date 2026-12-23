//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// sidecar_mail_outbox_core_test.go -- whose the Outbox is, and until when.

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The Outbox stays with the sign-in: the next Sidecar has the words written in
// the one before, and another member or enrollment has none of them.
func TestMailOutboxIsKeptWithTheSignIn(t *testing.T) {
	world := newTestViewMember(t)
	form := &sidecarMailForm{text: "words"}
	open := func(source *testMailPost) *sidecarMailOutbox {
		return sidecarMailOutboxOf(world.api, world.enrollment, source)
	}
	holds := func(outbox *sidecarMailOutbox, count int, when string) {
		t.Helper()
		done := make(chan int, 1)
		outbox.do(func() { done <- len(outbox.current().sends) })
		if held := <-done; held != count {
			t.Fatalf("%s: it holds %d", when, held)
		}
	}
	first := open(newTestMailPost())
	first.save(&sidecarMailSend{key: "1", form: form})
	holds(first, 1, "written")
	if second := open(newTestMailPost()); second != first {
		t.Fatal("the next Sidecar has another")
	}
	holds(first, 1, "the next Sidecar")

	world.enroll(func(enrollment *sidecarViewEnrollment) bool {
		enrollment.sidecarId = sidecar.NewId()
		return true
	})
	enrolled := open(newTestMailPost())
	if enrolled == first {
		t.Fatal("another enrollment has the same one")
	}
	enrolled.save(&sidecarMailSend{key: "2", form: form})
	holds(enrolled, 1, "written after")
	world.api.SetByJwt("")
	enrolled.save(&sidecarMailSend{key: "3", form: form})
	holds(enrolled, 0, "signed out")
	world.api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, sidecar.NewId().String()))
	other := open(newTestMailPost())
	if other == enrolled {
		t.Fatal("another member has the same one")
	}
	holds(other, 0, "another member")

	// a Sidecar that is closed, locked or not enrolled takes nothing from it
	other.save(&sidecarMailSend{key: "4", form: form})
	nobody := (&Sidecar{ctx: t.Context(), closed: true}).mailOutboxOf(world.api, newTestMailPost())
	if nobody == other {
		t.Fatal("a closed Sidecar has the member's")
	}
	nobody.save(&sidecarMailSend{key: "5", form: form})
	holds(nobody, 0, "nobody enrolled")
	holds(other, 1, "beside a closed Sidecar")

	world.api.Close()
	for range 100 {
		sidecarMailOutboxes.stateLock.Lock()
		held := sidecarMailOutboxes.held[world.api]
		sidecarMailOutboxes.stateLock.Unlock()
		if held == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the Outbox outlives its Api")
}
