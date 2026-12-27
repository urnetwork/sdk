//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_publish_name_enclave.go -- the public names of the ports of one enclave
// of the person's (the core's DESIGN.md, 13.10). Its own Sidecar answers over the
// link that manages the agents there, as another computer of theirs does, checks
// each request itself and files it for the person. The bridge's row names the
// enclave by its id and the link by its name, so the name is read first.

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type sidecarPublishNameEnclave struct {
	enclaveId string
	callerOf  func() (*sidecarHarnessCaller, error)

	stateLock sync.Mutex
	// nil until the enclave's name was read
	there *sidecarPublishNameThere
	// how often the page follows it, for a link that is made later
	followCount int
}

func newSidecarPublishNameEnclave(enclaveId string, callerOf func() (*sidecarHarnessCaller, error)) *sidecarPublishNameEnclave {
	return &sidecarPublishNameEnclave{enclaveId: enclaveId, callerOf: callerOf}
}

// The way to the enclave, once the person's own list of enclaves holds it.
func (self *sidecarPublishNameEnclave) link(ctx context.Context) (*sidecarPublishNameThere, error) {
	there := func() *sidecarPublishNameThere {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.there
	}()
	if there != nil {
		return there, nil
	}
	caller, err := self.callerOf()
	if err != nil {
		return nil, err
	}
	enclaves, err := caller.enclaves(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(enclaves, func(enclave *sidecar.EnclaveSummary) bool {
		return enclave != nil && enclave.EnclaveId.String() == self.enclaveId && enclave.Name != ""
	})
	if i < 0 {
		return nil, sidecarPublishNameUnavailable(SidecarPublishNameUnavailableEnclave, nil)
	}
	held := newSidecarHarnessHeldLink(SidecarHarnessEnclave+":"+enclaves[i].Name, self.callerOf)
	held.admits = func(ctx context.Context, caller *sidecarHarnessCaller) error {
		row, err := caller.rosterRow(ctx, held.device)
		switch {
		case err != nil && !sidecarHarnessErrorIs(err, sidecar.ErrRemoteHarnessUnavailable):
			return err
		case err != nil || row.Id != held.device:
			return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableEnclave, err)
		}
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.there == nil {
		self.there = &sidecarPublishNameThere{held: held}
		held.follow(self.followCount)
	}
	return self.there, nil
}

func (self *sidecarPublishNameEnclave) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	there, err := self.link(ctx)
	if err != nil {
		return err
	}
	err = there.ask(ctx, method, paramsOf, answer)
	if readError := (*sidecarReadError)(nil); errors.As(err, &readError) && readError.id == SidecarPublishNameUnavailableNone {
		return sidecarPublishNameUnavailable(SidecarPublishNameUnavailableEnclave, err)
	}
	return err
}

func (self *sidecarPublishNameEnclave) again() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.there != nil {
		self.there.again()
	}
}

func (self *sidecarPublishNameEnclave) followBy(count int) {
	there := func() *sidecarPublishNameThere {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.followCount += count
		return self.there
	}()
	if there != nil {
		there.held.follow(count)
	}
}

func (self *sidecarPublishNameEnclave) follow() Sub {
	self.followBy(1)
	return newSub(func() { self.followBy(-1) })
}

func (self *sidecarPublishNameEnclave) deviceName(ctx context.Context) string {
	there, err := self.link(ctx)
	if err != nil {
		return ""
	}
	return there.deviceName(ctx)
}
