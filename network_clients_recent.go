//go:build !ios_extension && !sidecar_page

package sdk

// network_clients_recent.go -- the network's devices in the order that people
// read them (GET /network/clients with `order=recent`, server
// model/network_client_list_recent.go): the connected ones first, then the
// others, each the last signed in first, a page at a time, with a search, a
// filter and counts. A reader holds the pages it shows and never the whole
// list, so a network can have any number of devices.
//
// A page may hold fewer devices than it asked for, none even, and still have a
// next one: the list ends only where a page has no next cursor.

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/urnetwork/connect"
)

// The longest search that the server takes, in characters.
const networkClientsSearchMaxLength = 100

// Which devices a list by order shows.
type networkClientsQuery struct {
	// networkClientsSearchOf; empty for every device
	search string
	// a ManageDevicesFilter* value
	filterId string
}

// The search that the server is asked with for a text as it was typed.
func networkClientsSearchOf(typed string) string {
	search := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(typed, ""))))
	if networkClientsSearchMaxLength < len(search) {
		search = search[:networkClientsSearchMaxLength]
	}
	return strings.TrimSpace(string(search))
}

// How many devices the network has, on a list's first page.
type networkClientsCounts struct {
	Total     int `json:"total"`
	Connected int `json:"connected"`
	// the ones that the query lists
	Matching int `json:"matching"`
	// the server counts no further: each can be more
	More bool `json:"more"`
}

type recentNetworkClientsPage struct {
	networkClientsPage
	// on the first page alone
	Counts *networkClientsCounts `json:"counts"`
	// beside the counts: the network has too many devices for the platform to
	// show them to each other live
	PeersOff bool `json:"peers_off"`
}

// Reads one page of the devices after cursor, the first one for "".
func (self *Api) readRecentNetworkClients(ctx context.Context, byJwt string, listQuery networkClientsQuery, cursor string, limit int) (*recentNetworkClientsPage, error) {
	query := url.Values{}
	query.Set("order", "recent")
	query.Set("limit", fmt.Sprint(limit))
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if listQuery.search != "" {
		query.Set("search", listQuery.search)
	}
	if listQuery.filterId == ManageDevicesFilterConnected {
		query.Set("show", "connected")
	}
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/network/clients?%s", self.apiUrl, query.Encode()),
		byJwt,
		&recentNetworkClientsPage{},
		connect.NewNoopApiCallback[*recentNetworkClientsPage](),
	)
}

// Whether the network that the api is signed in to has too many devices for the
// platform to show them to each other live. An answer is kept for maxAge.
func (self *Api) readNetworkPeersOff(ctx context.Context, maxAge time.Duration) (bool, error) {
	byJwt := self.networkCredential()
	networkId, ok := credentialNetworkId(byJwt)
	if !ok {
		return false, ErrNetworkCredentialRequired
	}
	if read := self.peersOffRead.Load(); read != nil && read.networkId == networkId && time.Since(read.readTime) < maxAge {
		return read.off, nil
	}
	page, err := self.readRecentNetworkClients(ctx, byJwt, networkClientsQuery{}, "", 1)
	if err != nil {
		return false, err
	}
	self.peersOffRead.Store(&networkPeersOffRead{networkId: networkId, readTime: time.Now(), off: page.PeersOff})
	return page.PeersOff, nil
}
