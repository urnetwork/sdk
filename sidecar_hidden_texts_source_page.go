//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_hidden_texts_source_page.go -- the record of the core in ur.io's page Worker. No reader takes this page's word
// on hidden texts (RECORD.md section 8), so the core answers that it can't show them, and refuses if it is asked to.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarHiddenTextsPageSource struct {
	*sidecarRecordErasePageSource
}

func newSidecarHiddenTextsSource(owner *Sidecar, api *Api) sidecarHiddenTextsSource {
	return &sidecarHiddenTextsPageSource{&sidecarRecordErasePageSource{sidecarViewMember: newSidecarViewMember(owner, api), owner: owner}}
}

// See sidecarHiddenTextsSource.
func (self *sidecarHiddenTextsPageSource) hidden(ctx context.Context, entryIds []sidecar.Id) (*sidecarHiddenTexts, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	list, err := sidecarHiddenTextsCoreList(ctx, page.core, entryIds)
	if err != nil {
		return nil, err
	}
	return &sidecarHiddenTexts{list: list, deviceNames: page.deviceNames(ctx)}, nil
}

// See sidecarHiddenTextsSource.
func (self *sidecarHiddenTextsPageSource) showAgain(ctx context.Context, logId sidecar.Id, device *sidecar.RecordHiddenDevice) (*sidecar.RecordShownAgain, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	return sidecarHiddenTextsCoreShow(ctx, page.core, logId, device)
}
