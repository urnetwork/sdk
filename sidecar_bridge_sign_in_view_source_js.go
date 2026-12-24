//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bridge_sign_in_view_source_js.go -- a public name's sign-in on ur.io, to
// read: the names as the page's core compiled the network's rules
// (sidecar_bridge_page.go).

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often the names are read again while the page is open, as an app does.
const sidecarBridgePageNamesInterval = time.Minute

// See sidecarBridgeSignInSource.
type sidecarBridgeSignInPageSource struct {
	owner *Sidecar
	// takes an ask for a read, where it holds none yet
	wake chan struct{}

	stateLock sync.Mutex
	stateJson []byte
	read      bool
}

func newSidecarBridgeSignInViewSource(owner *Sidecar, api *Api) *sidecarBridgeSignInPageSource {
	return &sidecarBridgeSignInPageSource{owner: owner, wake: make(chan struct{}, 1), stateJson: []byte(`{"endpoints":[]}`)}
}

func (self *sidecarBridgeSignInPageSource) names() ([]byte, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stateJson, self.read
}

// Reads the names, and says whether they changed.
func (self *sidecarBridgeSignInPageSource) readNames() bool {
	stateJson, err := func() ([]byte, error) {
		core, _ := self.owner.viewBackends()
		if core == nil {
			return nil, errSidecarViewUnavailable
		}
		state, err := core.TlsSignInState()
		if err != nil {
			return nil, err
		}
		return json.Marshal(sidecarBridgePageNames(state))
	}()
	read := err == nil
	if err != nil {
		code := "unavailable"
		if errors.Is(err, sidecar.ErrSidecarClosed) {
			code = "closed"
		}
		stateJson = []byte(`{"endpoints":[],"unavailable":{"code":"` + code + `"}}`)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	changed := string(self.stateJson) != string(stateJson) || self.read != read
	self.stateJson, self.read = stateJson, read
	return changed
}

func (self *sidecarBridgeSignInPageSource) listen(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go func() {
		tick := time.NewTicker(sidecarBridgePageNamesInterval)
		defer tick.Stop()
		for {
			if self.readNames() && ctx.Err() == nil {
				changed()
			}
			select {
			case <-ctx.Done():
				return
			case <-self.wake:
			case <-tick.C:
			}
		}
	}()
	return newSub(cancel)
}

func (self *sidecarBridgeSignInPageSource) refresh() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

func (self *sidecarBridgeSignInPageSource) setInvites(ctx context.Context, name string, emails []string) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInPageSource) setRoutes(ctx context.Context, name string, routesJson []byte) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInPageSource) settle(ctx context.Context, name string, routesJson []byte) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgeSignInPageSource) setSignIn(ctx context.Context, name string, audience string, visitorsPay string) (*sidecarBridgeSignInAnswer, error) {
	return nil, errSidecarViewNotBuilt()
}
