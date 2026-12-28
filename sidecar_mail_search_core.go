//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_search_core.go -- what Burner's search
// (sidecar_mail_search_view_controller.go) asks of this Sidecar's search
// (sidecar_search.go), beside the mail that the other mail screens read.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Search (sidecar_mail_search_view_controller.go) of the mail of the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailSearchViewController(api *Api) *SidecarMailSearchViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailSearchViewController(self.ctx, source, desk, defaultSidecarMailSearchSettings())
}

// See sidecarMailSearchSource. Recent mail is searched on this device alone.
func (self *sidecarMailOwnerSource) search(
	ctx context.Context,
	query *sidecarDeskSearchQuery,
	page func(page *sidecarDeskSearchPage),
) (func(), error) {
	if query.paired {
		return self.findPaired(ctx, query, page)
	}
	engine := self.owner.GetSearch()
	if engine == nil {
		return nil, &sidecarReadError{id: SidecarSearchCodeUnavailable}
	}
	repoIds := NewIdList()
	for _, repoId := range query.repoIds {
		id, err := ParseId(repoId)
		if err != nil {
			// it would be searched everywhere without it
			return nil, &sidecarReadError{id: SidecarSearchCodeInvalid}
		}
		repoIds.Add(id)
	}
	if repoIds.Len() == 0 {
		return nil, &sidecarReadError{id: SidecarSearchCodeInvalid}
	}
	asked := &SidecarSearchQuery{
		Text: query.text, RepoIds: repoIds, Scope: SidecarSearchScopeLatest, Remote: SidecarSearchRemoteOff, SinceMillis: query.sinceMillis,
		Fuzzy: true, AllowMetered: query.allowMetered, PageSize: int32(query.pageCount),
	}
	if query.older {
		asked.Scope = SidecarSearchScopeAll
		asked.Remote = ""
	}
	handle := engine.Search(asked, sidecarSearchPages(page))
	context.AfterFunc(ctx, handle.Cancel)
	return func() { handle.More(0) }, nil
}

// Searches the mail of the device that receives it, which answers once.
func (self *sidecarMailOwnerSource) findPaired(
	ctx context.Context,
	query *sidecarDeskSearchQuery,
	page func(page *sidecarDeskSearchPage),
) (func(), error) {
	args := &sidecar.MailFindArgs{Text: query.text, SinceMillis: query.sinceMillis, Older: query.older}
	for _, repoId := range query.repoIds {
		id, err := sidecar.ParseId(repoId)
		if err != nil {
			// it would be searched everywhere without it
			return nil, &sidecarReadError{id: SidecarSearchCodeInvalid}
		}
		args.RepoIds = append(args.RepoIds, id)
	}
	go func() {
		result, err := sidecarViewCall(ctx, func(ctx context.Context) (*sidecar.MailFindResult, error) {
			mail, err := self.mail(ctx)
			if err != nil {
				return nil, err
			}
			backend, ok := mail.backend.(sidecarMailFindBackend)
			if !ok {
				return nil, errSidecarMailNotLanded("search the paired device's mail")
			}
			ctx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
			defer cancel()
			return backend.find(ctx, args)
		})
		if ctx.Err() == nil {
			page(sidecarDeskFoundPageOf(result, err))
		}
	}()
	// the answer is whole
	return func() {}, nil
}

func sidecarDeskFoundPageOf(result *sidecar.MailFindResult, err error) *sidecarDeskSearchPage {
	page := &sidecarDeskSearchPage{done: true}
	switch {
	case err != nil:
		_, page.kept = sidecar.EvsHolderOfflineOf(err)
		page.code = SidecarSearchCodeFailed
		if errors.Is(err, sidecar.ErrMailSearchUnavailable) {
			page.code = SidecarSearchCodeUnavailable
		} else if errors.Is(err, sidecar.ErrMailSearchInvalid) {
			page.code = SidecarSearchCodeInvalid
		}
		return page
	case result == nil:
		page.code = SidecarSearchCodeFailed
		return page
	}
	page.hitCount, page.limited, page.kept = len(result.Hits), result.Limited, result.Kept
	for _, hit := range result.Hits {
		if hit == nil {
			continue
		}
		shown := &sidecarDeskHit{
			repoId: hit.RepoId.String(), messageId: hit.Id, timeMillis: hit.TimeMillis, title: hit.Subject, from: hit.From, snippet: hit.Snippet,
			correction: hit.Correction, state: SidecarSearchHitPossible,
		}
		switch hit.State {
		case sidecar.SearchVerified:
			shown.state = SidecarSearchHitVerified
		case sidecar.SearchConfirmed:
			shown.state = SidecarSearchHitConfirmed
		case sidecar.SearchNear:
			shown.state = SidecarSearchHitNear
		}
		page.hits = append(page.hits, shown)
	}
	return page
}

// Searches the member's mail where it is: the core's MailClient.Find, or ur
// daemon's mail.find.
type sidecarMailFindBackend interface {
	find(ctx context.Context, args *sidecar.MailFindArgs) (*sidecar.MailFindResult, error)
}

var (
	_ sidecarMailFindBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailFindBackend = (*sidecarMailRemoteBackend)(nil)
)

// See sidecarMailFindBackend.
func (self *sidecarMailCoreBackend) find(ctx context.Context, args *sidecar.MailFindArgs) (*sidecar.MailFindResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.Find(ctx, args)
}

const sidecarControlMethodMailFind = "mail.find"

type sidecarControlMailFindParams struct {
	Network string `json:"network,omitempty"`
	sidecar.MailFindArgs
}

type sidecarControlMailFindReply struct {
	Hits    []*sidecar.MailFindHit `json:"hits"`
	Limited bool                   `json:"limited,omitempty"`
	LeftOut *sidecar.SearchLeftOut `json:"left_out,omitempty"`
	Kept    bool                   `json:"kept,omitempty"`
}

// See sidecarMailFindBackend: for the person's own app.
func (self *sidecarMailRemoteBackend) find(ctx context.Context, args *sidecar.MailFindArgs) (*sidecar.MailFindResult, error) {
	var reply *sidecarControlMailFindReply
	params := &sidecarControlMailFindParams{Network: self.network(), MailFindArgs: *args}
	if err := self.remote.call(ctx, sidecarControlMethodMailFind, params, false, &reply); err != nil {
		return nil, sidecarRemoteKnown(sidecarMailRemoteErr(err, "search mail through its daemon"), sidecar.ErrMailSearchUnavailable)
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	return &sidecar.MailFindResult{Hits: reply.Hits, Limited: reply.Limited, LeftOut: reply.LeftOut, Kept: reply.Kept}, nil
}

type sidecarSearchPages func(page *sidecarDeskSearchPage)

func (self sidecarSearchPages) SearchPage(hits *SidecarSearchHitList, progress *SidecarSearchProgress, done bool) {
	self(sidecarDeskSearchPageOf(hits, progress, done))
}

func sidecarDeskSearchPageOf(hits *SidecarSearchHitList, progress *SidecarSearchProgress, done bool) *sidecarDeskSearchPage {
	page := &sidecarDeskSearchPage{done: done}
	if hits != nil {
		page.hitCount = hits.Len()
		for _, hit := range hits.getAll() {
			if hit == nil || hit.RepoId == nil {
				continue
			}
			month, id, ok := sidecar.ParseMailMessagePath(hit.Path)
			if !ok {
				// not a message, so there is nothing to open
				continue
			}
			page.hits = append(page.hits, &sidecarDeskHit{
				repoId: hit.RepoId.String(), messageId: sidecar.MailMessageRef{Month: month, Id: id}.String(), timeMillis: hit.TimeMillis,
				title: hit.Title, from: hit.From, snippet: hit.Snippet, state: hit.State, correction: hit.Correction, by: hit.By,
			})
		}
	}
	if progress != nil {
		page.uncoveredCount = int(progress.Uncovered)
		page.limited = progress.LeftOutText || progress.LeftOutBeforeMillis != 0 || progress.LeftOutUnread
		page.waiting = progress.Waiting
		page.fetchByteCount = progress.FetchByteCount
		page.remote = progress.Remote
		page.fallback = progress.FallbackReason
		page.code = progress.Code
		if progress.RemoteBy != nil {
			page.remoteBy = sidecarDeskSearchIndexerOf(progress.RemoteBy)
		}
	}
	return page
}

// See sidecarMailSearchSource.
func (self *sidecarMailOwnerSource) readSearchMode(ctx context.Context) (string, error) {
	engine := self.owner.GetSearch()
	if engine == nil {
		return "", nil
	}
	status := engine.GetStatus(nil)
	if status == nil {
		return "", nil
	}
	return status.Remote, nil
}

// See sidecarMailSearchSource.
func (self *sidecarMailOwnerSource) readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error) {
	search := self.owner.GetSearch()
	if search == nil {
		return nil, nil
	}
	list := search.GetIndexers()
	indexers := []*sidecarDeskSearchIndexer{}
	for i := 0; i < list.Len(); i += 1 {
		if indexer := list.Get(i); indexer != nil {
			indexers = append(indexers, sidecarDeskSearchIndexerOf(indexer))
		}
	}
	return indexers, nil
}

func sidecarDeskSearchIndexerOf(indexer *SidecarIndexer) *sidecarDeskSearchIndexer {
	own := &sidecarDeskSearchIndexer{
		name: indexer.Name, state: indexer.State, own: indexer.Own, member: indexer.Member, allowed: indexer.Acknowledged,
	}
	if indexer.SidecarId != nil {
		own.sidecarId = indexer.SidecarId.String()
	}
	if indexer.MemberId != nil {
		own.memberId = indexer.MemberId.String()
	}
	return own
}

// See sidecarMailSearchSource.
func (self *sidecarMailOwnerSource) allowSearch(ctx context.Context, memberId string, allow bool) error {
	id, err := ParseId(memberId)
	search := self.owner.GetSearch()
	if err != nil || search == nil {
		return sidecarMailRefusalOf(sidecar.ErrMailClientInvalid)
	}
	return sidecarResultWrite(ctx, func(callback SidecarResultCallback) {
		search.AcknowledgeIndexer(id, allow, callback)
	})
}
