//go:build !ios_extension && !js && (!ios || macos) && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// One sign-in the daemon runs, its loopback taking the redirect: its page handed to open, whose error ends the sign-in,
// and the daemon's answer once the person finished. A daemon's refusal of the call itself is a *sidecarControlError.
func (self *sidecarDaemonChannel) connectSignIn(ctx context.Context, method string, params any, open func(page *sidecar.DaemonConnectionBrowser) error) (json.RawMessage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	shown := false
	var openErr error
	raw := json.RawMessage{}
	err := self.client.CallNotified(ctx, method, params, true, &raw, func(name string, data json.RawMessage) {
		if name != sidecar.DaemonNotifyConnectionsConnectBrowser || openErr != nil {
			return
		}
		page := &sidecar.DaemonConnectionBrowser{}
		if json.Unmarshal(data, page) != nil || page.Url == "" || shown {
			openErr = sidecar.ErrConnectRedirect
			cancel()
			return
		}
		shown = true
		if openErr = open(page); openErr != nil {
			cancel()
		}
	})
	if openErr != nil {
		return nil, openErr
	}
	var refusal *sidecar.DaemonRpcError
	if errors.As(err, &refusal) {
		return nil, &sidecarControlError{Code: refusal.Code, Message: refusal.Message}
	}
	return raw, err
}
