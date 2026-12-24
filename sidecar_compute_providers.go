//go:build !ios_extension && !js

// Direct provider choices are made by the person viewing a particular
// revision. The daemon and the local Sidecar both recheck it on submission.
package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The direct providers' state, counts and decisions, with open questions first.
func (self *SidecarCompute) Providers() (string, error) {
	return self.Overruns("")
}

// A page of the visible overruns. An empty request selects the newest calls.
// A later page carries the same provider controls as the first.
func (self *SidecarCompute) Overruns(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarComputeChargesRequest{}
		if err := sidecarComputeDecode(requestJson, request); err != nil {
			return "", err
		}
		result, err := self.overruns(self.ctx(), request.Cursor)
		if err != nil {
			return "", err
		}
		view := &sidecar.ComputeOverrunsView{}
		if err := json.Unmarshal([]byte(result), view); err != nil {
			return "", err
		}
		questions := map[string]sidecar.ComputeProviderStatus{}
		if view.CanAnswer {
			for _, provider := range view.Providers {
				if provider == nil || provider.Revision < 0 || provider.Provider == "" {
					return "", errSidecarComputeRequest
				}
				questions[provider.Provider] = *provider
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.providerQuestions = questions
		return result, nil
	})
}

// One page's JSON, for the cursor, "" for the newest.
func (self *SidecarCompute) overruns(ctx context.Context, cursor string) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		params := &sidecarControlComputeChargesParams{Network: sidecarSupportNetwork(remote), Cursor: cursor}
		return sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeOverruns, params, false)
	}
	return sidecarComputeJson(client.Overruns(ctx, cursor))
}

// The app's confirmed choice on a provider it displayed. A new choice
// requires a fresh read. An unsuccessful request is safe to retry.
func (self *SidecarCompute) AnswerOverrun(provider string, answer string) error {
	return traceWithError(func() error {
		self.stateLock.Lock()
		displayed, ok := self.providerQuestions[provider]
		self.stateLock.Unlock()
		if !ok {
			return sidecar.ErrComputeProviderChoice
		}
		switch answer {
		case "keep":
			if !displayed.Open {
				return sidecar.ErrComputeProviderChoice
			}
		case "stop", "resume":
			if (answer == "resume") != (displayed.State == "stopped") {
				return sidecar.ErrComputeProviderChoice
			}
		default:
			return sidecar.ErrComputeProviderChoice
		}
		decision := sidecar.ComputeProviderDecision{Provider: provider, Answer: answer, Revision: displayed.Revision}
		if answer == "stop" {
			if !displayed.StopPreview.Complete(provider) {
				return sidecar.ErrComputeProviderChoice
			}
			decision.PolicyRevision = displayed.StopPreview.PolicyRevision
		}
		if err := self.answerOverrun(self.ctx(), decision); err != nil {
			return err
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.providerQuestions[provider].Revision == displayed.Revision {
			delete(self.providerQuestions, provider)
		}
		return nil
	})
}

// Sends a choice as it was confirmed. The core checks it again against what the
// provider is now, and takes one that it already has.
func (self *SidecarCompute) answerOverrun(ctx context.Context, decision sidecar.ComputeProviderDecision) error {
	client, remote, err := self.backend()
	if err != nil {
		return err
	}
	finish := self.beginChange()
	changed := false
	defer func() { finish(changed) }()
	if remote != nil {
		params := &struct {
			Network string `json:"network,omitempty"`
			sidecar.ComputeProviderDecision
		}{Network: sidecarSupportNetwork(remote), ComputeProviderDecision: decision}
		result, err := sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeAnswerOverrun, params, true)
		if err != nil {
			return err
		}
		if refusal := sidecarComputeRemoteRefusal(result); refusal != nil {
			return &sidecarComputeRefusalError{code: refusal.Code}
		}
	} else if err := client.AnswerOverrun(ctx, decision, sidecar.SidecarActConfirmed); err != nil {
		return err
	}
	changed = true
	return nil
}

func newSidecarModelProvidersCalls(owner *Sidecar) sidecarModelProvidersCalls {
	return owner.Compute()
}

func (self *SidecarCompute) overrunsView(ctx context.Context, cursor string) (*sidecar.ComputeOverrunsView, error) {
	word, err := self.overruns(ctx, cursor)
	if err != nil {
		return nil, err
	}
	view := &sidecar.ComputeOverrunsView{}
	if err := sidecarComputeReadJson(word, nil, view); err != nil {
		return nil, err
	}
	return view, nil
}

type sidecarModelProvidersComputeListener func()

func (self sidecarModelProvidersComputeListener) OnComputeChanged() { self() }

func (self *SidecarCompute) listenProviders(changed func()) Sub {
	return self.AddListener(sidecarModelProvidersComputeListener(changed))
}
