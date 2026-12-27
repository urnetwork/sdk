//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_tls_sign_in_there.go -- the sign-in of a public name that another device of the person's own publishes, a
// cloud computer above all, which has no screen. It is changed there, over the link that manages the person's own
// harness on that device (sidecar_harness_views.go), and by nobody but the person: the device files its own request for
// the change under its own rules, the person approves it as any other, and the same call made again carries it on. So a
// name is never opened wider from here than on the device itself.
//
// One link carries one call: opened when the person saves, and let go of with the answer.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

const sidecarTlsSignInReachesOthers = true

// How long a link that is done with may take to end.
const sidecarTlsSignInThereEndTimeout = 5 * time.Second

func sidecarTlsSignInThereOf(owner *Sidecar) func(member sidecarViewMember, publisherId sidecar.Id) sidecarTlsSignInThereDevice {
	if owner == nil {
		return nil
	}
	return func(member sidecarViewMember, publisherId sidecar.Id) sidecarTlsSignInThereDevice {
		return &sidecarTlsSignInThere{publisherId: publisherId, callerOf: func() (*sidecarHarnessCaller, error) {
			return owner.harnessCaller(member)
		}}
	}
}

// See the file header. Safe for concurrent use.
type sidecarTlsSignInThere struct {
	publisherId sidecar.Id
	callerOf    func() (*sidecarHarnessCaller, error)
}

// The harness of the publisher, by the name of a cloud computer or the id of a device.
func (self *sidecarTlsSignInThere) harness(ctx context.Context, caller *sidecarHarnessCaller) string {
	// a device where they can't be read: one that is a cloud computer then doesn't answer
	enclaves, _ := caller.enclaves(ctx)
	index := slices.IndexFunc(enclaves, func(enclave *sidecar.EnclaveSummary) bool {
		return enclave != nil && enclave.SidecarId != nil && *enclave.SidecarId == self.publisherId
	})
	if 0 <= index {
		return SidecarHarnessEnclave + ":" + enclaves[index].Name
	}
	return SidecarHarnessDevice + ":" + self.publisherId.String()
}

// See sidecarTlsSignInThereDevice: a device's harness is opened with the person's permission by an app, and with none
// by a browser.
func (self *sidecarTlsSignInThere) asksPerson(ctx context.Context) bool {
	caller, err := self.callerOf()
	return err != nil || caller.isJoin(self.harness(ctx, caller))
}

// Asks the publisher once. A change whose answer is lost is made again by the same call, and finds what came of it.
func (self *sidecarTlsSignInThere) ask(ctx context.Context, method string, params any, answer any) error {
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	caller, err := self.callerOf()
	if err != nil {
		return &sidecarTlsSignInThereError{id: SidecarThreadLinkNotAnswering, cause: err}
	}
	harness := self.harness(ctx, caller)
	life, stop := context.WithCancel(ctx)
	defer stop()
	view := &sidecarManagedHarness{name: harness, life: life, stop: stop, member: caller.member}
	reply, err := caller.open(ctx, view, "manage", nil)
	if err != nil {
		return sidecarTlsSignInThereFailed(ctx, caller, harness, err)
	}
	view.handle = reply.View
	defer func() {
		endCtx, cancel := context.WithTimeout(caller.ctx, sidecarTlsSignInThereEndTimeout)
		defer cancel()
		caller.call(endCtx, view, "unmanage", nil)
	}()
	reply, err = caller.call(ctx, view, sidecar.HarnessRemoteNames, &sidecar.HarnessNamesCall{Method: method, Params: content})
	switch {
	case err != nil:
		return sidecarTlsSignInThereFailed(ctx, caller, harness, err)
	case reply == nil || reply.Names == nil:
		return errSidecarTlsSignInAnswer
	}
	switch reply.Names.Refusal {
	case "":
	case sidecar.HarnessNamesRefusalNone, sidecar.HarnessNamesRefusalAbsent:
		return sidecar.ErrTlsPublishAbsent
	case sidecar.HarnessNamesRefusalRefused:
		return sidecar.ErrTlsRefileRefused
	case sidecar.HarnessNamesRefusalInvalid:
		return sidecar.ErrTlsPublishInvalid
	default:
		return sidecar.ErrTlsPublishUnavailable
	}
	if answer == nil {
		return nil
	}
	if err := json.Unmarshal(reply.Names.Answer, answer); err != nil {
		return errSidecarTlsSignInAnswer
	}
	return nil
}

func sidecarTlsSignInThereFailed(ctx context.Context, caller *sidecarHarnessCaller, harness string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if sidecarHarnessErrorIs(err, sidecar.ErrHarnessNamesOutdated) {
		return &sidecarTlsSignInThereError{id: SidecarThreadLinkOlder, cause: err}
	}
	id := caller.threadLinkErrorId(ctx, harness, "", "", err)
	var refused *sidecarReadError
	if id == SidecarThreadLinkSessionEnded || errors.As(err, &refused) && refused.id == "" {
		id = SidecarThreadLinkNotAnswering
	}
	return &sidecarTlsSignInThereError{id: id, cause: err}
}

// See sidecarTlsSignInPublisher.
func (self *sidecarTlsSignInThere) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	state := &sidecar.TlsSignInState{}
	if err := self.ask(ctx, sidecarControlMethodTlsSignInState, &sidecarControlTlsSignInStateParams{Network: network}, state); err != nil {
		return nil, err
	}
	return state, nil
}

// See sidecarTlsSignInPublisher.
func (self *sidecarTlsSignInThere) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	reply := &sidecarControlTlsSetSignInReply{}
	params := &sidecarControlTlsSetSignInParams{Network: network, Name: endpoint.Name, Audience: audience, VisitorPays: visitorPays, OpenRoutes: openRoutes}
	if err := self.ask(ctx, sidecarControlMethodTlsSetSignIn, params, reply); err != nil {
		return nil, err
	}
	return reply.refile()
}

// See sidecarTlsSignInPublisher.
func (self *sidecarTlsSignInThere) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	return self.ask(ctx, sidecarControlMethodTlsChargesEnded, &sidecarControlTlsChargesEndedParams{Network: network, Name: endpoint.Name, GrantId: grantId}, nil)
}
