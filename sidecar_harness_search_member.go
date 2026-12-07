//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Searches held history on the borrowed local Harness. The app supplies its verified network and member and
// a JSON object with a nonblank query. Results have the same shape as a Runs search.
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
			return "", errSidecarHarnessRemoteUnbuilt
		}
		if self.args == nil || self.args.local == nil || self.harness == nil {
			return "", errSidecarHarnessNoHistory
		}
		return self.args.local.SearchSessionsForMember(self.ctx(), networkId, memberId, self.harness, request.Query)
	})
}
