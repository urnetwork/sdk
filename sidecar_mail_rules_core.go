//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_rules_core.go -- what the page Rules
// (sidecar_mail_rules_view_controller.go) reads and changes of this Sidecar's
// mail, through the same source as the other mail screens
// (sidecar_mail_desk_core.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The rules of Burner (sidecar_mail_rules_view_controller.go) for the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailRulesViewController(api *Api) *SidecarMailRulesViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailRulesViewController(self.ctx, source, desk, defaultSidecarMailRulesSettings())
}

func sidecarDeskMailRulesOf(reply *sidecar.MailListRuleResult) ([]*sidecarDeskMailRule, error) {
	if len(reply.Rules) == 0 {
		return nil, errSidecarMailReadEmpty
	}
	rules := []*sidecarDeskMailRule{}
	for _, rule := range reply.Rules {
		if rule == nil || rule.Id == "" || rule.DoneCount < 0 || rule.TodayCount < 0 {
			return nil, errSidecarMailReadEmpty
		}
		own := &sidecarDeskMailRule{
			id: rule.Id, on: rule.On, doneCount: int(rule.DoneCount), todayCount: int(rule.TodayCount), lastRunMillis: rule.LastRun,
			messageMinCount: int(rule.MessageMinCount), windowDays: int(rule.WindowDays), dayMaxCount: int(rule.DayMaxCount),
		}
		switch rule.NotHere {
		case "":
		case sidecar.MailListRuleNoModel:
			own.notHereId = SidecarMailRuleNoModel
		case sidecar.MailListRuleModelNotReady:
			own.notHereId = SidecarMailRuleModelNotReady
		default:
			// a later daemon's reason too
			own.notHereId = SidecarMailRuleModelUnread
		}
		rules = append(rules, own)
	}
	return rules, nil
}

// See sidecarMailRulesSource. A daemon from before the rules has none to show.
func (self *sidecarMailOwnerSource) readMailRules(ctx context.Context) ([]*sidecarDeskMailRule, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskMailRule, error) {
		reply, err := mail.ruleRequest(ctx, &sidecar.MailListRuleRequest{Action: "list"})
		var notLanded *sidecarMailNotLandedError
		if errors.As(err, &notLanded) {
			return nil, &sidecarReadError{state: SidecarReadUnavailable, cause: err}
		}
		if err != nil {
			return nil, err
		}
		return sidecarDeskMailRulesOf(reply)
	})
}

// See sidecarMailToolsSource.
func (self *sidecarMailOwnerSource) countMailRules(ctx context.Context) (int, error) {
	rules, err := self.readMailRules(ctx)
	count := 0
	for _, rule := range rules {
		if rule.on {
			count += 1
		}
	}
	return count, err
}

func sidecarDeskMailRulePreviewOf(reply *sidecar.MailListRuleResult) (*sidecarDeskMailRulePreview, error) {
	if reply.Preview == nil || reply.Preview.Review == "" || reply.Preview.CheckedCount < 0 || reply.Preview.ToCheckCount < reply.Preview.CheckedCount {
		return nil, errSidecarMailReadEmpty
	}
	preview := &sidecarDeskMailRulePreview{
		review: reply.Preview.Review, checkedCount: int(reply.Preview.CheckedCount), toCheckCount: int(reply.Preview.ToCheckCount), done: reply.Preview.Done,
	}
	keys := map[string]bool{}
	for _, list := range reply.Preview.Lists {
		if list == nil || list.Key == "" || keys[list.Key] {
			return nil, errSidecarMailReadEmpty
		}
		keys[list.Key] = true
		preview.lists = append(preview.lists, &sidecarDeskMailRuleSender{
			key: list.Key, name: list.Name, address: list.Address, verified: list.Verified, messageCount: int(list.MessageCount), lastMillis: list.LastMillis,
		})
	}
	return preview, nil
}

// See sidecarMailRulesSource. The mail's own bound is for a call that asks no
// model.
func (self *sidecarMailOwnerSource) readMailRulePreview(ctx context.Context, ruleId string, review string) (*sidecarDeskMailRulePreview, error) {
	if review == "" {
		return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailRulePreview, error) {
			reply, err := mail.ruleRequest(ctx, &sidecar.MailListRuleRequest{Action: "preview", RuleId: ruleId})
			if err != nil {
				return nil, err
			}
			return sidecarDeskMailRulePreviewOf(reply)
		})
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	// another call may hold the model at first, and then it answers
	callCtx, cancel := sidecar.WithRequestTimeout(ctx, nil, mail.settings.CallTimeout+2*sidecar.DefaultMailListRuleSettings().AskTimeout)
	defer cancel()
	reply, err := mail.ruleRequest(callCtx, &sidecar.MailListRuleRequest{Action: "preview_next", Review: review})
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	preview, err := sidecarDeskMailRulePreviewOf(reply)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return preview, nil
}

// See sidecarMailRulesSource.
func (self *sidecarMailOwnerSource) turnOnMailRule(ctx context.Context, review string, keepKeys []string) ([]*sidecarDeskMailRule, error) {
	return self.writeMailRule(ctx, &sidecar.MailListRuleRequest{Action: "turn_on", Review: review, Keep: keepKeys})
}

// See sidecarMailRulesSource.
func (self *sidecarMailOwnerSource) turnOffMailRule(ctx context.Context, ruleId string) ([]*sidecarDeskMailRule, error) {
	return self.writeMailRule(ctx, &sidecar.MailListRuleRequest{Action: "turn_off", RuleId: ruleId})
}

// See sidecarMailBlockedSource.
func (self *sidecarMailOwnerSource) keepRuleList(ctx context.Context, key string, keep bool) error {
	_, err := self.writeMailRule(ctx, &sidecar.MailListRuleRequest{Action: "keep", Key: key, Kept: &keep})
	return err
}

func (self *sidecarMailOwnerSource) writeMailRule(ctx context.Context, request *sidecar.MailListRuleRequest) ([]*sidecarDeskMailRule, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskMailRule, error) {
		reply, err := mail.ruleRequest(ctx, request)
		if err != nil {
			return nil, err
		}
		return sidecarDeskMailRulesOf(reply)
	})
}
