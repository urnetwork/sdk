//go:build !ios_extension && !js

// Attached sessions (§7.12, §15.3). Task, steer, stop and one prompt answer are
// the person's actions in the app. Neither backend accepts a caller's sender,
// device, member or permission claims. Message text and results are untrusted.

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

type sidecarHarnessRunsSettings struct {
	// Delay between reads while subscribed. Positive and short compared with the prompt deadline.
	RefreshInterval time.Duration
}

func defaultSidecarHarnessRunsSettings() *sidecarHarnessRunsSettings {
	return &sidecarHarnessRunsSettings{RefreshInterval: 2 * time.Second}
}

// Invalidates the two views. Read Offers and List again before displaying controls.
type SidecarHarnessRunsListener interface {
	HarnessRunsChanged()
}

type sidecarHarnessRunsWatch struct {
	cancel context.CancelFunc
	wake   chan struct{}
}

// One member's attached sessions on this Sidecar's network. Safe for concurrent use.
type SidecarHarnessRuns struct {
	ctx       context.Context
	cancel    context.CancelFunc
	settings  *sidecarHarnessRunsSettings
	clock     sidecar.Clock
	args      *sidecarComputeArgs
	stateLock sync.Mutex
	listeners *connect.CallbackList[SidecarHarnessRunsListener]
	watch     *sidecarHarnessRunsWatch
}

func newSidecarHarnessRuns(args *sidecarComputeArgs) *SidecarHarnessRuns {
	parent := args.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &SidecarHarnessRuns{
		ctx: ctx, cancel: cancel, args: args, settings: defaultSidecarHarnessRunsSettings(), clock: sidecar.RealClock{},
		listeners: connect.NewCallbackList[SidecarHarnessRunsListener](),
	}
}

func (self *SidecarHarnessRuns) close() {
	self.cancel()
}

type sidecarControlRunsParams struct {
	Network string          `json:"network"`
	Request json.RawMessage `json:"request,omitempty"`
}

func (self *SidecarHarnessRuns) call(ctx context.Context, method string, requestJson string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	changed := method != "runs.offers" && method != "runs.list"
	raw := jsontext.Value(requestJson)
	if changed && (raw.Kind() != '{' || !raw.IsValid()) {
		return "", errors.New("invalid_request")
	}
	var result json.RawMessage
	var err error
	switch {
	case self.args.local != nil:
		result, err = self.args.local.AttachedRunAsPerson(ctx, method, json.RawMessage(raw))
	case self.args.remote != nil:
		remote := self.args.remote
		params := &sidecarControlRunsParams{Network: sidecarSupportNetwork(remote), Request: json.RawMessage(raw)}
		err = remote.call(ctx, method, params, changed, &result)
	default:
		return "", ErrSidecarComputeNotBuilt
	}
	if err != nil {
		return "", err
	}
	if changed {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.watch != nil {
			select {
			case self.watch.wake <- struct{}{}:
			default:
			}
		}
	}
	return string(result), nil
}

// A JSON array of the person's offers. Each id identifies one device, session, model and effort.
func (self *SidecarHarnessRuns) Offers() (string, error) {
	return traceWithReturnError(func() (string, error) { return self.call(self.ctx, "runs.offers", "") })
}

// The person's run cards as a JSON array, including any live prompt for this device.
func (self *SidecarHarnessRuns) List() (string, error) {
	return traceWithReturnError(func() (string, error) { return self.call(self.ctx, "runs.list", "") })
}

// Send {offer, task, when_busy, disclosure: {id, version}} after reviewing the
// disclosure in Offers. Answers {run} or {matches} when a choice remains.
func (self *SidecarHarnessRuns) Start(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.call(self.ctx, "runs.start", requestJson) })
}

// Send {run, text, mode?} or switch a waiting run with {run, when_busy}.
func (self *SidecarHarnessRuns) Steer(requestJson string) error {
	return traceWithError(func() error {
		_, err := self.call(self.ctx, "runs.steer", requestJson)
		return err
	})
}

// Stop an active run where supported, or withdraw a queued request.
func (self *SidecarHarnessRuns) Stop(run string) error {
	run = idDigitsOf(run)
	return traceWithError(func() error {
		if _, err := sidecar.ParseAgentThreadId(run); err != nil {
			return errors.New("invalid_request")
		}
		_, err := self.call(self.ctx, "runs.stop", `{"run":"`+run+`"}`)
		return err
	})
}

// Answer one current prompt with {run, prompt, allow}. An app calls this only from the person's tap.
func (self *SidecarHarnessRuns) Answer(requestJson string) error {
	return traceWithError(func() error {
		_, err := self.call(self.ctx, "runs.answer", requestJson)
		return err
	})
}

// Close the subscription to stop listening. The last Close cancels the current read.
func (self *SidecarHarnessRuns) AddListener(listener SidecarHarnessRunsListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if listener == nil || self.ctx.Err() != nil || self.args.local == nil && self.args.remote == nil {
			return newSub(func() {})
		}
		id := self.listeners.Add(listener)
		if self.watch == nil {
			ctx, cancel := context.WithCancel(self.ctx)
			watch := &sidecarHarnessRunsWatch{cancel: cancel, wake: make(chan struct{}, 1)}
			self.watch = watch
			go self.refresh(ctx, watch)
		}
		return newSub(func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.listeners.Remove(id)
			if len(self.listeners.Get()) == 0 && self.watch != nil {
				self.watch.cancel()
				self.watch = nil
			}
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// The remote control channel has no notifications. Compare digests rather than
// retaining a second copy of the member's text. A lost backend invalidates both views.
func (self *SidecarHarnessRuns) refresh(ctx context.Context, watch *sidecarHarnessRunsWatch) {
	var previous [sha256.Size]byte
	readCtx := ctx
	for ctx.Err() == nil {
		offers, offersErr := self.call(readCtx, "runs.offers", "")
		runs, runsErr := self.call(readCtx, "runs.list", "")
		var digest [sha256.Size]byte
		if offersErr == nil && runsErr == nil {
			digest = sha256.Sum256([]byte(offers + "\x00" + runs))
		}
		if previous != digest {
			previous = digest
			for _, listener := range self.listeners.Get() {
				if ctx.Err() != nil {
					return
				}
				connect.HandleError(func() { listener.HarnessRunsChanged() })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-watch.wake:
			readCtx = ctx
		case <-self.clock.After(self.settings.RefreshInterval):
			// nobody asked just now (sidecar.WithoutHolderWait)
			readCtx = sidecar.WithoutHolderWait(ctx)
		}
	}
}
