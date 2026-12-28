//go:build !ios_extension && !js

// An app's device as its network's first (sidecar_network_start.go). Only the account's own sign-in mints the client
// that may post a network's first record. The Api keeps it beside the device's client token (api_network_credential.go)
// and it never leaves this process: the mint is made here, on the device's own Api, and the core gets the client it
// answered, admin_refused and strict_exp as any of its clients. Once a log stands, SidecarAppHost enrolls the device's
// child again.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// A refused start's code: the sign-in is not one that can start a network, so a new one is needed.
const SidecarCodeNetworkStartSignIn = "network_start_sign_in"

// Asks the core to start the network, on a client that deviceApi's account sign-in mints. It answers once this device
// has that client: the record is posted after it.
func (self *Sidecar) startNetwork(ctx context.Context, deviceApi *Api) error {
	local, _ := self.backends()
	if local == nil || self.host == nil || !self.beginLocalWork() {
		return sidecar.ErrSidecarClosed
	}
	defer self.localWork.Done()
	self.enrollmentLock.Lock()
	defer self.enrollmentLock.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	if !local.Paired() {
		// it has the client already, and its session with it
		return local.StartNetwork(ctx, sidecar.SidecarActConfirmed, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
			return nil, sidecar.ErrSidecarEnrolled
		})
	}
	byJwt := deviceApi.networkCredential()
	if !sidecarAccountSignInOf(byJwt, deviceApi.GetByJwt()) {
		return &sidecarChildMintRefusal{code: SidecarCodeNetworkStartSignIn, message: "this sign-in can't start the network"}
	}
	if mode, _ := local.NetworkStartStore(); mode == sidecar.StorageModeIsland {
		// its own store takes the log on the client it has, so nothing is minted, and the session that refreshes that
		// client's token stays the host's. A plan that turned hosted meanwhile is refused, and the person asks again
		return local.StartNetwork(ctx, sidecar.SidecarActConfirmed, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
			return nil, sidecar.ErrSidecarEnrolled
		})
	}
	description := sidecarDeviceNameOf(ctx, deviceApi)
	return self.bindOnSession(local, deviceApi, func(session *sidecarApiSession) error {
		return local.StartNetwork(ctx, sidecar.SidecarActConfirmed, func(ctx context.Context) (*sidecar.SidecarAuthClientResult, error) {
			result, err := mintSidecarClient(ctx, deviceApi, byJwt, nil, description, nil)
			if err != nil {
				return nil, err
			}
			// only a client the core will keep is ever presented by the session
			if result.AdminRefused && result.StrictExp && result.DeclaresNoEgress && !result.ForwardOnly {
				session.install(result.ByClientJwt)
			}
			return result, nil
		})
	})
}

// The device's own name in the account's list, which another device reads as the one that started the network. The word
// for any sidecar's client where the list has none or gives no answer.
func sidecarDeviceNameOf(ctx context.Context, deviceApi *Api) string {
	byJwt := deviceApi.GetByJwt()
	clientId, err := sidecarDeviceParent(byJwt)
	if err != nil {
		return sidecarChildDescription
	}
	clients, err := deviceApi.readNetworkClient(ctx, newId(clientId), byJwt)
	if err != nil || clients == nil {
		return sidecarChildDescription
	}
	for _, client := range clients.Clients.getAll() {
		if client != nil && client.ClientId != nil && client.ClientId.id == clientId {
			if name := sidecarNameOfClient(client); name != "" {
				return name
			}
		}
	}
	return sidecarChildDescription
}

// The name a person gave the device, or else what it calls itself.
func sidecarNameOfClient(client *NetworkClientInfo) string {
	if client.DeviceName != "" {
		return client.DeviceName
	}
	return client.DeviceDescription
}

// Whether byJwt is a person's own sign-in, and the same person's in the same network as the device's client.
func sidecarAccountSignInOf(byJwt string, deviceJwt string) bool {
	person, ok := sidecarViewPersonOf(byJwt)
	if !ok {
		// an API key's holder is nobody the log can name as its owner
		return false
	}
	networkId, _ := credentialNetworkId(deviceJwt)
	memberId, _ := sidecar.SidecarTokenMemberId(deviceJwt)
	return sidecar.Id(networkId) == person.networkId && memberId == person.memberId
}

// Whether the person signed in to api may start their network: anybody in a personal one, and a Team's Owner.
func sidecarMayStartNetwork(ctx context.Context, api *Api) (bool, error) {
	byJwt := api.networkCredential()
	person, ok := sidecarViewPersonOf(byJwt)
	if !ok {
		return false, &sidecarChildMintRefusal{code: SidecarCodeNetworkStartSignIn, message: "this sign-in can't start the network"}
	}
	if claims, _ := unverifiedCredentialClaims(byJwt); claims["member_id"] == nil {
		return true, nil
	}
	body, err := api.getHttpGetRaw()(ctx, fmt.Sprintf("%s/account/networks", api.apiUrl), byJwt)
	if err != nil {
		return false, err
	}
	var reply struct {
		Networks []*struct {
			NetworkId *Id    `json:"network_id"`
			Role      string `json:"role"`
		} `json:"networks"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return false, err
	}
	for _, network := range reply.Networks {
		if network != nil && network.NetworkId != nil && sidecar.Id(network.NetworkId.id) == person.networkId {
			return network.Role == "owner", nil
		}
	}
	return false, errors.New("the account's networks don't list this one")
}
