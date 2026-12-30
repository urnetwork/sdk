//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_hidden_texts_source_native.go -- the record of the Sidecar in this process, or of the daemon this app is
// paired with.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as `ur record show-again` calls them.
const (
	sidecarControlMethodRecordHidden     = "record.hidden"
	sidecarControlMethodRecordHiddenShow = "record.hidden.show"
)

type sidecarControlRecordHiddenParams struct {
	Network string       `json:"network,omitempty"`
	Log     string       `json:"log,omitempty"`
	Entries []sidecar.Id `json:"entries,omitempty"`
	Device  *sidecar.Id  `json:"device,omitempty"`
	Review  string       `json:"review,omitempty"`
}

type sidecarHiddenTextsNativeSource struct {
	*sidecarRecordEraseNativeSource
}

func newSidecarHiddenTextsSource(owner *Sidecar, api *Api) sidecarHiddenTextsSource {
	return &sidecarHiddenTextsNativeSource{&sidecarRecordEraseNativeSource{sidecarViewMember: newSidecarViewMember(owner, api), owner: owner}}
}

// See sidecarHiddenTextsSource.
func (self *sidecarHiddenTextsNativeSource) hidden(ctx context.Context, entryIds []sidecar.Id) (*sidecarHiddenTexts, error) {
	list, err := sidecarRecordEraseCall(ctx, self.owner, func(core *sidecar.Sidecar) (*sidecar.RecordHiddenList, error) {
		return sidecarHiddenTextsCoreList(ctx, core, entryIds)
	}, sidecarControlMethodRecordHidden, false, func(network string) any {
		return &sidecarControlRecordHiddenParams{Network: network, Entries: entryIds}
	})
	if err != nil {
		return nil, err
	}
	return &sidecarHiddenTexts{list: list, deviceNames: sidecarDeviceNames(ctx, self.owner)}, nil
}

// See sidecarHiddenTextsSource.
func (self *sidecarHiddenTextsNativeSource) showAgain(ctx context.Context, logId sidecar.Id, device *sidecar.RecordHiddenDevice) (*sidecar.RecordShownAgain, error) {
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		return sidecarHiddenTextsCoreShow(ctx, core, logId, device)
	case remote != nil:
		shown := &sidecar.RecordShownAgain{}
		params := &sidecarControlRecordHiddenParams{
			Network: sidecarBackendNetwork(remote), Log: logId.String(), Entries: device.EntryIds, Device: &device.EraserSidecarId, Review: device.Review,
		}
		if err := sidecarConfigSaveApart(ctx, remote, sidecarControlMethodRecordHiddenShow, params, shown); err != nil {
			return nil, sidecarRemoteKnown(sidecarRemoteError(err), sidecar.ErrRecordShowAgainChanged, sidecar.ErrRecordShowAgainNothing,
				sidecar.ErrRecordShowAgainDevice, sidecar.ErrRecordShowAgainUnconfirmed)
		}
		return shown, nil
	}
	return nil, errSidecarViewNotBuilt()
}
