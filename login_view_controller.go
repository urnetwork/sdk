//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"time"

	"github.com/urnetwork/connect"
)

const defaultNetworkCheckTimeout = 5 * time.Second

type LoginViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api *Api

	// networkCheck *networkCheck
}

func NewLoginViewController(api *Api) *LoginViewController {
	return newLoginViewControllerWithContext(context.Background(), api)
}

func newLoginViewControllerWithContext(ctx context.Context, api *Api) *LoginViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &LoginViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		api:    api,
	}
	// vc.drawController = vc
	return vc
}

func (self *LoginViewController) Start() {
	// FIXME
}

func (self *LoginViewController) Stop() {
	// FIXME
}

func (self *LoginViewController) Close() {
	connect.DefaultLogger().Info("[livc]close")

	self.cancel()
}
