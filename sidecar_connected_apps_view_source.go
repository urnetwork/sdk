//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_connected_apps_view_source.go -- the Connected apps page over
// ConnectedApps (sidecar_connected_apps.go), for the member that is signed in to
// the page's Api.

import (
	"context"
	"encoding/json"
	"errors"
)

type sidecarConnectedAppsCoreSource struct {
	// the sites, until release lets go of them
	hold func() (apps *SidecarConnectedApps, release func())
	api  *Api
	// the member whose page it is, "" for none
	memberId string
}

func newSidecarConnectedAppsCoreSource(hold func() (*SidecarConnectedApps, func()), api *Api) *sidecarConnectedAppsCoreSource {
	self := &sidecarConnectedAppsCoreSource{hold: hold, api: api}
	if api != nil {
		if claims, ok := unverifiedCredentialClaims(api.networkCredential()); ok && claims["client_id"] == nil {
			if memberId := sidecarConnectedAppsMember(claims); memberId != nil {
				self.memberId = memberId.String()
			}
		}
	}
	return self
}

// See sidecarConnectedAppsSource.
func (self *sidecarConnectedAppsCoreSource) sites() ([]byte, error) {
	apps, release := self.hold()
	defer release()
	stateJson, err := apps.StateForMember(self.memberId)
	return []byte(stateJson), err
}

type sidecarConnectedAppsCoreListener func()

func (self sidecarConnectedAppsCoreListener) OnConnectedAppsChanged() {
	self()
}

func (self *sidecarConnectedAppsCoreSource) listen(changed func()) Sub {
	apps, release := self.hold()
	releaseApi := apps.holdApi(self.api)
	// listening asks for a read
	sub := apps.AddListener(sidecarConnectedAppsCoreListener(changed))
	return newSub(func() {
		sub.Close()
		releaseApi()
		release()
	})
}

func (self *sidecarConnectedAppsCoreSource) refresh() {
	apps, release := self.hold()
	defer release()
	apps.Refresh()
}

func (self *sidecarConnectedAppsCoreSource) deviceNames(ctx context.Context) (map[string]string, error) {
	if self.api == nil {
		return nil, errors.New("connected apps: no sign-in")
	}
	result, err := self.api.readNetworkClients(ctx, self.api.GetByJwt())
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	if result != nil && result.Clients != nil {
		for _, client := range result.Clients.getAll() {
			if client != nil && client.ClientId != nil {
				names[client.ClientId.String()] = client.DeviceName
			}
		}
	}
	return names, nil
}

// The answer of a change: nil for a plain yes alone.
func sidecarConnectedAppsChangeError(answerJson string, err error) error {
	if err != nil {
		return err
	}
	answer := &SidecarResult{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		return err
	}
	if !answer.Ok || answer.Code != "" {
		return &sidecarReadError{id: answer.Code}
	}
	return nil
}

func (self *sidecarConnectedAppsCoreSource) revoke(ctx context.Context, scope string, grantId string) error {
	apps, release := self.hold()
	defer release()
	return sidecarConnectedAppsChangeError(apps.RevokeForMember(self.memberId, scope, grantId))
}

func (self *sidecarConnectedAppsCoreSource) forget(ctx context.Context, scope string, origin string) error {
	apps, release := self.hold()
	defer release()
	return sidecarConnectedAppsChangeError(apps.ForgetForMember(self.memberId, scope, origin))
}
