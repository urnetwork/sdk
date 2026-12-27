//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_cloud_erase.go -- deletes a machine in the person's own cloud whole, on
// the local core or through the daemon, and says what the cloud kept.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

func sidecarCloudPartsOf(parts []sidecar.CloudStackPart) *SidecarCloudPartList {
	list := NewSidecarCloudPartList()
	for _, part := range parts {
		consoleUrl := part.Url
		if !strings.HasPrefix(consoleUrl, "https://") {
			consoleUrl = ""
		}
		list.Add(&SidecarCloudPart{KindId: part.Kind, Name: sidecarShownText(part.Name), StateId: part.State, Costs: part.Costs, ConsoleUrl: consoleUrl})
	}
	return list
}

// The delete's reply, as the daemon gives it.
type sidecarControlCloudDeleteReply struct {
	Done bool `json:"done"`
	sidecar.CloudErased
}

// Deletes the stack as the person confirmed it. The delete of a mail computer also
// takes back that it is the network's, which may ask for the person's key.
func (self *SidecarCloudSetup) erase(ctx context.Context, stackId sidecar.Id, withStore bool, removed bool) (*sidecar.CloudErased, error) {
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	if remote != nil {
		reply := &sidecarControlCloudDeleteReply{}
		params := &sidecarControlCloudDeleteParams{Network: sidecarSupportNetwork(remote), StackId: stackId, DeleteStore: withStore, Removed: removed}
		if err := sidecarCloudCall(self.ctx(), remote, self.settings.ActCallTimeout, sidecarControlMethodCloudDelete, params, true, reply); err != nil {
			return nil, err
		}
		return &reply.CloudErased, nil
	}
	// the delete goes on when the page that asked closes, and a question on that page ends with it
	actCtx := self.ctx()
	if view := ctx.Value(sidecarViewOpenKey{}); view != nil {
		actCtx = context.WithValue(actCtx, sidecarViewOpenKey{}, view)
	}
	if self.args != nil && self.args.presence != nil {
		actCtx = sidecar.WithEnclavePresence(actCtx, self.args.presence)
	}
	return wizard.Erase(actCtx, &sidecar.CloudDeleteArgs{CloudFactsArgs: sidecar.CloudFactsArgs{StackId: stackId}, DeleteStore: withStore, Removed: removed})
}

// The person's key was asked for and not given: nothing was deleted.
func sidecarCloudNotConfirmed(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrSidecarActPresence) ||
		errors.As(err, &refusal) && strings.Contains(refusal.Message, sidecar.ErrSidecarActPresence.Error())
}

// See sidecarCloudMachinesViewSource.
func (self *sidecarCloudCoreSource) erase(ctx context.Context, key string, withStore bool, removed bool) (*sidecarCloudErased, error) {
	setup, err := self.setup()
	if err != nil {
		return nil, err
	}
	stackId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, &sidecarCloudRefusal{id: sidecar.CloudCodeInvalid}
	}
	erased, err := sidecarCloudUntil(ctx, func() (*sidecar.CloudErased, error) { return setup.erase(ctx, stackId, withStore, removed) })
	if err != nil && sidecarCloudCodeOf(err) == "" && sidecarCloudNotConfirmed(err) {
		return nil, &sidecarCloudRefusal{id: SidecarSaveNotConfirmed}
	}
	if err != nil {
		return nil, sidecarCloudRefusalOf(err)
	}
	return &sidecarCloudErased{parts: sidecarCloudPartsOf(erased.Left).getAll(), indexerStands: erased.IndexerStands}, nil
}
