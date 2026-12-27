//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_team_idp_keys.go -- the changes of the keys a Team signs in to its own
// provider with (sidecar_team_sign_in_keys.go), beside
// sidecar_team_idp_changes.go's calls and in their form:
//
//	MakeIdpKey(json)  {"next"}: POST /network/idp-key, the Owner's. The Team's first key,
//	                  which is in use at once, or the next one beside it
//	UseIdpKey(json)   {"key_id"}: POST /network/idp-key-use, the Owner's: signs with the next
//	                  key from then on

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// One of the Team's keys as the settings read them, its public half alone.
type sidecarTeamIdpKey struct {
	KeyId *Id `json:"key_id"`
	// a SidecarTeamKey* value
	State      string     `json:"state"`
	CreateTime *time.Time `json:"create_time"`
	// when a past key is no longer published
	EndTime *time.Time `json:"end_time,omitempty"`
	Pem     string     `json:"public_key_pem"`
}

// The order of the keys on the page.
var sidecarTeamKeyOrder = []string{SidecarTeamKeyUsed, SidecarTeamKeyNext, SidecarTeamKeyPast}

func sidecarTeamKeyFactsOf(keys []*sidecarTeamIdpKey) []SidecarTeamSignInKey {
	rows := []SidecarTeamSignInKey{}
	for _, key := range keys {
		if slices.Contains(sidecarTeamKeyOrder, key.State) {
			rows = append(rows, SidecarTeamSignInKey{
				Id: key.KeyId.String(), StateId: key.State, MadeMillis: sidecarTeamMillis(key.CreateTime), EndMillis: sidecarTeamMillis(key.EndTime), Pem: key.Pem,
			})
		}
	}
	slices.SortStableFunc(rows, func(a SidecarTeamSignInKey, b SidecarTeamSignInKey) int {
		if order := slices.Index(sidecarTeamKeyOrder, a.StateId) - slices.Index(sidecarTeamKeyOrder, b.StateId); order != 0 {
			return order
		}
		return int(min(max(b.MadeMillis-a.MadeMillis, -1), 1))
	})
	return rows
}

// Publishes a key (the file header).
func (self *SidecarTeam) MakeIdpKey(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Next *bool `json:"next"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.Next == nil {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("say whether the key is the next one"))
		}
		return self.changeIdp(request, (*Api).teamIdpKey)
	})
}

// Signs with another key (the file header).
func (self *SidecarTeam) UseIdpKey(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			KeyId *Id `json:"key_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.KeyId == nil {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("name the key_id to sign with"))
		}
		return self.changeIdp(request, (*Api).teamIdpKeyUse)
	})
}

// POST /network/idp-key {next}: a key for the team's own IdP, the Owner's.
func (self *Api) teamIdpKey(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp-key", self.apiUrl), requestBody)
}

// POST /network/idp-key-use {key_id}: the team signs with its next key, the Owner's.
func (self *Api) teamIdpKeyUse(ctx context.Context, requestBody []byte) ([]byte, error) {
	return self.teamPost(ctx, fmt.Sprintf("%s/network/idp-key-use", self.apiUrl), requestBody)
}
