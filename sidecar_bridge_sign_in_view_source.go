//go:build !ios_extension && !js

package sdk

// sidecar_bridge_sign_in_view_source.go -- a public name's sign-in over this
// Sidecar's TlsSignIn (sidecar_tls_sign_in.go).

import (
	"context"
	"encoding/json"
	"slices"
)

type sidecarBridgeSignInCoreSource struct {
	owner *Sidecar
	api   *Api
}

func newSidecarBridgeSignInViewSource(owner *Sidecar, api *Api) *sidecarBridgeSignInCoreSource {
	return &sidecarBridgeSignInCoreSource{owner: owner, api: api}
}

// See sidecarBridgeSignInSource.
func (self *sidecarBridgeSignInCoreSource) names() ([]byte, bool) {
	signIn := self.owner.TlsSignIn()
	stateJson, err := signIn.State()
	if err != nil {
		return nil, false
	}
	signIn.stateLock.Lock()
	defer signIn.stateLock.Unlock()
	// a read that came in between is told, and read again
	return []byte(stateJson), signIn.stateRead && signIn.stateJson == stateJson
}

type sidecarBridgeSignInListener func()

func (self sidecarBridgeSignInListener) OnTlsSignInChanged() {
	self()
}

func (self *sidecarBridgeSignInCoreSource) listen(changed func()) Sub {
	return self.owner.TlsSignIn().AddListener(sidecarBridgeSignInListener(changed))
}

func (self *sidecarBridgeSignInCoreSource) refresh() {
	self.owner.TlsSignIn().Refresh()
}

func sidecarBridgeSignInAnswerOf(answerJson string, err error) (*sidecarBridgeSignInAnswer, error) {
	if err != nil {
		return nil, err
	}
	answer := &sidecarBridgeSignInAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		return nil, err
	}
	return answer, nil
}

func (self *sidecarBridgeSignInCoreSource) setInvites(ctx context.Context, name string, emails []string) (*sidecarBridgeSignInAnswer, error) {
	emailsJson, err := json.Marshal(emails)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeSignInAnswerOf(self.owner.TlsSignIn().SetInvites(name, string(emailsJson)))
}

func (self *sidecarBridgeSignInCoreSource) setRoutes(ctx context.Context, name string, routesJson []byte) (*sidecarBridgeSignInAnswer, error) {
	return sidecarBridgeSignInAnswerOf(self.owner.TlsSignIn().SetRoutes(name, string(routesJson)))
}

func (self *sidecarBridgeSignInCoreSource) settle(ctx context.Context, name string, routesJson []byte) error {
	routes := []sidecarBridgeNameRoute{}
	if err := json.Unmarshal(routesJson, &routes); err != nil {
		return err
	}
	changed := make(chan struct{}, 1)
	// listening asks for a read
	sub := self.listen(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer sub.Close()
	for {
		stateJson, read := self.names()
		if held, err := sidecarBridgeNameOf(stateJson, name); err == nil && read && held != nil && slices.Equal(held.Routes, routes) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (self *sidecarBridgeSignInCoreSource) setSignIn(ctx context.Context, name string, audience string, visitorsPay string) (*sidecarBridgeSignInAnswer, error) {
	if visitorsPay == SidecarBridgePayOff {
		// what visitors agreed to is ended with the person's own sign-in, which
		// Connected apps holds
		release := self.owner.ConnectedApps().holdApi(self.api)
		defer release()
	}
	return sidecarBridgeSignInAnswerOf(self.owner.TlsSignIn().SetSignIn(name, audience, visitorsPay))
}
