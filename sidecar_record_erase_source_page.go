//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_record_erase_source_page.go -- the record of the core in ur.io's page Worker, while this page is admitted as
// its member's and may read their record.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarRecordErasePageSource struct {
	sidecarViewMember
	owner *Sidecar
}

func newSidecarRecordEraseSource(owner *Sidecar, api *Api) sidecarRecordEraseSource {
	return &sidecarRecordErasePageSource{sidecarViewMember: newSidecarViewMember(owner, api), owner: owner}
}

// The page's harness, through which the member is known. Nothing of the record is read or erased without it.
func (self *sidecarRecordErasePageSource) harness() (*sidecarSessionsPageHarness, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	state, own := page.admission()
	if own == nil {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	auth, sidecarId := sidecar.NewRecordAuthView(state), page.core.Identity().SidecarId
	if vault, ok := auth.Vault(own.MemberId); !ok || !auth.Consented(vault, sidecarId) || !auth.Reads(vault, sidecarId) {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return &sidecarSessionsPageHarness{sidecarPageHarness: page}, nil
}

func (self *sidecarRecordErasePageSource) sessions(ctx context.Context) (*sidecarRecordEraseRuns, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	sizes, err := page.runs(ctx)
	if err != nil {
		return nil, err
	}
	return &sidecarRecordEraseRuns{sizes: sizes, deviceNames: page.deviceNames(ctx)}, nil
}

func (self *sidecarRecordErasePageSource) search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	return page.search(ctx, query)
}

func (self *sidecarRecordErasePageSource) plan(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPrunePlan, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	return sidecarRecordEraseCorePlan(ctx, page.core, spec)
}

func (self *sidecarRecordErasePageSource) erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error) {
	page, err := self.harness()
	if err != nil {
		return nil, err
	}
	return sidecarRecordEraseCoreErase(ctx, page.core, spec)
}
