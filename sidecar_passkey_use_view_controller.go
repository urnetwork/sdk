//go:build !ios_extension && !js

package sdk

// sidecar_passkey_use_view_controller.go -- one saved passkey and how to sign in with it
// on a computer (sidecar DESIGN.md §15.8; D-UI-172): it answers in a web browser that
// URnetwork's extension is connected in, so the page opens the site there, and first
// says so where no browser is connected.
//
// The page signs nothing itself: the site asks in the browser, and the person unlocks
// the computer there. Nothing here is a secret, and nothing is logged.

import (
	"context"
	"net/url"
	"strings"
)

// Called when the page changed. Read GetSnapshot; the call says nothing more, and comes
// on a Go thread.
type SidecarPasskeyUseListener interface {
	PasskeyUseChanged()
}

// Never logged.
type SidecarPasskeyUseSnapshot struct {
	Version int64 `json:"version"`
	// empty where the login is gone or holds no passkey
	Read *SidecarReadState `json:"read"`
	// the site that the passkey is for, by its host, and the account there
	Site     string `json:"site"`
	Username string `json:"username"`
	// what the page's button opens
	Url string `json:"url"`
	// a browser here is connected to Burner, so the passkey can be used in it
	Ready bool `json:"ready"`
	// where it isn't: the page Web browsers can help
	CanConnect bool `json:"can_connect"`
}

type sidecarPasskeyUse struct {
	site       string
	username   string
	url        string
	ready      bool
	canConnect bool
}

type sidecarPasskeyUseSource interface {
	sidecarViewMember
	// Tells changed when the browsers changed.
	listenBrowsers(changed func()) Sub
	// Nil where the login is gone or holds no passkey.
	readPasskeyUse(ctx context.Context, entryId string) (*sidecarPasskeyUse, error)
}

type sidecarPasskeyUseState struct {
	read sidecarRead
	use  sidecarPasskeyUse
}

// The page. Its methods return at once and are safe for concurrent use.
type SidecarPasskeyUseViewController struct {
	*sidecarView[sidecarPasskeyUseState]
	told sidecarViewFold

	// the view's goroutine's own
	reader *sidecarReader[sidecarPasskeyUseState, *sidecarPasskeyUse]
}

// The passkey of the login entryId (SidecarMailLogin.Key), for the member signed in to
// api. The app opens one with the page and closes it with the page.
func (self *Sidecar) OpenPasskeyUseViewController(api *Api, entryId string) *SidecarPasskeyUseViewController {
	entryId = idTextOf(entryId)
	_, source := self.mailDeskOf(api)
	return newSidecarPasskeyUseViewController(self.ctx, source, entryId, defaultSidecarViewSettings())
}

func newSidecarPasskeyUseViewController(ctx context.Context, source sidecarPasskeyUseSource, entryId string, settings *sidecarViewSettings) *SidecarPasskeyUseViewController {
	self := &SidecarPasskeyUseViewController{}
	self.sidecarView = newSidecarView(ctx, settings, sidecarPasskeyUseState{}, sidecarViewHooks[sidecarPasskeyUseState]{
		member: source,
		left:   func(state *sidecarPasskeyUseState) { state.read.hidden = SidecarReadNotAllowed },
		start: func() {
			self.keep(source.listenBrowsers(func() {
				self.told.do(self.do, func() { self.reader.ask(false) })
			}))
			self.reader.ask(false)
		},
		forget: func(state *sidecarPasskeyUseState) {
			if state.read.hidden != "" {
				state.use = sidecarPasskeyUse{}
			}
		},
	})
	self.reader = &sidecarReader[sidecarPasskeyUseState, *sidecarPasskeyUse]{
		view:   self.sidecarView,
		readOf: func(state *sidecarPasskeyUseState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarPasskeyUse, error) {
			return source.readPasskeyUse(ctx, entryId)
		},
		set: func(state *sidecarPasskeyUseState, use *sidecarPasskeyUse) bool {
			state.use = sidecarPasskeyUse{}
			if use != nil {
				state.use = *use
			}
			return use == nil
		},
	}
	return self
}

func (self *SidecarPasskeyUseViewController) AddListener(listener SidecarPasskeyUseListener) Sub {
	return self.listen(listener.PasskeyUseChanged)
}

// Reads it again: the person's Retry.
func (self *SidecarPasskeyUseViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The page now.
func (self *SidecarPasskeyUseViewController) GetSnapshot() *SidecarPasskeyUseSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarPasskeyUseViewController) GetSnapshotSince(version int64) *SidecarPasskeyUseSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarPasskeyUseSnapshot{Version: nowVersion, Read: now.read.snapshot()}
	if now.read.hidden == "" {
		snapshot.Site, snapshot.Username, snapshot.Url = now.use.site, now.use.username, now.use.url
		snapshot.Ready, snapshot.CanConnect = now.use.ready, now.use.canConnect
	}
	return snapshot
}

// See sidecarPasskeyUseSource. The browsers are asked too, and one answer that fails
// leaves the page: it then says how to connect one.
func (self *sidecarMailOwnerSource) readPasskeyUse(ctx context.Context, entryId string) (*sidecarPasskeyUse, error) {
	entries, err := self.readQuickLogins(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry == nil || entry.EntryId == nil || entry.EntryId.String() != entryId || entry.State != sidecarDeskCategoryLive || !entry.HasPasskey {
			continue
		}
		urls := []string{}
		if entry.Urls != nil {
			urls = entry.Urls.getAll()
		}
		use := &sidecarPasskeyUse{site: sidecarMailLine(entry.PasskeyRpId), username: sidecarMailLine(entry.Username), url: sidecarPasskeySite(entry.PasskeyRpId, urls)}
		if browsers, err := self.readBrowsers(ctx); err == nil {
			use.ready = browsers.blocked == SidecarBrowsersBlockedNone && len(browsers.browsers) != 0
			use.canConnect = browsers.blocked != SidecarBrowsersBlockedApp
		} else {
			use.canConnect = true
		}
		return use, nil
	}
	return nil, nil
}

// Where to sign in with a passkey of the site rpId: the login's own first page that the
// passkey holds for, by https alone, else the site itself.
func sidecarPasskeySite(rpId string, urls []string) string {
	for _, value := range urls {
		if !strings.Contains(value, "://") {
			value = "https://" + value
		}
		page, err := url.Parse(value)
		if err != nil || page.Scheme != "https" || page.User != nil {
			continue
		}
		if host := strings.ToLower(page.Hostname()); host == rpId || strings.HasSuffix(host, "."+rpId) {
			return page.String()
		}
	}
	return (&url.URL{Scheme: "https", Host: rpId}).String()
}
