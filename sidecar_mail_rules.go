//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_rules.go -- the person's rule of Burner in the core (DESIGN.md
// §15.9.2, mail.rule) for both application backends: in this process, or through
// this computer's daemon, which takes it from the person's app alone.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The codes of a rule's refusals. An app is told a SidecarMailRuleError* value.
const (
	// the rule, or a list of what was shown, is not as it was
	sidecarMailCodeRuleChanged = "MAIL_RULE_CHANGED"
	// no model of this device's own can answer
	sidecarMailCodeRuleNotHere = "MAIL_RULE_NOT_HERE"
)

type sidecarMailRuleBackend interface {
	ruleRequest(ctx context.Context, request *sidecar.MailListRuleRequest) (*sidecar.MailListRuleResult, error)
}

// See sidecarMailRuleBackend.
func (self *sidecarMailCoreBackend) ruleRequest(ctx context.Context, request *sidecar.MailListRuleRequest) (*sidecar.MailListRuleResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.ListRuleRequest(ctx, request)
}

// See sidecarMailRuleBackend. The daemon asks a model for as long as it takes, so
// that is on a session of its own: the app's other calls go on.
func (self *sidecarMailRemoteBackend) ruleRequest(ctx context.Context, request *sidecar.MailListRuleRequest) (*sidecar.MailListRuleResult, error) {
	request.Network = self.network()
	call := self.remote.call
	if request.Action == "preview_next" {
		session := newSidecarRemoteSession(self.remote)
		defer session.close()
		call = session.call
	}
	var reply *sidecar.MailListRuleResult
	if err := call(ctx, "mail.rule", request, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "the mail's rules through its daemon")
	}
	return reply, nil
}

func (self *SidecarMail) ruleRequest(ctx context.Context, request *sidecar.MailListRuleRequest) (*sidecar.MailListRuleResult, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	backend, ok := self.backend.(sidecarMailRuleBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	reply, err := backend.ruleRequest(ctx, request)
	if err == nil && reply == nil {
		err = errSidecarMailReadEmpty
	}
	return reply, err
}
