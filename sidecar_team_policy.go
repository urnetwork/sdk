//go:build !ios_extension && !js

// The team view controller's policy document (DESIGN.md §8.5, §8.8's Saving; D-ACL-9): what a network allows, as the
// text ur acl show, ur acl test and ur acl push work on, read and saved by a person's app on its own device, in the core
// or in ur daemon. A phone that holds its own network's store has no ur beside it, so this is where its person writes
// a first policy, which mail addresses and every other rule that is not a default need. It holds for a network of one
// person as for a Team; the server learns nothing of it.
//
//	Policy()              {"policy": {"source", "saved", "config_version", "plan_unknown"}}: the document the network
//	                      saved, or for a network with none the one that says what holds without it, whole and with a
//	                      note to each rule, to change and save (saved false)
//	PlanPolicy(json)      {"source"}: what saving it does: plan.tests, the document's own tests, whose failures no save
//	                      passes; the readers each repo gains and loses, the member each email is (resolutions), and the
//	                      digest SavePolicy takes back. preview_only says this device can show it and not save it. A
//	                      document that does not parse, or says what the plan does not hold, is refused with the rule and
//	                      the reason, in words
//	SavePolicy(json)      {"source", "digest"}, the person having confirmed what the plan showed: signs and saves it as
//	                      the network's. Refused, to be planned again, once the policy or the config changed since
//
// The members of the document's emails are read from the server's member list (Owners and Admins read it), and the signing
// device holds each to the verified log. The server says which member an email is, so an app shows the plan's resolutions,
// each new or changed one with its member, before the person confirms: a signature under an email alone would let the server
// choose whom the rules mean.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods. TestSidecarTeamRemotePolicyMethodsMatchUr holds them to ur's.
const (
	sidecarControlMethodAclShow     = "acl.show"
	sidecarControlMethodAclPushPlan = "acl.push.plan"
	sidecarControlMethodAclPush     = "acl.push"
)

// The member device's side of the policy document.
type sidecarTeamPolicyCore interface {
	policyDocument(ctx context.Context) (*sidecar.AclPolicyDocument, error)
	// What saving a document does, or in need_members the emails it has to be told the members of.
	planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, error)
	// Signs and saves the document, the person having confirmed its plan in the app's UI.
	savePolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicySaveAnswer, error)
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamLocalCore) policyDocument(ctx context.Context) (*sidecar.AclPolicyDocument, error) {
	return self.local.AclPolicyDocument(ctx)
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamLocalCore) planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, error) {
	return sidecar.AclPolicyPlanAnswerOf(self.local.PlanAclPolicyWithSubjects(ctx, []byte(request.Source), &sidecar.AclWriterSubjects{Members: request.Members}))
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamLocalCore) savePolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicySaveAnswer, error) {
	digest, err := request.PlanDigest()
	if err != nil {
		return nil, err
	}
	pin, err := self.local.SaveAclPolicyWithSubjects(ctx, []byte(request.Source), digest, sidecar.SidecarActConfirmed, &sidecar.AclWriterSubjects{Members: request.Members})
	if err != nil {
		return nil, err
	}
	return &sidecar.AclPolicySaveAnswer{EntryVersion: pin.GetVersion()}, nil
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamRemoteCore) policyDocument(ctx context.Context) (*sidecar.AclPolicyDocument, error) {
	reply := &sidecar.AclPolicyDocument{}
	if err := self.remote.call(ctx, sidecarControlMethodAclShow, self.networkParams(), false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// request as the daemon takes it: of the network this Sidecar follows, whatever the app's JSON named.
func (self *sidecarTeamRemoteCore) policyRequestOf(request *sidecar.AclPolicyRequest) *sidecar.AclPolicyRequest {
	named := *request
	if network := self.followedNetwork(); network != "" {
		named.Network = network
	}
	return &named
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamRemoteCore) planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, error) {
	reply := &sidecar.AclPolicyPlanAnswer{}
	if err := self.remote.call(ctx, sidecarControlMethodAclPushPlan, self.policyRequestOf(request), false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTeamPolicyCore: a Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) savePolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicySaveAnswer, error) {
	reply := &sidecar.AclPolicySaveAnswer{}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodAclPush, self.policyRequestOf(request), reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamNoCore) policyDocument(ctx context.Context) (*sidecar.AclPolicyDocument, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamNoCore) planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamPolicyCore.
func (self *sidecarTeamNoCore) savePolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicySaveAnswer, error) {
	return nil, errSidecarTeamNoCore
}

// Policy's answer.
type sidecarTeamPolicyAnswer struct {
	sidecarTeamRefusal
	Policy *sidecar.AclPolicyDocument `json:"policy,omitempty"`
}

// The network's policy document, or the one its first starts from (the file's comment). Nothing is signed.
func (self *SidecarTeam) Policy() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, cancel := self.callCtx()
		defer cancel()
		answer := &sidecarTeamPolicyAnswer{}
		document, err := self.core.policyDocument(ctx)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		// a read changes nothing, so it tells no listener
		answer.Policy, answer.Ok = document, true
		return sidecarTeamJson(answer)
	})
}

// PlanPolicy's answer.
type sidecarTeamPolicyPlanAnswer struct {
	sidecarTeamRefusal
	Plan *sidecar.AclPolicyPlanAnswer `json:"plan,omitempty"`
}

// The members of emails, from the server's member list, read on once it holds them all: a later page may hold a second
// member of one of the emails, and neither is then this device's to choose. A person with no membership yet is a refusal
// that names them, and so is one on none of the pages read of a list that goes on, who may well be a member.
func (self *SidecarTeam) policyMembers(ctx context.Context, emails []string) (map[string]sidecar.Id, *sidecarTeamRefusal) {
	members := map[string]sidecar.Id{}
	missing := func() []string {
		return slices.DeleteFunc(slices.Clone(emails), func(email string) bool {
			_, found := members[email]
			return found
		})
	}
	after := ""
	for range self.settings.PolicyMemberPageCount {
		page := &sidecarTeamMembersPage{}
		if _, refusal := self.callMemberRoute(ctx, nil, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			return api.teamMembersFor(ctx, after, session)
		}, page); refusal != nil {
			return nil, refusal
		}
		for _, member := range page.Members {
			if member == nil || member.MemberId == nil {
				continue
			}
			after = member.MemberId.String()
			if member.Email == nil || member.Pending {
				continue
			}
			email, memberId := strings.ToLower(*member.Email), sidecar.Id(member.MemberId.id)
			if !slices.Contains(emails, email) {
				continue
			}
			if other, found := members[email]; found && other != memberId {
				// taking either would sign for a person nobody chose
				return nil, sidecarTeamRequestRefusal("the team's member list holds more than one member as " + email + ", so which of them is meant is not known")
			}
			members[email] = memberId
		}
		if !page.More || len(page.Members) == 0 {
			if len(missing()) == 0 {
				return members, nil
			}
			return nil, sidecarTeamRequestRefusal("the team has no member " + strings.Join(missing(), ", ") + ": invite them first")
		}
	}
	if len(missing()) == 0 {
		return members, nil
	}
	return nil, sidecarTeamRequestRefusal(fmt.Sprintf("the first %d pages of the team's member list, the most a change of its rules reads, do not hold %s",
		self.settings.PolicyMemberPageCount, strings.Join(missing(), ", ")))
}

// The document's plan, the members its emails are looked up where the signing device asks for them.
func (self *SidecarTeam) planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, *sidecarTeamRefusal) {
	plan, err := self.core.planPolicy(ctx, request)
	if err == nil && 0 < len(plan.NeedMembers) {
		members, refusal := self.policyMembers(ctx, plan.NeedMembers)
		if refusal != nil {
			return nil, refusal
		}
		request.Members = members
		if plan, err = self.core.planPolicy(ctx, request); err == nil && 0 < len(plan.NeedMembers) {
			err = errors.New("the signing device still asks for the members it was given")
		}
	}
	if err != nil {
		return nil, self.coreRefusal(err)
	}
	return plan, nil
}

// The request of a plan or a save. A document that does not parse asks nothing of any device.
func sidecarTeamPolicyRequestOf(requestJson string) (*sidecar.AclPolicyRequest, *sidecarTeamRefusal, error) {
	request := &sidecar.AclPolicyRequest{}
	if err := sidecarTeamDecode(requestJson, request); err != nil {
		return nil, nil, err
	}
	if request.Source == "" {
		return request, sidecarTeamRequestRefusal("the policy is empty"), nil
	}
	if _, err := sidecar.ParseAclPolicy([]byte(request.Source)); err != nil {
		return request, sidecarTeamRequestRefusal(err.Error()), nil
	}
	return request, nil, nil
}

// What saving a policy document does (the file's comment). Nothing is signed.
func (self *SidecarTeam) PlanPolicy(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, refusal, err := sidecarTeamPolicyRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamPolicyPlanAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		plan, refusal := self.planPolicy(ctx, request)
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		// a plan changes nothing, so it tells no listener
		answer.Plan, answer.Ok = plan, true
		return sidecarTeamJson(answer)
	})
}

// SavePolicy's answer.
type sidecarTeamPolicySaveAnswer struct {
	sidecarTeamRefusal
	Saved *sidecar.AclPolicySaveAnswer `json:"saved,omitempty"`
}

// Signs and saves a policy document, the person having confirmed its plan (the file's comment).
func (self *SidecarTeam) SavePolicy(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, refusal, err := sidecarTeamPolicyRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		answer := &sidecarTeamPolicySaveAnswer{}
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		if _, err := request.PlanDigest(); err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal(err.Error()))
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		// planned again for the members its emails are, which the app does not carry from the plan
		if request.Members == nil {
			if _, refusal := self.planPolicy(ctx, request); refusal != nil {
				return self.answer(answer, refusal)
			}
		}
		saved, err := self.core.savePolicy(ctx, request)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		answer.Saved = saved
		return self.answer(answer, nil)
	})
}
