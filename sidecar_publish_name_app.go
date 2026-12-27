//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// An app copies a name's address from its snapshot.
const sidecarPublishNameLinkApart = false

const sidecarPublishNameZoneTimeout = 30 * time.Second

// The network's zone by the app's own sign-in.
type sidecarPublishNameApiZone struct {
	api  *Api
	core *sidecar.Sidecar
}

func newSidecarPublishNameZone(owner *Sidecar, api *Api) sidecarPublishNameZone {
	if api == nil {
		return nil
	}
	core, _ := owner.viewBackends()
	return &sidecarPublishNameApiZone{api: api, core: core}
}

// See sidecarPublishNameZone.
func (self *sidecarPublishNameApiZone) ask(ctx context.Context, path string, request any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarPublishNameZoneTimeout)
	defer cancel()
	var reply []byte
	var err error
	if request == nil {
		reply, err = self.api.teamGet(ctx, self.api.apiUrl+path)
	} else {
		body, encodeErr := json.Marshal(request)
		if encodeErr != nil {
			return 0, nil, encodeErr
		}
		reply, err = self.api.teamPost(ctx, self.api.apiUrl+path, body)
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) {
		return status.StatusCode, status.Body, nil
	}
	if errors.Is(err, ErrNetworkCredentialRequired) {
		// nothing was sent: this app holds no sign-in to the network's account
		return 0, nil, &sidecarPublishNameActError{id: SidecarPublishNameErrorSignIn}
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, reply, nil
}

// See sidecarPublishNameZone.
func (self *sidecarPublishNameApiZone) networkId() *sidecar.Id {
	if self.core == nil {
		return nil
	}
	return self.core.NetworkId()
}
