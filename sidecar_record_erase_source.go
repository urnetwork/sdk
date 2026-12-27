//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_record_erase_source.go -- what every build shares of reading and erasing the record: the calls to a core in
// this process, and what the screen says of a failure.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

var errSidecarRecordEraseUnread = errors.New("the record gave no plan of the erasure")

// The core's refusals that the screen tells apart, with their ids.
var sidecarRecordEraseRefusals = []struct {
	err error
	id  string
}{
	{sidecar.ErrRecordEraseNotAdmin, SidecarRecordEraseErrorNotAdmin},
	{sidecar.ErrRecordEraseUnconfirmed, SidecarRecordEraseErrorNotConfirmed},
	{sidecar.ErrRecordEraseLogClass, SidecarRecordEraseErrorForever},
	{sidecar.ErrRecordEraseTooLarge, SidecarRecordEraseErrorTooLarge},
	{sidecar.ErrRecordEraseIndexUnavailable, SidecarRecordEraseErrorIndex},
}

// A SidecarRecordEraseError* value, or the id of a vault or a storage that can't be used now.
func sidecarRecordEraseErrorId(err error) string {
	if waiting := sidecarVaultWaiting(err); waiting != "" {
		return waiting
	}
	for _, refusal := range sidecarRecordEraseRefusals {
		if errors.Is(err, refusal.err) {
			return refusal.id
		}
	}
	if sidecarIsOffline(err) {
		return SidecarRecordEraseErrorOffline
	}
	return SidecarRecordEraseErrorFailed
}

func sidecarRecordEraseCoreSizes(ctx context.Context, core *sidecar.Sidecar) (*sidecar.SessionSizes, error) {
	storage, err := core.SessionStorage()
	if err != nil {
		return nil, err
	}
	return storage.Sizes(ctx, &sidecar.SessionSizesFilter{})
}

func sidecarRecordEraseCorePlan(ctx context.Context, core *sidecar.Sidecar, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPrunePlan, error) {
	record, err := core.Record()
	if err != nil {
		return nil, err
	}
	return record.SessionPrunePlan(ctx, spec, false)
}

// The person said yes to spec's entries in the app.
func sidecarRecordEraseCoreErase(ctx context.Context, core *sidecar.Sidecar, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error) {
	record, err := core.Record()
	if err != nil {
		return nil, err
	}
	return record.SessionPrune(ctx, spec, true, false)
}
