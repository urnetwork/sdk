//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_search_core_test.go -- a paired device's search between Burner's
// controller and the core: that it goes to the mail and not to this device's
// engine, and what each answer comes to.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The mail of a paired device, which searches where it is.
type testMailFindBackend struct {
	*testMailReadBackend
	args   chan *sidecar.MailFindArgs
	result *sidecar.MailFindResult
	err    error
}

func (self *testMailFindBackend) find(ctx context.Context, args *sidecar.MailFindArgs) (*sidecar.MailFindResult, error) {
	self.args <- args
	return self.result, self.err
}

func TestMailSearchPairedAsksTheMail(t *testing.T) {
	repoId := sidecar.NewId()
	backend := &testMailFindBackend{
		testMailReadBackend: newTestMailReadBackend(), args: make(chan *sidecar.MailFindArgs, 1),
		result: &sidecar.MailFindResult{Limited: true, Kept: true, Hits: []*sidecar.MailFindHit{
			{RepoId: repoId, Id: "202612/a", TimeMillis: 7, From: "Sam", Subject: "Lease", Snippet: "the lease", State: sidecar.SearchVerified},
			{RepoId: repoId, Id: "202612/b", State: sidecar.SearchNear, Correction: "leash"}, {RepoId: repoId, Id: "202612/c", State: sidecar.SearchPossible},
		}},
	}
	source := newTestMailOwnerSource(t, backend)
	search := func(query *sidecarDeskSearchQuery) *sidecarDeskSearchPage {
		t.Helper()
		pages := make(chan *sidecarDeskSearchPage, 1)
		more, err := source.search(t.Context(), query, func(page *sidecarDeskSearchPage) { pages <- page })
		if err != nil {
			t.Fatal(err)
		}
		more()
		select {
		case page := <-pages:
			return page
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
			return nil
		}
	}
	query := &sidecarDeskSearchQuery{text: "lease", repoIds: []string{repoId.String()}, paired: true, older: true, sinceMillis: 5}
	page := search(query)
	if args := <-backend.args; args.Text != "lease" || len(args.RepoIds) != 1 || args.RepoIds[0] != repoId || !args.Older || args.SinceMillis != 5 {
		t.Errorf("it asked %+v", args)
	}
	if !page.done || !page.kept || !page.limited || page.code != "" || page.hitCount != 3 || len(page.hits) != 3 {
		t.Fatalf("the page is %+v", page)
	}
	first := sidecarDeskHit{
		repoId: repoId.String(), messageId: "202612/a", timeMillis: 7, title: "Lease", from: "Sam", snippet: "the lease", state: SidecarSearchHitVerified,
	}
	if *page.hits[0] != first || page.hits[1].state != SidecarSearchHitNear || page.hits[1].correction != "leash" || page.hits[2].state != SidecarSearchHitPossible {
		t.Errorf("the matches are %+v, %+v, %+v", page.hits[0], page.hits[1], page.hits[2])
	}
	for _, refused := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrMailSearchUnavailable, SidecarSearchCodeUnavailable}, {sidecar.ErrMailSearchInvalid, SidecarSearchCodeInvalid}, {errors.New("else"), SidecarSearchCodeFailed},
	} {
		backend.result, backend.err = nil, refused.err
		page := search(query)
		<-backend.args
		if page.code != refused.code || !page.done || len(page.hits) != 0 {
			t.Errorf("%v comes to %+v", refused.err, page)
		}
	}
	// a repo that does not read never makes it a search of everything
	if _, err := source.search(t.Context(), &sidecarDeskSearchQuery{text: "lease", repoIds: []string{"x"}, paired: true}, func(page *sidecarDeskSearchPage) {}); err == nil || len(backend.args) != 0 {
		t.Errorf("a repo that does not read: %v", err)
	}
}

func TestMailSearchPairedThroughTheDaemon(t *testing.T) {
	repoId := sidecar.NewId()
	said := ""
	var refusal error
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		encoded, _ := json.Marshal(params)
		said = method + " " + string(encoded)
		if refusal != nil {
			return refusal
		}
		return json.Unmarshal([]byte(`{"hits":[{"repo_id":"`+repoId.String()+`","id":"202612/a","subject":"Lease","state":1}],"kept":true}`), reply)
	}}}
	result, err := backend.find(t.Context(), &sidecar.MailFindArgs{Text: "lease", RepoIds: []sidecar.Id{repoId}, Older: true})
	if err != nil || len(result.Hits) != 1 || result.Hits[0].RepoId != repoId || !result.Kept || result.Limited {
		t.Fatalf("it found %+v: %v", result, err)
	}
	if said != `mail.find {"network":"a-network","text":"lease","repo_ids":["`+repoId.String()+`"],"older":true}` {
		t.Errorf("it said %s", said)
	}
	refusal = &sidecarControlError{Message: "mail.find: " + sidecar.ErrMailSearchUnavailable.Error()}
	if _, err := backend.find(t.Context(), &sidecar.MailFindArgs{Text: "lease"}); !errors.Is(err, sidecar.ErrMailSearchUnavailable) {
		t.Errorf("a daemon without an engine: %v", err)
	}
}
