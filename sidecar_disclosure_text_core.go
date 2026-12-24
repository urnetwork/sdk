//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The core's view as a screen shows it.
func sidecarDisclosureTextOf(view *sidecar.ComputeDisclosureView) *SidecarDisclosureText {
	text := &SidecarDisclosureText{
		Id:           view.Id,
		TextVersion:  int64(view.Version),
		TextRevision: int64(view.Revision),
		Locale:       view.Locale,
		LabelText:    view.LabelText,
		Summary:      view.Summary,
		Exposed:      NewStringList(),
		Private:      NewStringList(),
		Asks:         view.Asks,
		AsksText:     view.AsksText,
		Acknowledged: view.Version != 0 && view.Acknowledged == view.Version,
		Covered:      view.Covered,
		Changed:      view.Changed,
	}
	text.Exposed.addAll(view.Exposed...)
	text.Private.addAll(view.Private...)
	return text
}

// The disclosure id of owner's policy, in the language SetDisclosureLocale set. A policy without it, or with an empty
// text, is a failed read: nothing the person could have read may be acknowledged.
func readSidecarDisclosureText(ctx context.Context, owner *Sidecar, id string) (*SidecarDisclosureText, error) {
	args := *owner.computeArgs()
	args.ctx = ctx
	list, err := sidecarDisclosureList(&args, owner.disclosureMemoryOf())
	if err != nil {
		return nil, err
	}
	for _, view := range list.Disclosures {
		if view != nil && view.Id == id && view.Version != 0 && view.Summary != "" {
			return sidecarDisclosureTextOf(view), nil
		}
	}
	return nil, &sidecarReadError{}
}

// The disclosures a review names, for the sources of the screens that show them.
type sidecarCoreDisclosures struct {
	owner *Sidecar
}

func (self *sidecarCoreDisclosures) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	texts := []*SidecarDisclosureText{}
	for _, id := range ids {
		if text, err := readSidecarDisclosureText(ctx, self.owner, id); err == nil {
			texts = append(texts, text)
		}
	}
	return texts
}

// Records the person's acceptance of the version of a disclosure they read, and
// of no other: the core records the version it last gave out.
func (self *sidecarCoreDisclosures) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	memory := self.owner.disclosureMemoryOf()
	if shown := memory.shown(disclosureId); shown == nil || int64(shown.version) != version {
		return errSidecarReview
	}
	args := *self.owner.computeArgs()
	args.ctx = ctx
	return ackSidecarDisclosure(&args, memory, disclosureId)
}
