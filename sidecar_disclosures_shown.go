//go:build !ios_extension && (!js || sidecar_page)

// Confirmed acts on the exact disclosure text the app showed (AN-43, DESIGN-COMPUTE §2.8 and §15.3).

package sdk

import (
	"context"
	"errors"
	"math"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodDisclosureAckShown  = "compute.disclosure.ack_shown"
	sidecarControlMethodDisclosureOpenShown = "compute.disclosure.open_shown"
)

// AckDisclosureShown records the person's acknowledgment of the current text after the app shows it in full.
// Pass the version, revision and locale of that disclosure from Disclosures. An older text returns disclosure_changed.
func (self *Sidecar) AckDisclosureShown(id string, version, revision int64, locale string) error {
	return self.ackDisclosureShown(sidecarDisclosuresCtx(self.computeArgs()), id, version, revision, locale)
}

// The same as a part of an act that ends with ctx, and that asks for what the acknowledgment takes where ctx says.
func (self *Sidecar) ackDisclosureShown(ctx context.Context, id string, version, revision int64, locale string) error {
	return self.actOnDisclosureShown(ctx, id, version, revision, locale, sidecarControlMethodDisclosureAckShown, (*sidecar.Sidecar).AckComputeDisclosureShown)
}

// OpenDisclosureShown clears the changed mark when the person opens the current text in full.
// Pass the version, revision and locale of that disclosure from Disclosures. An older text returns disclosure_changed.
func (self *Sidecar) OpenDisclosureShown(id string, version, revision int64, locale string) error {
	return self.actOnDisclosureShown(sidecarDisclosuresCtx(self.computeArgs()), id, version, revision, locale, sidecarControlMethodDisclosureOpenShown, (*sidecar.Sidecar).OpenedComputeDisclosureShown)
}

func (self *Sidecar) actOnDisclosureShown(ctx context.Context, id string, version, revision int64, locale, method string,
	local func(*sidecar.Sidecar, context.Context, sidecar.ComputeDisclosureShown, sidecar.SidecarActOrigin) error) error {
	return traceWithError(func() error {
		if id == "" || version <= 0 || version > math.MaxUint32 || revision < 0 || revision > math.MaxUint32 || locale == "" {
			return sidecar.ErrDisclosureChanged
		}
		args := self.computeArgs()
		shown := sidecar.ComputeDisclosureShown{Id: id, Version: uint32(version), Revision: uint32(revision), Locale: locale}
		switch {
		case args.local != nil:
			if err := local(args.local, ctx, shown, sidecar.SidecarActConfirmed); err != nil {
				return err
			}
		case args.remote != nil:
			params := &sidecarControlDisclosureNetworkActParams{
				Network: sidecarSupportNetwork(args.remote), Id: shown.Id, Version: shown.Version, Revision: shown.Revision, Locale: shown.Locale,
			}
			reply := &sidecarControlDisclosureActReply{}
			if err := args.remote.call(ctx, method, params, true, reply); err != nil {
				return err
			}
			if err := sidecarDisclosureRefusal(reply); err != nil {
				return err
			}
			if reply.Id != shown.Id || reply.Version != shown.Version {
				return errors.New("disclosures: the daemon did not confirm the shown text's act")
			}
		default:
			return errSidecarDisclosuresNoCore
		}
		self.disclosureMemoryOf().changed()
		return nil
	})
}
