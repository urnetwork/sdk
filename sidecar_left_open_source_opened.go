//go:build !ios_extension && !js

package sdk

// sidecar_left_open_source_opened.go -- the threads of this device's harness or of its daemon (SidecarThreads).

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarLeftOpenThreads.
type sidecarOpenedLeftOpenThreads struct {
	owner *Sidecar
}

func newSidecarLeftOpenThreads(owner *Sidecar) sidecarLeftOpenThreads {
	return &sidecarOpenedLeftOpenThreads{owner: owner}
}

type sidecarLeftOpenHears struct {
	changed func(review *sidecar.ThreadReview)
}

// See SidecarThreadsListener. An empty review is one that could not be read.
func (self *sidecarLeftOpenHears) OnChange(reviewJson string) {
	review := &sidecar.ThreadReview{}
	if reviewJson == "" || json.Unmarshal([]byte(reviewJson), review) != nil {
		review = nil
	}
	self.changed(review)
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) watch(changed func(review *sidecar.ThreadReview)) Sub {
	threads := self.owner.Threads()
	if threads == nil {
		// there is nothing to wait for: the read says so
		changed(nil)
		return newSub(func() {})
	}
	return threads.AddListener(&sidecarLeftOpenHears{changed: changed})
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) review(ctx context.Context) (*sidecar.ThreadReview, error) {
	threads := self.owner.Threads()
	if threads == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	reviewJson, err := threads.List()
	if err != nil {
		return nil, err
	}
	review := &sidecar.ThreadReview{}
	if err := json.Unmarshal([]byte(reviewJson), review); err != nil {
		return nil, err
	}
	return review, nil
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) keptCount(ctx context.Context) (int, error) {
	return (&sidecarKeptHarnessSource{owner: self.owner}).count(ctx)
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) watchNoneHeld(told func(none bool)) Sub {
	return self.owner.watchNoDeliveryHeld(told)
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) deviceNames(ctx context.Context) map[string]string {
	return sidecarDeviceNames(ctx, self.owner)
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) agentNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if harness := self.owner.botHarness(); harness != nil {
		for _, agent := range harness.agentStates() {
			names[agent.Agent] = sidecarSessionLine(agent.Name)
		}
	}
	return names
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) acknowledge(ctx context.Context, notice string) error {
	threads := self.owner.Threads()
	if threads == nil {
		return errSidecarThreadsUnavailable
	}
	return threads.Acknowledge(notice)
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) preview(ctx context.Context, choice *sidecar.ThreadChoice) (*sidecar.ThreadPreview, error) {
	threads := self.owner.Threads()
	if threads == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	choiceJson, err := json.Marshal(choice)
	if err != nil {
		return nil, err
	}
	previewJson, err := threads.Preview(string(choiceJson))
	if err != nil {
		return nil, err
	}
	preview := &sidecar.ThreadPreview{}
	if err := json.Unmarshal([]byte(previewJson), preview); err != nil {
		return nil, err
	}
	return preview, nil
}

// See sidecarLeftOpenThreads.
func (self *sidecarOpenedLeftOpenThreads) apply(ctx context.Context, choice *sidecar.ThreadChoice, digest string) error {
	threads := self.owner.Threads()
	if threads == nil {
		return errSidecarThreadsUnavailable
	}
	encoded, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	choiceJson := string(encoded)
	switch choice.Verb {
	case SidecarLeftOpenFinish:
		err = threads.Finish(choiceJson, digest)
	case SidecarLeftOpenDrop:
		err = threads.Drop(choiceJson, digest)
	case SidecarLeftOpenRestore:
		err = threads.Restore(choiceJson, digest)
	default:
		return errSidecarThreadsRequest
	}
	var refusal *sidecarControlError
	switch {
	case err == nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteNotSent):
		return err
	case sidecarLeftOpenIsChanged(err):
		return errSidecarLeftOpenChanged
	case threads.local != nil || errors.Is(err, errSidecarThreadsRequest) || errors.Is(err, errSidecarThreadsUnavailable):
		// the core here answers what it did
		return err
	}
	return errors.Join(errSidecarLeftOpenUnsure, err)
}
