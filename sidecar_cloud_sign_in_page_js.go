//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_cloud_sign_in_page_js.go -- the page of a cloud that waits for the person on
// ur.io: Google's sign-in, or Amazon's console for a machine that is being made
// (sidecar_cloud_host_page.go). ur.io shows its address as a link, wherever in the
// setup the person is, and hears nothing of what came back.

import (
	"context"

	"github.com/urnetwork/connect"
)

type SidecarCloudSignInListener interface {
	// The snapshot changed. Called on a Go thread.
	CloudSignInChanged()
}

type SidecarCloudSignInSnapshot struct {
	Version int64 `json:"version"`
	// SidecarCloudGoogle or SidecarCloudAmazon, "" while no page waits
	CloudId string `json:"cloud_id"`
	// for a link that the person opens in a tab of its own
	Address         string `json:"address"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
}

type sidecarCloudSignInViewState struct {
	cloudId         string
	address         string
	expiresAtMillis int64
}

// Safe for concurrent use.
type SidecarCloudSignInViewController struct {
	*sidecarView[sidecarCloudSignInViewState]
	signIns *sidecarCloudPageSignIns
}

// Opens the cloud's page that waits for the person, whichever controller asked for it.
func (self *Sidecar) OpenCloudSignInViewController(api *Api) *SidecarCloudSignInViewController {
	return newSidecarCloudSignInViewController(self.ctx, newSidecarViewMember(self, api), &self.cloudSignIns, defaultSidecarViewSettings())
}

func newSidecarCloudSignInViewController(ownerCtx context.Context, member sidecarViewMember, signIns *sidecarCloudPageSignIns, settings *sidecarViewSettings) *SidecarCloudSignInViewController {
	view := &SidecarCloudSignInViewController{signIns: signIns}
	view.sidecarView = newSidecarView(ownerCtx, settings, sidecarCloudSignInViewState{}, sidecarViewHooks[sidecarCloudSignInViewState]{
		member: member,
		left:   func(state *sidecarCloudSignInViewState) { *state = sidecarCloudSignInViewState{} },
		start:  view.follow,
	})
	return view
}

func (self *SidecarCloudSignInViewController) follow() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go connect.HandleError(func() {
		for {
			signIn, changed := self.signIns.now()
			self.do(func() {
				if ctx.Err() != nil || !self.checkMember() {
					return
				}
				self.change(func(state *sidecarCloudSignInViewState) {
					*state = sidecarCloudSignInViewState{}
					if signIn != nil {
						*state = sidecarCloudSignInViewState{cloudId: signIn.cloudId, address: signIn.address, expiresAtMillis: signIn.expiresAt.UnixMilli()}
					}
				})
			})
			select {
			case <-changed:
			case <-ctx.Done():
				return
			}
		}
	})
}

// Calls listener once for the changes of the snapshot that come together, until the
// answer closes.
func (self *SidecarCloudSignInViewController) AddListener(listener SidecarCloudSignInListener) Sub {
	return self.listen(listener.CloudSignInChanged)
}

// Leaves the sign-in whose page waits. What asked for it ends as if the person had
// closed that page.
func (self *SidecarCloudSignInViewController) Leave() {
	if signIn, _ := self.signIns.now(); signIn != nil {
		signIn.leave()
	}
}

func (self *SidecarCloudSignInViewController) GetSnapshot() *SidecarCloudSignInSnapshot {
	state, version, _ := self.since(0)
	return &SidecarCloudSignInSnapshot{
		Version: version, CloudId: state.cloudId, Address: state.address, ExpiresAtMillis: state.expiresAtMillis,
	}
}
