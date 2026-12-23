//go:build !sidecar_page

package sdk

// api_list_page.go -- the lists the server answers a page at a time:
// GET /network/clients and GET /account/points with `limit` and `cursor`
// (server model/list_page.go). The whole list in one answer grows without
// bound, and while the VPN tunnel is up an app's API calls are relayed through
// the iOS network extension, which reads an answer under a 2 MiB cap and a
// tight memory budget. The sdk reads each list a page at a time and hands its
// callers the whole list, as before, so no caller changes; a caller that needs
// one device reads it alone (GetNetworkClient).
//
// A server before pages answers the first page's request with the whole list
// and no next cursor, and the walk ends there. A walk that a cursor would not
// end (a cursor seen before, or more than listPageMaxCount pages) fails.

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/urnetwork/connect"
)

const (
	// a device row is up to about 2 KB (four text fields of up to 256
	// characters and its connections): about 200 KB a page at most
	networkClientsPageLimit = 100
	// a point is about 300 bytes: about 150 KB a page
	accountPointsPageLimit = 500
	// pages of one walk, at most
	listPageMaxCount = 10000
)

var errListPageWalkDoesNotEnd = errors.New("list page walk does not end")

// A page of GET /network/clients.
type networkClientsPage struct {
	Clients    *NetworkClientInfoList `json:"clients"`
	NextCursor string                 `json:"next_cursor,omitempty"`
}

// A page of GET /account/points.
type accountPointsPage struct {
	AccountPoints *AccountPointsList `json:"network_points"`
	NextCursor    string             `json:"next_cursor,omitempty"`
}

// The url of a page of the list at `listUrl`: the first page for an empty
// cursor.
func listPageUrl(listUrl string, limit int, cursor string) string {
	query := url.Values{}
	query.Set("limit", fmt.Sprint(limit))
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return listUrl + "?" + query.Encode()
}

// Reads the list at `listUrl` from its first page until a page has no next
// cursor, handing each page to `add`, which returns the page's next cursor.
func readListPages[P any](
	ctx context.Context,
	httpGetRaw connect.HttpGetRawFunction,
	listUrl string,
	limit int,
	byJwt string,
	newPage func() P,
	add func(page P) string,
) error {
	cursor := ""
	seenCursors := map[string]bool{}
	for range listPageMaxCount {
		page, err := connect.HttpGetWithRawFunction(
			ctx,
			httpGetRaw,
			listPageUrl(listUrl, limit, cursor),
			byJwt,
			newPage(),
			connect.NewNoopApiCallback[P](),
		)
		if err != nil {
			return err
		}
		cursor = add(page)
		if cursor == "" {
			return nil
		}
		if seenCursors[cursor] {
			return errListPageWalkDoesNotEnd
		}
		seenCursors[cursor] = true
	}
	return errListPageWalkDoesNotEnd
}

// The network's devices list, whole, read a page at a time with `byJwt`.
func (self *Api) readNetworkClients(ctx context.Context, byJwt string) (*NetworkClientsResult, error) {
	clients := NewNetworkClientInfoList()
	err := readListPages(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/network/clients", self.apiUrl),
		networkClientsPageLimit,
		byJwt,
		func() *networkClientsPage {
			return &networkClientsPage{}
		},
		func(page *networkClientsPage) string {
			if page.Clients != nil {
				clients.addAll(page.Clients.getAll()...)
			}
			return page.NextCursor
		},
	)
	if err != nil {
		return nil, err
	}
	return &NetworkClientsResult{Clients: clients}, nil
}

// The network's points, whole, read a page at a time with `byJwt`.
func (self *Api) readAccountPoints(ctx context.Context, byJwt string) (*AccountPointsResult, error) {
	accountPoints := &AccountPointsList{
		exportedList: *newExportedList[*AccountPoint](),
	}
	err := readListPages(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/account/points", self.apiUrl),
		accountPointsPageLimit,
		byJwt,
		func() *accountPointsPage {
			return &accountPointsPage{}
		},
		func(page *accountPointsPage) string {
			if page.AccountPoints != nil {
				accountPoints.addAll(page.AccountPoints.getAll()...)
			}
			return page.NextCursor
		},
	)
	if err != nil {
		return nil, err
	}
	return &AccountPointsResult{AccountPoints: accountPoints}, nil
}

// The devices of `result` whose client is `clientId`: one, or none.
func networkClientsResultFor(result *NetworkClientsResult, clientId *Id) *NetworkClientsResult {
	clients := NewNetworkClientInfoList()
	if result != nil && result.Clients != nil {
		for _, client := range result.Clients.getAll() {
			if client != nil && client.ClientId != nil && *client.ClientId == *clientId {
				clients.Add(client)
			}
		}
	}
	return &NetworkClientsResult{Clients: clients}
}
