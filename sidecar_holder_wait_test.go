//go:build !ios_extension && !js && !ios && !android

package sdk

// What a person asks of their files, mail or search at this app is a call that somebody waits for (a store's holder that
// is away is then asked at once, sidecar/storage_holder_wait.go): each service's context says so to its backend.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A mail backend that says whether somebody waited for each message sent.
type testWaitedMailBackend struct {
	*testMailBackend
	waited chan bool
}

func (self *testWaitedMailBackend) send(ctx context.Context, draft *SidecarDraft) (string, error) {
	self.waited <- sidecar.HolderWaited(ctx)
	return self.testMailBackend.send(ctx, draft)
}

// A search backend that says whether somebody waited for each status read.
type testWaitedSearchBackend struct {
	*testSearchBackend
	waited chan bool
}

func (self *testWaitedSearchBackend) status(ctx context.Context, repoId *sidecar.Id) (*SidecarSearchStatus, error) {
	self.waited <- sidecar.HolderWaited(ctx)
	return self.testSearchBackend.status(ctx, repoId)
}

func TestSidecarServicesSayThatSomebodyWaits(t *testing.T) {
	files := newTestSidecarEvsBackend()
	filesWaited := make(chan bool, 1)
	files.hook = func(ctx context.Context, call string) error {
		filesWaited <- sidecar.HolderWaited(ctx)
		return sidecar.ErrEvsPathAbsent
	}
	evs := newSidecarEvs(t.Context(), files, defaultSidecarEvsSettings())
	defer evs.close()
	read := newTestEvsCallback[*SidecarBytes]()
	evs.ReadHead(testEvsRepoId(1), "readme", read)
	if result, err := read.await(t); err != nil || result.Code != sidecarEvsCodeNotFound {
		t.Fatalf("the read: %+v, %v", result, err)
	}

	mailBackend := &testWaitedMailBackend{testMailBackend: &testMailBackend{}, waited: make(chan bool, 1)}
	mail := newSidecarMail(t.Context(), mailBackend, defaultSidecarMailSettings())
	defer mail.close()
	to := NewStringList()
	to.Add("someone@mail.example")
	sent := newTestEvsCallback[*SidecarResult]()
	mail.Send(&SidecarDraft{From: "me@mail.example", To: to}, sent)
	if result, err := sent.await(t); err != nil || !result.Ok {
		t.Fatalf("the message: %+v, %v", result, err)
	}

	searchBackend := &testWaitedSearchBackend{testSearchBackend: newTestSearchBackend(), waited: make(chan bool, 1)}
	search := newSidecarSearch(t.Context(), searchBackend, defaultSidecarSearchSettings(), nil)
	defer search.close()
	search.GetStatus(nil)

	for _, asked := range []struct {
		name   string
		waited chan bool
	}{
		{"files", filesWaited}, {"mail", mailBackend.waited}, {"search", searchBackend.waited},
	} {
		// each call above has answered, so its backend was asked
		if waited := <-asked.waited; !waited {
			t.Errorf("%s: the backend was not told that somebody waits for the answer", asked.name)
		}
	}
}
