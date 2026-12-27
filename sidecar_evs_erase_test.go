//go:build !ios_extension && !js

// SidecarEvs's erase calls (sidecar_evs_erase.go; §18.5; §11.12's file and holders rows; STORE-4), on a fake core: the
// preview's fields, the devices that keep a copy and the words beside them; what the person typed reaching the core as
// typed; the drop gate asked, as a drop is, before the core hears of either call; and each refusal's code.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The fake's erase half, under testSidecarEvsBackend's stateLock: what it answers, and what it was asked.
type testEvsEraseFake struct {
	preview     *sidecar.EvsFileErasePreview
	erased      *sidecar.EvsFileErased
	previewArgs []*sidecar.EvsFileErasePreviewArgs
	eraseArgs   []*sidecar.EvsFileEraseArgs
}

func (self *testSidecarEvsBackend) PreviewFileErase(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileErasePreviewArgs) (*sidecar.EvsFileErasePreview, error) {
	if err := self.runHook(ctx, "erase_preview"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.erase.previewArgs = append(self.erase.previewArgs, args)
	return self.erase.preview, nil
}

func (self *testSidecarEvsBackend) EraseFile(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileEraseArgs) (*sidecar.EvsFileErased, error) {
	if err := self.runHook(ctx, "erase"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.erase.eraseArgs = append(self.erase.eraseArgs, args)
	return self.erase.erased, nil
}

func TestSidecarEvsErasesTheFileThePersonTyped(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	previewId, erasureId := sidecar.Id{0x31}, sidecar.Id{0x32}
	backend.erase.preview = &sidecar.EvsFileErasePreview{
		PreviewId: previewId, Path: "notes/plan.md", Route: sidecar.EvsFileEraseHistory, VersionCount: 3, FreedBytes: 4096, SealedBytes: 64,
		Holders: []*sidecar.SidecarErasureHolder{{SidecarId: sidecar.Id{0x33}, LastSync: time.UnixMilli(1_800_000_000_000)}},
	}
	backend.erase.erased = &sidecar.EvsFileErased{
		ErasureId: erasureId, Route: sidecar.EvsFileEraseHistory, State: sidecar.SidecarErasureRewriting, Finish: time.UnixMilli(1_800_003_600_000),
	}
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(31)
	previewed := newTestEvsCallback[*SidecarFileErasePreview]()
	evs.FileErasePreview(repoId, "notes/plan.md", previewed)
	preview, err := previewed.await(t)
	if err != nil || !preview.Ok || preview.PreviewId.String() != newId([16]byte(previewId)).String() || preview.ConfirmPath != "notes/plan.md" ||
		preview.ConfirmWord != "erase" || preview.Removed || preview.VersionCount != 3 || preview.FreedBytes != 4096 || preview.SealedBytes != 64 {
		t.Fatalf("%v %+v", err, preview)
	}
	if preview.Holders.Len() != 1 || preview.Holders.Get(0).LastSyncMillis != 1_800_000_000_000 || preview.UnknownCopies != sidecar.SidecarErasureUnknownCopies {
		t.Fatalf("the preview's holders %+v", preview.Holders)
	}
	erased := newTestEvsCallback[*SidecarFileErased]()
	evs.EraseFile(repoId, preview.PreviewId, " notes/plan.md", "Erase", erased)
	result, err := erased.await(t)
	if err != nil || !result.Ok || result.Erasure.ErasureId.String() != newId([16]byte(erasureId)).String() ||
		result.Erasure.State != "rewriting" || result.Erasure.FinishMillis != 1_800_003_600_000 {
		t.Fatalf("%v %+v", err, result)
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if len(backend.erase.previewArgs) != 1 || backend.erase.previewArgs[0].Path != "notes/plan.md" || backend.erase.previewArgs[0].RefName != nil {
		t.Fatalf("the core's previews %+v", backend.erase.previewArgs)
	}
	// as typed: nothing here trims or corrects what the core judges
	if len(backend.erase.eraseArgs) != 1 || *backend.erase.eraseArgs[0] != (sidecar.EvsFileEraseArgs{PreviewId: previewId, ConfirmPath: " notes/plan.md", ConfirmWord: "Erase"}) {
		t.Fatalf("the core's erasures %+v", backend.erase.eraseArgs)
	}
}

func TestSidecarEvsEraseAsksTheDropGateFirst(t *testing.T) {
	backend := newTestSidecarEvsBackend()
	backend.drop.mayDrop = fmt.Errorf("%w: only a repo admin drops history", sidecar.ErrEvsDropRefused)
	evs := newTestSidecarEvs(t, backend, nil)
	repoId := testEvsRepoId(32)
	previewed := newTestEvsCallback[*SidecarFileErasePreview]()
	evs.FileErasePreview(repoId, "notes/plan.md", previewed)
	if result, _ := previewed.await(t); result.Ok || result.Code != "EVS_ERASE_REFUSED" || result.PreviewId != nil {
		t.Errorf("the preview %+v", result)
	}
	erased := newTestEvsCallback[*SidecarFileErased]()
	evs.EraseFile(repoId, NewId(), "notes/plan.md", "erase", erased)
	if result, _ := erased.await(t); result.Ok || result.Code != "EVS_ERASE_REFUSED" || result.Erasure != nil {
		t.Errorf("the erasure %+v", result)
	}
	unnamed := newTestEvsCallback[*SidecarFileErased]()
	evs.EraseFile(repoId, nil, "notes/plan.md", "erase", unnamed)
	if result, _ := unnamed.await(t); result.Ok || result.Code != "EVS_ERASE_PREVIEW" {
		t.Errorf("an erasure that names no preview %+v", result)
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if !slices.Equal(backend.drop.acts, []sidecarEvsDropAct{sidecarEvsDropActDrop, sidecarEvsDropActDrop}) || len(backend.erase.previewArgs)+len(backend.erase.eraseArgs) != 0 {
		t.Errorf("the gate was asked %v, and the core %d previews and %d erasures", backend.drop.acts, len(backend.erase.previewArgs), len(backend.erase.eraseArgs))
	}
}

func TestSidecarEvsEraseCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{err: fmt.Errorf("%w: %w", sidecar.ErrEvsFileEraseRefused, sidecar.ErrEvsDropRefused), code: "EVS_ERASE_REFUSED"},
		{err: fmt.Errorf("%w: %w", sidecar.ErrEvsFileErasePath, sidecar.ErrEvsDropPath), code: "EVS_ERASE_PATH"},
		{err: sidecar.ErrEvsFileEraseUnsupported, code: "EVS_ERASE_UNSUPPORTED"},
		{err: sidecar.ErrEvsFileEraseConfirm, code: "EVS_ERASE_CONFIRM"},
		{err: sidecar.ErrEvsFileErasePreviewMissing, code: "EVS_ERASE_PREVIEW"},
		{err: sidecar.ErrEvsFileEraseStale, code: "EVS_ERASE_STALE"},
		{err: fmt.Errorf("%w: %w", sidecar.ErrEvsFileEraseUnfinished, sidecar.ErrEvsFileEraseStale), code: "EVS_ERASE_UNFINISHED"},
		{err: sidecar.ErrEvsFileEraseTooLarge, code: "EVS_ERASE_TOO_LARGE"},
		{err: sidecar.ErrEvsFileErased, code: "EVS_ERASED"},
		{err: sidecar.ErrEvsPathAbsent, code: "EVS_NOT_FOUND"},
		{err: sidecar.ErrEvsDropRefused, code: "EVS_DROP_REFUSED"},
		{err: errors.New("anything else"), code: ""},
	} {
		if code := sidecarEvsCodeOf(c.err); code != c.code {
			t.Errorf("%v: %q, want %q", c.err, code, c.code)
		}
	}
}
