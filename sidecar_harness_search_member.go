//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/urnetwork/sidecar"
)

// ur daemon's member-bound search, as the root's session_search_member_daemon.go names it.
const sidecarControlMethodHarnessRunsSearchMember = "harness.runs_search_member"

// harness.runs_search_member's params (sidecar.HarnessRunsSearchMemberParams).
type sidecarControlHarnessRunsSearchMemberParams struct {
	Network string     `json:"network"`
	Member  sidecar.Id `json:"member"`
	Query   string     `json:"query"`
}

// Searches held history on the borrowed local Harness, or through ur daemon where the Harness runs there. The app
// supplies its verified network and member and a JSON object with a nonblank query. Results have the same shape as a
// Runs search.
func (self *SidecarHarness) SearchRunsForMember(expectedNetworkId string, expectedMemberId string, queryJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		networkId, err := sidecar.ParseId(expectedNetworkId)
		if err != nil || networkId == (sidecar.Id{}) {
			return "", errSidecarHarnessRequest
		}
		memberId, err := sidecar.ParseId(expectedMemberId)
		if err != nil || memberId == (sidecar.Id{}) {
			return "", errSidecarHarnessRequest
		}
		request := struct {
			Query string `json:"query"`
		}{}
		if !json.Valid([]byte(queryJson)) || sidecarComputeDecode(queryJson, &request) != nil || strings.TrimSpace(request.Query) == "" {
			return "", errSidecarHarnessRequest
		}
		if self.args != nil && self.args.remote != nil {
			return self.searchRemoteRunsForMember(self.ctx(), networkId, memberId, request.Query)
		}
		if self.args == nil || self.args.local == nil || self.harness == nil {
			return "", errSidecarHarnessNoHistory
		}
		return self.args.local.SearchSessionsForMember(self.ctx(), networkId, memberId, self.harness, request.Query)
	})
}

// The daemon checks the member against the enrollment it hosts. The app's own pairing must name the network the app
// expects, before the text leaves the app and once the answer is back.
func (self *SidecarHarness) searchRemoteRunsForMember(ctx context.Context, networkId sidecar.Id, memberId sidecar.Id, query string) (string, error) {
	paired := func() bool {
		id, err := sidecar.ParseId(self.network())
		return err == nil && id == networkId
	}
	if !paired() {
		return "", errSidecarHarnessSearchNetworkChanged
	}
	result := &sidecar.SessionSearchResult{}
	params := &sidecarControlHarnessRunsSearchMemberParams{Network: networkId.String(), Member: memberId, Query: query}
	if err := self.remote().call(ctx, sidecarControlMethodHarnessRunsSearchMember, params, true, result); err != nil {
		return "", err
	}
	if !paired() {
		return "", errSidecarHarnessSearchNetworkChanged
	}
	if result.Runs == nil {
		return "", errSidecarHarnessRemoteUnbuilt
	}
	return sidecarHarnessJson(result)
}
