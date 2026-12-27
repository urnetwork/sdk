//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_name_addresses_view_controller.go -- the logins that still use an address under a name that goes to another
// network (DESIGN-NAMES.md section 2's timeline; DESIGN-UI.md N4), so that the person changes each at its site before
// mail there ends. They are read from the logins on this device, or its receiver's, and nothing of them leaves it: no
// server knows the list. It needs the Sidecar's mail. Every method is safe for concurrent use.

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarNameAddressesViewListener interface {
	NameAddressesChanged()
}

type SidecarNameAddressesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the address that ends
	Host string `json:"host"`
	// all of them, and those the search leaves
	Total      int64  `json:"total"`
	MatchCount int64  `json:"match_count"`
	Query      string `json:"query"`
	// a SidecarNameSize* value, by Total
	SizeId string `json:"size_id"`
	// by site, and then by address
	Rows *SidecarNameAddressUseList `json:"rows"`
	// LoadMore shows more rows
	HasMore bool `json:"has_more"`
}

// One login that uses such an address.
type SidecarNameAddressUse struct {
	Key     string `json:"key"`
	Address string `json:"address"`
	// the site's host, or the login's title where it has no site; "" for neither
	Site string `json:"site"`
	// open it in the browser, "" for none
	OpenUrl string `json:"open_url"`
	// the first row of its site: with medium and large, Site is the heading over it
	StartsGroup bool `json:"starts_group"`
}

type SidecarNameAddressUseList struct {
	exportedList[*SidecarNameAddressUse]
}

type sidecarNameAddressesSource interface {
	listen(changed func(), attached func()) Sub
	readNameLogins(ctx context.Context) ([]*SidecarVaultEntry, error)
}

type sidecarNameAddressesState struct {
	read  sidecarRead
	host  string
	rows  []*SidecarNameAddressUse
	query string
	shown int
}

const sidecarNameAddressesPageCount = 100

// The controller. Safe for concurrent use.
type SidecarNameAddressesViewController struct {
	*sidecarView[sidecarNameAddressesState]
	source sidecarNameAddressesSource

	// the goroutine's own
	reader *sidecarReader[sidecarNameAddressesState, []*SidecarVaultEntry]
}

// The logins of the member signed in to api that use an address at host, SidecarNameNotice.AddressHost or the Host of a
// retiring address. Close it with the screen.
func (self *Sidecar) OpenNameAddressesViewController(api *Api, host string) *SidecarNameAddressesViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarNameAddressesViewController(self.ctx, source, source, host, defaultSidecarViewSettings())
}

// See sidecarNameAddressesSource.
func (self *sidecarMailOwnerSource) readNameLogins(ctx context.Context) ([]*SidecarVaultEntry, error) {
	entries, err := sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*SidecarVaultEntry, error) {
		return mail.backend.vaultEntries(ctx)
	})
	if sidecarMailErrorIdOf(err) == SidecarMailErrorNoMail {
		return nil, nil
	}
	return entries, err
}

func newSidecarNameAddressesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarNameAddressesSource,
	host string,
	settings *sidecarViewSettings,
) *SidecarNameAddressesViewController {
	self := &SidecarNameAddressesViewController{source: source}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	opening := sidecarNameAddressesState{host: host, shown: sidecarNameAddressesPageCount}
	self.sidecarView = newSidecarView(ownerCtx, settings, opening, sidecarViewHooks[sidecarNameAddressesState]{
		member: member,
		left: func(state *sidecarNameAddressesState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.rows = nil
		},
		start: func() {
			again := func() { self.do(func() { self.reader.ask(false) }) }
			self.keep(self.source.listen(again, again))
			self.reader.ask(false)
		},
		forget: func(state *sidecarNameAddressesState) {
			if state.read.hidden != "" {
				state.rows = nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarNameAddressesState, []*SidecarVaultEntry]{
		view:   self.sidecarView,
		readOf: func(state *sidecarNameAddressesState) *sidecarRead { return &state.read },
		read:   source.readNameLogins,
		set: func(state *sidecarNameAddressesState, entries []*SidecarVaultEntry) bool {
			state.rows = sidecarNameAddressUses(state.host, entries)
			return len(state.rows) == 0
		},
	}
	return self
}

func (self *SidecarNameAddressesViewController) AddListener(listener SidecarNameAddressesViewListener) Sub {
	return self.listen(listener.NameAddressesChanged)
}

func (self *SidecarNameAddressesViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The search field's text, over the addresses and sites.
func (self *SidecarNameAddressesViewController) SetQuery(text string) {
	self.do(func() {
		self.change(func(state *sidecarNameAddressesState) {
			state.query, state.shown = strings.TrimSpace(text), sidecarNameAddressesPageCount
		})
	})
}

// Shows more rows, near the end of the list.
func (self *SidecarNameAddressesViewController) LoadMore() {
	self.do(func() {
		self.change(func(state *sidecarNameAddressesState) {
			if state.shown < len(state.rows) {
				state.shown += sidecarNameAddressesPageCount
			}
		})
	})
}

func (self *SidecarNameAddressesViewController) GetSnapshot() *SidecarNameAddressesSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarNameAddressesViewController) GetSnapshotSince(version int64) *SidecarNameAddressesSnapshot {
	state, now, _ := self.since(version)
	snapshot := &SidecarNameAddressesSnapshot{
		Version: now, Read: state.read.snapshot(), Host: state.host, Total: int64(len(state.rows)), Query: state.query,
		SizeId: sidecarNameSize(len(state.rows)), Rows: &SidecarNameAddressUseList{exportedList: *newExportedList[*SidecarNameAddressUse]()},
	}
	query := strings.ToLower(state.query)
	previous := ""
	for _, row := range state.rows {
		if !strings.Contains(strings.ToLower(row.Address), query) && !strings.Contains(strings.ToLower(row.Site), query) {
			continue
		}
		snapshot.MatchCount += 1
		if state.shown < int(snapshot.MatchCount) {
			snapshot.HasMore = true
			continue
		}
		shown := *row
		shown.StartsGroup = snapshot.MatchCount == 1 || row.Site != previous
		previous = row.Site
		snapshot.Rows.Add(&shown)
	}
	return snapshot
}

// The entries whose address or user name is at host or under it, one row for each address at each site.
func sidecarNameAddressUses(host string, entries []*SidecarVaultEntry) []*SidecarNameAddressUse {
	uses := []*SidecarNameAddressUse{}
	keys := map[string]bool{}
	for _, entry := range entries {
		for _, address := range []string{entry.Username, entry.Address} {
			address = strings.TrimSpace(address)
			at := strings.LastIndex(address, "@")
			if at <= 0 || host == "" {
				continue
			}
			if at := strings.ToLower(address[at+1:]); at != host && !strings.HasSuffix(at, "."+host) {
				continue
			}
			site, openUrl := sidecarNameLoginSite(entry)
			key := strings.ToLower(address) + "\n" + site
			if keys[key] {
				continue
			}
			keys[key] = true
			uses = append(uses, &SidecarNameAddressUse{Key: key, Address: address, Site: site, OpenUrl: openUrl})
		}
	}
	slices.SortFunc(uses, func(a *SidecarNameAddressUse, b *SidecarNameAddressUse) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Site), strings.ToLower(b.Site)), cmp.Compare(a.Key, b.Key))
	})
	return uses
}

// A login's site and the page to open: the first web page it names, its host alone.
func sidecarNameLoginSite(entry *SidecarVaultEntry) (site string, openUrl string) {
	if entry.Urls != nil {
		for _, text := range entry.Urls.getAll() {
			parsed, err := url.Parse(text)
			if err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" {
				return parsed.Hostname(), parsed.Scheme + "://" + parsed.Host + "/"
			}
		}
	}
	return entry.Title, ""
}
