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
// The list a walk hands on is held whole in the caller's process (the app's,
// not the extension's), so the walk keeps at most
// apiListPageSettings.RetainedByteMaxCount bytes of answers. A list past it is
// refused whole (errListTooLong, ApiErrorKindListTooLong), never handed on cut
// short: a caller never shows part of a list as all of it. A list within it is
// read whole, every page. The devices of a network with more clients than an
// app can list are the one part of a list the server answers: its newest
// devices in one page, which says so (NetworkClientsResult.NewestDevicesOnly).
//
// A server before pages answers the first page's request with the whole list
// and no next cursor, and the walk ends there (or refuses it past the byte
// cap). A walk that a cursor would not end (a cursor seen before, or more than
// apiListPageSettings.PageMaxCount pages) fails.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/urnetwork/connect"
)

// The rows a page asks for, within the server's largest page of each list
// (500 devices, 1000 points), past which it refuses the request.
const (
	// a device row is up to about 2 KB (four text fields of up to 256
	// characters and its connections): about 200 KB a page at most
	networkClientsPageLimit = 100
	// a point is about 300 bytes: about 150 KB a page
	accountPointsPageLimit = 500
)

var (
	errListPageWalkDoesNotEnd = errors.New("list page walk does not end")
	// the walk refused its list as longer than its byte cap
	// (apiListPageSettings.RetainedByteMaxCount): the caller gets no list
	errListTooLong = errors.New("list too long")
)

// The bounds of a list walk (readListPages). The api reads one instance for
// all its walks; tests change it before reading.
type apiListPageSettings struct {
	// The bytes of answers one walk keeps: the sum of its pages' bodies, which
	// bounds the list it hands on (its rows, as json, are those bodies' rows).
	// 2 MiB, the cap the iOS extension reads one api answer under, which the
	// pages keep each answer within: about 7,000 points of about 300 bytes,
	// and from about 1,000 devices of 2 KB to 5,000 of 400 bytes. A walk
	// refuses the page that would pass it before decoding it, so it holds at
	// most this and the one page it read. Non-positive keeps no byte cap.
	RetainedByteMaxCount int
	// The pages of one walk, at most: a backstop for a server whose cursors
	// do not end. 10,000. Non-positive keeps no page cap; a cursor seen before,
	// and the byte cap, still end a walk.
	PageMaxCount int
}

// The bounds of the api's list walks, a new instance on every call.
func defaultApiListPageSettings() *apiListPageSettings {
	return &apiListPageSettings{
		RetainedByteMaxCount: 2 * 1024 * 1024,
		PageMaxCount:         10000,
	}
}

// A page of GET /network/clients.
type networkClientsPage struct {
	Clients    *NetworkClientInfoList `json:"clients"`
	NextCursor string                 `json:"next_cursor,omitempty"`
	// a first page that holds only the network's newest devices, with no page
	// after it (NetworkClientsResult.NewestDevicesOnly)
	NewestDevicesOnly bool `json:"newest_devices_only,omitempty"`
}

// Whether a network has too many devices for the platform to show them to each
// other live, as the api last read it (readNetworkPeersOff), so a page that
// opens again asks nothing.
type networkPeersOffRead struct {
	networkId connect.Id
	readTime  time.Time
	off       bool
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
// The pages' bodies together stay within settings.RetainedByteMaxCount: the
// page that would pass it is refused before it is decoded or handed to `add`,
// and the walk ends with errListTooLong, after which the caller must drop what
// `add` kept.
func readListPages[P any](
	ctx context.Context,
	httpGetRaw connect.HttpGetRawFunction,
	settings *apiListPageSettings,
	listUrl string,
	limit int,
	byJwt string,
	newPage func() P,
	add func(page P) string,
) error {
	retainedByteCount := 0
	pageCount := 0
	// counts each page's body, and refuses the one that would pass the cap
	boundedHttpGetRaw := func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		bodyBytes, err := httpGetRaw(ctx, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		retainedByteCount += len(bodyBytes)
		if 0 < settings.RetainedByteMaxCount && settings.RetainedByteMaxCount < retainedByteCount {
			return nil, fmt.Errorf(
				"%w: %d bytes by page %d, past %d",
				errListTooLong,
				retainedByteCount,
				pageCount+1,
				settings.RetainedByteMaxCount,
			)
		}
		return bodyBytes, nil
	}
	cursor := ""
	seenCursors := map[string]bool{}
	for settings.PageMaxCount <= 0 || pageCount < settings.PageMaxCount {
		page, err := connect.HttpGetWithRawFunction(
			ctx,
			boundedHttpGetRaw,
			listPageUrl(listUrl, limit, cursor),
			byJwt,
			newPage(),
			connect.NewNoopApiCallback[P](),
		)
		if err != nil {
			return err
		}
		pageCount += 1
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

// The network's devices list, whole, read a page at a time with `byJwt`; no
// list past the walk's byte cap (errListTooLong).
func (self *Api) readNetworkClients(ctx context.Context, byJwt string) (*NetworkClientsResult, error) {
	clients := NewNetworkClientInfoList()
	newestDevicesOnly := false
	err := readListPages(
		ctx,
		self.getHttpGetRaw(),
		self.listPageSettings,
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
			newestDevicesOnly = newestDevicesOnly || page.NewestDevicesOnly
			return page.NextCursor
		},
	)
	if err != nil {
		return nil, err
	}
	return &NetworkClientsResult{Clients: clients, NewestDevicesOnly: newestDevicesOnly}, nil
}

// The network's devices as a screen of `thisClientId`'s device lists them
// (readNetworkClients): a network's newest devices alone may lack the device
// the screen runs on, which is then read by its id and added. When that read
// fails or finds none, the list goes without it.
func (self *Api) readNetworkClientsWithDevice(ctx context.Context, byJwt string, thisClientId *Id) (*NetworkClientsResult, error) {
	result, err := self.readNetworkClients(ctx, byJwt)
	if err != nil || !result.NewestDevicesOnly || thisClientId == nil ||
		0 < networkClientsResultFor(result, thisClientId).Clients.Len() {
		return result, err
	}
	if deviceResult, err := self.readNetworkClient(ctx, byJwt, thisClientId); err == nil {
		result.Clients.addAll(deviceResult.Clients.getAll()...)
	}
	return result, nil
}

// The device of the network whose client is `clientId`, alone, read with
// `byJwt`: one, or none. A server before the lookup answers the whole list, of
// which the result keeps the one device.
func (self *Api) readNetworkClient(ctx context.Context, byJwt string, clientId *Id) (*NetworkClientsResult, error) {
	query := url.Values{}
	query.Set("client_id", clientId.String())
	result, err := connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/network/clients?%s", self.apiUrl, query.Encode()),
		byJwt,
		&NetworkClientsResult{},
		connect.NewNoopApiCallback[*NetworkClientsResult](),
	)
	if err != nil {
		return nil, err
	}
	return networkClientsResultFor(result, clientId), nil
}

// The network's points, whole, read a page at a time with `byJwt`; no list
// past the walk's byte cap (errListTooLong).
func (self *Api) readAccountPoints(ctx context.Context, byJwt string) (*AccountPointsResult, error) {
	accountPoints := &AccountPointsList{
		exportedList: *newExportedList[*AccountPoint](),
	}
	err := readListPages(
		ctx,
		self.getHttpGetRaw(),
		self.listPageSettings,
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
