//go:build !ios_extension && !js && (!ios || macos) && !android

// The desktop's control session keeps the callback inside the daemon.
// Only its browser presentation travels to the app.
package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// One acknowledged request, its presentation and the final outcome.
func (self *sidecarDaemonChannel) planSignin(ctx context.Context, method string, args *sidecar.DaemonPlanParams, present sidecar.PlanPresenter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	shown, decided := false, false
	var hostErr error
	err := self.client.CallNotified(ctx, method, args, true, &struct{}{}, func(name string, data json.RawMessage) {
		if name != sidecar.DaemonNotifyPlanSignin {
			return
		}
		var page sidecar.PlanPresentation
		if json.Unmarshal(data, &page) != nil || page.Id != args.Id || decided || (page.Confirmation != "") != shown {
			hostErr = sidecar.ErrPlanSigninRefused
			cancel()
			return
		}
		decided = shown
		shown = true
		if _, hostErr = present(&page); hostErr != nil {
			cancel()
		}
	})
	if hostErr != nil {
		return hostErr
	}
	if err == nil && !shown {
		return sidecar.ErrPlanSigninRefused
	}
	return err
}
