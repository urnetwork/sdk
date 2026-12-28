//go:build !sidecar_page

package sdk

// The home screen widgets' unpaid data provided line (maintainers' issues
// android#338 and apple#222): the data SN25 counted for the network in the
// newest settled epoch but did not pay, because a device had no payout wallet,
// the figure the provider screens show as "Unpaid data provided"
// (ProviderStatusNetworkProvided, ProviderStatusViewController.GetUnpaidByteCount).
//
// A widget cannot hold the provider status controller: the controller polls
// once a minute for an open screen, and the apple widget snapshot is written
// in the packet tunnel, whose sdk slice (ios_extension) leaves the view
// controllers out. So each app's widget snapshot writer reads GET
// /network/provider-status itself (Api.GetProviderStatus) on the balance's
// slow cadence, hands the answer here, and stores the line in its widget
// snapshot. This file is untagged so the packet tunnel's slice has it too.

// What a widget shows of the newest settled SN25 epoch. Data, never an
// amount. Plain int64 fields so gobind binds them (build/cmd/mobileexports
// type_alias_test.go).
type WidgetUnpaidDataProvided struct {
	// the settled epoch the figure is for
	Epoch int64
	// the network's data in the epoch, over all its devices, that SN25 did
	// not pay; always positive
	UnpaidByteCount int64
}

// The line for a provider status answer, nil for no line: without an answer,
// from a server that predates the figures, before the server has read a
// settled epoch, and while nothing in the epoch went unpaid. The provider
// screens show a zero too; a widget has room only for what there is to tell
// about, so the widgets of a network whose devices all have a payout wallet,
// or that provided nothing, stay as they are. A truncated total (the network
// has more devices than it covers) is at least the data unpaid, and shows.
func WidgetUnpaidDataProvidedForProviderStatus(result *GetProviderStatusResult) *WidgetUnpaidDataProvided {
	if result == nil || result.Provided == nil {
		return nil
	}
	provided := result.Provided
	if provided.Epoch <= 0 || provided.UnpaidByteCount <= 0 {
		return nil
	}
	return &WidgetUnpaidDataProvided{
		Epoch:           provided.Epoch,
		UnpaidByteCount: provided.UnpaidByteCount,
	}
}
