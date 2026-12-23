//go:build !ios_extension && !sidecar_page && (sidecar_http || js)

package sdk

// sidecar_account_rows_view_none.go -- Account's rows where no sidecar is linked,
// as in a page: the network's place, and nothing of a team or a device.

import (
	"context"
)

// The sign-in that the list opened under, which a renewed credential keeps.
type sidecarAccountRowsSignIn struct {
	api        *Api
	generation uint64
}

func newSidecarAccountRowsMember(api *Api) sidecarViewMember {
	return &sidecarAccountRowsSignIn{api: api, generation: api.captureNetworkTarget().generation}
}

func (self *sidecarAccountRowsSignIn) current() bool {
	target := self.api.captureNetworkTarget()
	return self.api.ctx.Err() == nil && target.byJwt != "" && target.generation == self.generation
}

type sidecarAccountRowsNoOwner struct{}

func newSidecarAccountRowsOwner(owner *Sidecar, api *Api) sidecarAccountRowsOwner {
	return &sidecarAccountRowsNoOwner{}
}

func (self *sidecarAccountRowsNoOwner) team() *sidecarAccountTeam {
	return nil
}

func (self *sidecarAccountRowsNoOwner) listenTeam(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarAccountRowsNoOwner) listenWaiting(waiting func(count int64)) Sub {
	return newSub(func() {})
}

func (self *sidecarAccountRowsNoOwner) current() bool {
	return true
}

func (self *sidecarAccountRowsNoOwner) deviceCount(ctx context.Context) (int64, error) {
	return 0, errSidecarViewNotBuilt()
}

func (self *sidecarAccountRowsNoOwner) listenDevices(changed func()) (Sub, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarAccountRowsNoOwner) areas() (map[string]sidecarAccountArea, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarAccountRowsNoOwner) listenAreas(changed func()) Sub {
	return newSub(func() {})
}
