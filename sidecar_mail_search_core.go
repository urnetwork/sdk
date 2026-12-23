//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_search_core.go -- what Burner's search
// (sidecar_mail_search_view_controller.go) asks of this Sidecar's search
// (sidecar_search.go), beside the mail that the other mail screens read.

import (
	"context"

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
