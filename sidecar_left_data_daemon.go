//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_left_data_daemon.go -- what earlier sign-ins left on a computer, by the rules of sidecar_left_data.go. The state is
// the computer's own, which the app's services and an installed ur share:
//
//	no ur runs      the state is asked and erased by itself, under the lock that a daemon would hold. An installed ur that
//	                was in a network by this state is in none afterwards, as after ur logout
//	the app's runs  it ends after a sign-out, or with the page of a deleted network, and is waited for
//	another ur      it is somebody's who is signed in there: nothing is left, and nothing goes. ur logout is its way out
//	a Mac's app     may not read the state, and its ur goes on after the sign-out: that ur is asked (_ur.go)

import (
	"context"
	"errors"
	"time"
)

// How often a daemon of this process that ends is looked for again.
const sidecarLeftDataLook = 200 * time.Millisecond

// What earlier sign-ins left on this computer.
func (self *SidecarDaemon) LeftData(callback SidecarLeftDataCallback) {
	if callback == nil {
		return
	}
	go func() {
		callback.Result(traceWithReturnError(self.leftData))
	}()
}

func (self *SidecarDaemon) leftData() (*SidecarLeftData, error) {
	if self.asksItsUr() {
		return self.leftDataOfUr()
	}
	left := newSidecarLeftData()
	err := self.withoutServices(func(ctx context.Context) error {
		one, err := self.host.left(self.instance())
		left.add(self.instance(), one)
		return err
	})
	switch {
	case errors.Is(err, errSidecarLeftDataInUse):
		return newSidecarLeftData(), nil
	case err != nil:
		return nil, err
	}
	return left, nil
}

// Erases what earlier sign-ins left on this computer of the networks of ids, the ids of LeftData's rows that the person left
// chosen. The same call goes on with one that left something of them.
func (self *SidecarDaemon) EraseLeftData(ids *StringList, callback SidecarResultCallback) {
	go func() {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseLeftData(ids) })
		if callback != nil {
			callback.Result(newSidecarLeftDataResult(err), nil)
		}
	}()
}

func (self *SidecarDaemon) eraseLeftData(ids *StringList) error {
	chosen, err := sidecarLeftChosen(ids)
	if err != nil {
		return err
	}
	networkIds, ok := chosen[self.instance()]
	if !ok {
		return errSidecarLeftDataUnnamed
	}
	if self.asksItsUr() {
		err = self.eraseLeftDataOfUr(networkIds)
	} else {
		err = self.withoutServices(func(ctx context.Context) error { return self.host.eraseLeft(ctx, self.instance(), networkIds) })
	}
	if err != nil {
		return err
	}
	return eraseSidecarKeptPurchases(self.localState, networkIds)
}

// Does act where nobody is signed in and nothing in this process has the state: errSidecarLeftDataInUse else.
func (self *SidecarDaemon) withoutServices(act func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(self.ctx, SidecarInAppCloseMillis*time.Millisecond)
	defer cancel()
	for {
		if self.api.GetByJwt() != "" {
			return errSidecarLeftDataInUse
		}
		if !self.host.isInApp() {
			// an erase that began goes on
			return act(context.WithoutCancel(ctx))
		}
		select {
		case <-ctx.Done():
			return errSidecarLeftDataInUse
		case <-time.After(sidecarLeftDataLook):
		}
	}
}
