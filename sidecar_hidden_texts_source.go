//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_hidden_texts_source.go -- what every build shares of reading and answering what removed devices erased: the
// calls to a core in this process.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func sidecarHiddenTextsCoreList(ctx context.Context, core *sidecar.Sidecar, entryIds []sidecar.Id) (*sidecar.RecordHiddenList, error) {
	record, err := core.Record()
	if err != nil {
		return nil, err
	}
	return record.HiddenTexts(ctx, nil, entryIds)
}

// The person pressed "Show them again" in the app for what device counts.
func sidecarHiddenTextsCoreShow(ctx context.Context, core *sidecar.Sidecar, logId sidecar.Id, device *sidecar.RecordHiddenDevice) (*sidecar.RecordShownAgain, error) {
	record, err := core.Record()
	if err != nil {
		return nil, err
	}
	return record.ShowAgain(ctx, &sidecar.RecordShowAgainArgs{
		LogId: &logId, EraserSidecarId: device.EraserSidecarId, EntryIds: device.EntryIds, Review: device.Review, Confirmed: true,
	})
}
