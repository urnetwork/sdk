//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_disclosures_view_source_js.go -- Disclosures on ur.io, over the core of the page's Worker. The person
// acknowledges their own here, each act by the exact text that was shown, but for the one of automatic approvals: that
// would turn them on, which no browser does. The network's are shown to an Owner or Admin, and are given on another
// device of theirs: this one writes no config.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarDisclosuresViewSource.
type sidecarDisclosuresPageSource struct {
	owner *Sidecar
}

// Opens Disclosures for the member signed in to api, with the texts in locale, the page's language. It shows nothing
// once they are not.
func (self *Sidecar) OpenDisclosuresViewController(api *Api, locale string) *SidecarDisclosuresViewController {
	self.SetDisclosureLocale(locale)
	return newSidecarDisclosuresViewController(self.ctx, newSidecarViewMember(self, api), &sidecarDisclosuresPageSource{owner: self},
		defaultSidecarViewSettings(), defaultSidecarListSettings())
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresPageSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddDisclosuresListener(sidecarDisclosuresHears(changed)).Close)
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresPageSource) read(ctx context.Context, groupId string) (*sidecarDisclosureRead, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	locale := self.owner.disclosureMemoryOf().localeNow()
	names := map[sidecar.Id]string{}
	var list *sidecar.ComputeDisclosureList
	var err error
	if groupId == SidecarDisclosureGroupPerson {
		list, err = core.ComputeDisclosures(ctx, locale)
	} else {
		list, err = core.NetworkDisclosureList(ctx, locale)
		if errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
			return nil, &sidecarReadError{state: SidecarReadNotAllowed}
		}
		// without the devices there are no names
		devices, _ := core.Devices()
		for _, device := range devices {
			names[device.SidecarId] = sidecarShownText(device.Name)
		}
	}
	if err != nil {
		return nil, err
	}
	listJson, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	read, err := sidecarDisclosureReadOf(string(listJson), groupId, names, nil)
	if err != nil {
		return nil, err
	}
	read.acknowledgeElsewhere(func(id string) bool {
		return groupId == SidecarDisclosureGroupPerson && sidecar.AcknowledgesDisclosureHere(id)
	})
	return read, nil
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresPageSource) opened(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	return self.owner.OpenDisclosureShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
}

// See sidecarDisclosuresViewSource. Only the person's own is asked of it: the network's cannot be acknowledged here.
func (self *sidecarDisclosuresPageSource) acknowledge(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	return sidecarDisclosureAckError(self.owner.AckDisclosureShown(text.Id, text.TextVersion, text.TextRevision, text.Locale))
}
