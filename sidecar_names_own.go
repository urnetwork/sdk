//go:build !js && (!ios || macos) && !android && (!sdk_mobile_bind || macos || (darwin && !ios)) && !ios_extension && !sidecar_http

// What a Mac app's own Sidecar opens to others (the core's DESIGN.md, 13.10, and DESIGN-COMPUTE.md, 29.11): the public
// names that the person gave to ports of this Mac, and the links of the programs they shared. On Windows and Linux ur's
// daemon does both, in the app's process. On a Mac the sandbox keeps the app from a daemon, so its own Sidecar does, by
// the core's same checks and approvals.
//
//	opens    nothing by itself: a name after a person's yes to that very name, a link of a program that is shared
//	lasts    while the app runs. Both end with the Sidecar, as at a sign-out, and a name is not opened again at the
//	         next start
//	sandbox  the app listens on no port of the Mac for it: visitors come over the Sidecar's own connections, and the
//	         app dials the one port on this Mac that was approved. It needs no entitlement beside those the app has
//	ur       an ur on the same Mac is a device of its own, and one of the two serves a name (tls_names.go)

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/glog"

	"github.com/urnetwork/sidecar"
)

// Whether an app with a Sidecar of hostClass in it does what is in this file. here is the build's own answer
// (sidecarOpensToOthersHere): a Mac's app does, and no other.
func sidecarOpensToOthers(here bool, hostClass *sidecarHostClass) bool {
	return here && hostClass != nil && !hostClass.foregroundOnly
}

// Lets args' component publish names of this computer's ports.
func publishSidecarNames(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass, args *sidecar.TlsComponentArgs) {
	if sidecarOpensToOthers(sidecarOpensToOthersHere, hostClass) {
		giveSidecarNames(ctx, local, args)
	}
}

func giveSidecarNames(ctx context.Context, local *sidecar.Sidecar, args *sidecar.TlsComponentArgs) {
	args.Publish = local.AppTlsPublishArgs(ctx, func(refusal sidecar.TlsProbeRefusal) {
		glog.Infof("[sidecar]a port gets no public name: %s", refusal)
	})
	addSidecarOwnDomains(local, args.Publish)
	// ends with the Sidecar
	local.RegisterEffectLookup(sidecar.SidecarActionPublish, args.Publish.Grants.Lookup)
}

// Once the core follows the network's config, which says what may be shared. Only the first of several calls starts it.
func serveSidecarShares(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass) {
	if sidecarOpensToOthers(sidecarOpensToOthersHere, hostClass) && !local.ServesProgramShares() {
		if _, err := local.ServeProgramShares(ctx); err != nil && !local.ServesProgramShares() {
			glog.Infof("[sidecar]this computer doesn't answer for shared programs: %s", err)
		}
	}
}

// Whether core gives names to ports of this computer, without ur.
func sidecarNamesOwnPorts(owner *Sidecar, core *sidecar.Sidecar) bool {
	return core != nil && sidecarOpensToOthers(sidecarOpensToOthersHere, owner.hostClass)
}

func newSidecarPublishNameOwn(core *sidecar.Sidecar) sidecarPublishNameSource {
	return &sidecarPublishNameOwn{core: core}
}

// This computer's, by the Sidecar that the app itself runs.
type sidecarPublishNameOwn struct {
	core *sidecar.Sidecar
}

func (self *sidecarPublishNameOwn) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	params, err := json.Marshal(paramsOf(""))
	if err != nil {
		return err
	}
	if method == sidecar.TlsMethodNamePublish {
		// the person's own press, as the daemon marks the same call of its table: this computer's unlock may approve it
		ctx = sidecar.WithPersonStart(ctx, sidecar.SidecarActionPublish)
	}
	reply, err := self.core.AnswerTlsNames(ctx, method, params)
	if err != nil {
		return err
	}
	content, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	if json.Unmarshal(content, answer) != nil {
		return errSidecarPublishNameAnswer
	}
	return nil
}

func (self *sidecarPublishNameOwn) again() {
}

func (self *sidecarPublishNameOwn) follow() Sub {
	return newSub(func() {})
}

func (self *sidecarPublishNameOwn) deviceName(ctx context.Context) string {
	return ""
}
