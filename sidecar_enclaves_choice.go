//go:build !ios_extension && (!js || sidecar_page)

// The enclave controllers share the same one-shot local review.
// A failed, canceled or overlapping review cannot leave a prior one live.
package sdk

import (
	"context"
	"reflect"
	"sync"

	"github.com/urnetwork/sidecar"
)

// Resolution only returns the enclave's durable id.
type sidecarEnclaveResolve struct {
	Network string `json:"network,omitempty"`
	Name    string `json:"name"`
}

// The request after resolution. A write must repeat the exact displayed plan.
type sidecarEnclaveChoice[Review any] struct {
	Network   string     `json:"network,omitempty"`
	EnclaveId sidecar.Id `json:"enclave_id"`
	Choice    string     `json:"choice"`
	Review    *Review    `json:"review,omitempty"`
}

// A lookup by name can never silently use the name as an id.
func (self *SidecarEnclaves) resolve(ctx context.Context, name string) (sidecar.Id, error) {
	if name == "" {
		return sidecar.Id{}, sidecar.ErrEnclaveNameMissing
	}
	if self.args.local != nil {
		store, err := self.args.local.EnclaveSettingsStore()
		if err != nil {
			return sidecar.Id{}, err
		}
		return store.ResolveName(ctx, name)
	}
	reply := &sidecarEnclaveLaunchResult{}
	request := &sidecarEnclaveResolve{Network: sidecarSupportNetwork(self.args.remote), Name: name}
	if err := self.args.remote.call(ctx, "enclave.resolve", request, false, reply); err != nil {
		return sidecar.Id{}, err
	}
	id, err := sidecar.ParseId(reply.EnclaveId)
	if err != nil || id == (sidecar.Id{}) || id.String() != reply.EnclaveId {
		return sidecar.Id{}, sidecar.ErrEnclaveNameMissing
	}
	return id, nil
}

// A sheet only consumes the proposal matching its own name and choice.
type sidecarEnclavePending[Review any] struct {
	stateLock sync.Mutex
	name      string
	choice    string
	review    *Review
	planning  bool
	conflict  bool
}

// Do the actual read and encoding outside the lock. A display-only refusal
// can be returned to the app without retaining a confirmable approval.
func (self *sidecarEnclavePending[Review]) plan(name string, choice string, prepare func(string, string) (*Review, error), eligible func(*Review) bool) (string, error) {
	self.stateLock.Lock()
	if self.planning {
		self.conflict = true
		self.stateLock.Unlock()
		return "", sidecar.ErrEnclaveSettingsConflict
	}
	previous := self.review
	sameChoice := self.name == name && self.choice == choice
	self.planning, self.conflict, self.review = true, false, nil
	self.stateLock.Unlock()

	review, err := prepare(name, choice)
	var result string
	if err == nil {
		result, err = sidecarEnclaveJson(review)
	}

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.planning = false
	if err != nil {
		return "", err
	}
	if self.conflict || review == nil || previous != nil && sameChoice && !reflect.DeepEqual(previous, review) {
		return "", sidecar.ErrEnclaveSettingsConflict
	}
	if eligible == nil || eligible(review) {
		self.review, self.name, self.choice = review, name, choice
	}
	return result, nil
}

// Consume on every attempt, including when a previous sheet tries to act.
func (self *sidecarEnclavePending[Review]) take(name string, choice string) *Review {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.planning {
		self.conflict = true
	}
	review := self.review
	self.review = nil
	if self.name != name || self.choice != choice {
		return nil
	}
	return review
}
