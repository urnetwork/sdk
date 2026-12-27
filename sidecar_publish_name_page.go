//go:build js && sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

// The public names on ur.io. A page's script holds no secret, and the address of
// a name for whoever has it is one: the snapshot leaves it out, and the key
// origin's own frame copies it at the person's tap (js/page_views.json, "frame").

const sidecarPublishNameLinkApart = true

// The address of an open name, for the key origin's frame alone.
func (self *SidecarPublishNameViewController) GetNameLink(key string) string {
	return self.nameLink(key)
}

// The names of the requests on the zone in the frame's closed list (networkAsks in
// sidecar.ur.io's loader.js), by their paths.
var sidecarPublishNamePageAsks = map[string]string{
	sidecar.NetworkDnsPath:                 "dns",
	sidecar.NetworkDnsCustomHostAddPath:    "dns_custom_host_add",
	sidecar.NetworkDnsCustomHostRemovePath: "dns_custom_host_remove",
}

const (
	sidecarPublishNameZoneReadTimeout = 30 * time.Second
	// until the person signed in again, which the page may ask of them before it sends
	// the change once more (owner decision 1356)
	sidecarPublishNameZoneChangeTimeout = 10 * time.Minute
)

// The network's zone by the person's sign-in to ur.io, which stays in the page. Nobody
// signed what it answers: a domain is a choice to offer, and the server decides about
// each host for the sign-in. The computer reads the zone itself.
type sidecarPublishNamePageZone struct {
	network SidecarPageNetwork
	core    *sidecar.Sidecar
}

func newSidecarPublishNameZone(owner *Sidecar, api *Api) sidecarPublishNameZone {
	network := owner.pageNetwork()
	if network == nil || owner.core == nil {
		return nil
	}
	return &sidecarPublishNamePageZone{network: network, core: owner.core}
}

// See sidecarPublishNameZone.
func (self *sidecarPublishNamePageZone) ask(ctx context.Context, path string, request any) (int, []byte, error) {
	var body []byte
	timeout := sidecarPublishNameZoneReadTimeout
	if request != nil {
		encoded, err := json.Marshal(request)
		if err != nil {
			return 0, nil, err
		}
		body, timeout = encoded, sidecarPublishNameZoneChangeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return self.network.Ask(ctx, sidecarPublishNamePageAsks[path], body)
}

// See sidecarPublishNameZone.
func (self *sidecarPublishNamePageZone) networkId() *sidecar.Id {
	return self.core.NetworkId()
}
