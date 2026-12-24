//go:build !ios_extension && !js

// Erasing one file in the apps (§18.5's erase calls; §11.12's file and holders rows; STORE-4): SidecarEvs's preview of an
// erasure and the erasure, each a thin mapping onto the core's EvsRepo (its evs_file_erase.go), which removes the path
// and then destroys its content, by its keys in a group or admin inbox and by a drop of its history elsewhere. Erasures
// (sidecar_evs.go) lists what was erased, with the devices that may still hold a copy.
//
//	who      a repo admin, as for a drop, and only while no lock stands: this layer asks the drop gate of the newest
//	         verified state first (sidecarEvsDropGate, D-SDK-29), and the core checks again when it runs. Each is a
//	         person's act in the app's UI: no MCP tool reaches these calls (§16.6's refused list), and the page Worker
//	         has none
//	preview  FileErasePreview changes nothing and answers what the erasure destroys, the devices that would keep a copy
//	         until they next sync, the words to show beside them, and the preview id EraseFile names
//	confirm  EraseFile takes the path and the word the person typed, exactly as typed: the core refuses any path but the
//	         previewed one, and any word but SidecarFileErasePreview.ConfirmWord. The app asks for both and fills in
//	         neither
//	result   EraseFile answers the erasure as it stands: done, or what is left of it, which Erasures follows and erasing
//	         the same path again carries on
//
// The codes, beside sidecar_evs.go's:
//
//	EVS_ERASE_REFUSED      this device may not erase here, or another command erases this repo's content
//	EVS_ERASE_PATH         a path no file erasure takes: a directory, mail's, the search index's
//	EVS_ERASE_UNSUPPORTED  a history that cannot be destroyed: a git branch's, a repo outside format 2, versioning off
//	EVS_ERASE_CONFIRM      the typed path or word is not the preview's
//	EVS_ERASE_PREVIEW      no such preview on this device: preview again
//	EVS_ERASE_STALE        the file changed since the preview, and nothing was erased: preview again
//	EVS_ERASE_UNFINISHED   the file is removed and its older versions still stand: erase the same path again
//	EVS_ERASE_TOO_LARGE    more search documents than one erasure cuts
//	EVS_ERASED             the file is erased already
//
// Paths are the person's own and go only between the app and its core on this device: nothing here logs one (I-13).
// Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The erase calls' refusal codes (the file's comment). A format value: apps read them.
const (
	sidecarEvsCodeEraseRefused     = "EVS_ERASE_REFUSED"
	sidecarEvsCodeErasePath        = "EVS_ERASE_PATH"
	sidecarEvsCodeEraseUnsupported = "EVS_ERASE_UNSUPPORTED"
	sidecarEvsCodeEraseConfirm     = "EVS_ERASE_CONFIRM"
	sidecarEvsCodeErasePreview     = "EVS_ERASE_PREVIEW"
	sidecarEvsCodeEraseStale       = "EVS_ERASE_STALE"
	sidecarEvsCodeEraseUnfinished  = "EVS_ERASE_UNFINISHED"
	sidecarEvsCodeEraseTooLarge    = "EVS_ERASE_TOO_LARGE"
)

// The core's erase refusals and their codes, asked before a drop's, which some of them wrap, and in this order: an
// erasure that stopped after the removal says so whatever stopped it.
var sidecarEvsFileEraseCodes = []struct {
	err  error
	code string
}{
	{err: sidecar.ErrEvsFileEraseUnfinished, code: sidecarEvsCodeEraseUnfinished},
	{err: sidecar.ErrEvsFileEraseRefused, code: sidecarEvsCodeEraseRefused},
	{err: sidecar.ErrEvsFileErasePath, code: sidecarEvsCodeErasePath},
	{err: sidecar.ErrEvsFileEraseUnsupported, code: sidecarEvsCodeEraseUnsupported},
	{err: sidecar.ErrEvsFileEraseConfirm, code: sidecarEvsCodeEraseConfirm},
	{err: sidecar.ErrEvsFileErasePreviewMissing, code: sidecarEvsCodeErasePreview},
	{err: sidecar.ErrEvsFileEraseStale, code: sidecarEvsCodeEraseStale},
	{err: sidecar.ErrEvsFileEraseTooLarge, code: sidecarEvsCodeEraseTooLarge},
	{err: sidecar.ErrEvsFileErased, code: sidecarEvsCodeErased},
}

// The code of the core's erase refusal err is, "" for none.
func sidecarEvsFileEraseCodeOf(err error) string {
	for _, known := range sidecarEvsFileEraseCodes {
		if errors.Is(err, known.err) {
			return known.code
		}
	}
	return ""
}

// One FileErasePreview's terminal answer: what erasing the file destroys, and who would keep a copy. json in the C ABI
// and js.
type SidecarFileErasePreview struct {
	Ok bool `json:"ok"`
	// What EraseFile names.
	PreviewId *Id `json:"preview_id,omitempty"`
	// What the person types to confirm: the path, as asked, and the word.
	ConfirmPath string `json:"confirm_path,omitempty"`
	ConfirmWord string `json:"confirm_word,omitempty"`
	// The file is removed already: the erasure takes its kept versions.
	Removed bool `json:"removed,omitempty"`
	// The versions with content the erasure destroys.
	VersionCount int64 `json:"version_count,omitempty"`
	// Where the store deletes the versions a day after it stops serving them: the bytes it deletes then, and the bytes
	// that stay sealed and unserved until it compacts them. Both 0 where the file's keys are destroyed at once.
	FreedBytes  int64 `json:"freed_bytes,omitempty"`
	SealedBytes int64 `json:"sealed_bytes,omitempty"`
	// Each other device that reads the repo now, which keeps what it copied until it next syncs.
	Holders *SidecarErasureHolderList `json:"holders,omitempty"`
	// The words to show beside Holders: the copies no device reports.
	UnknownCopies string `json:"unknown_copies,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

// Answers a FileErasePreview once.
type SidecarFileErasePreviewCallback connect.ApiCallback[*SidecarFileErasePreview]

// One EraseFile's terminal answer. json in the C ABI and js.
type SidecarFileErased struct {
	Ok bool `json:"ok"`
	// The erasure as it stands: its id, state, next try and finish. Erasures follows it.
	Erasure *SidecarErasure `json:"erasure,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
}

// Answers an EraseFile once.
type SidecarFileErasedCallback connect.ApiCallback[*SidecarFileErased]

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) PreviewFileErase(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileErasePreviewArgs) (*sidecar.EvsFileErasePreview, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsFileErasePreview, error) {
		return repo.PreviewFileErase(ctx, args)
	})
}

// See sidecarEvsBackend.
func (self *sidecarEvsClientBackend) EraseFile(ctx context.Context, repoId sidecar.Id, args *sidecar.EvsFileEraseArgs) (*sidecar.EvsFileErased, error) {
	return sidecarEvsWithFirstKey(ctx, self.evs(), repoId, func(repo *sidecar.EvsRepo) (*sidecar.EvsFileErased, error) {
		return repo.EraseFile(ctx, args)
	})
}

// The drop gate's refusal of an erasure, as the erase calls name it.
func (self *SidecarEvs) mayEraseFile(repoId sidecar.Id) error {
	if err := self.backend.MayDrop(repoId, sidecarEvsDropActDrop); err != nil {
		return fmt.Errorf("%w: %w", sidecar.ErrEvsFileEraseRefused, err)
	}
	return nil
}

// What erasing path on repoId's main ref would destroy, changing nothing (§18.5, §11.12's file row): the versions, the
// devices that keep a copy until they next sync, and the preview id EraseFile names. A repo admin's act, refused
// EVS_ERASE_REFUSED before anything is sent otherwise. A removed file is named by its path too.
func (self *SidecarEvs) FileErasePreview(repoId *Id, path string, callback SidecarFileErasePreviewCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarFileErasePreview {
			refuse := func(err error) *SidecarFileErasePreview {
				return &SidecarFileErasePreview{Code: sidecarEvsCodeOf(err), Message: sidecarEvsMessageOf(err)}
			}
			ctx, err := self.callCtx()
			if err != nil {
				return refuse(err)
			}
			coreRepoId, err := sidecarEvsRepoIdOf(repoId)
			if err != nil {
				return refuse(err)
			}
			if err := self.mayEraseFile(coreRepoId); err != nil {
				return refuse(err)
			}
			preview, err := self.backend.PreviewFileErase(ctx, coreRepoId, &sidecar.EvsFileErasePreviewArgs{Path: path})
			if err != nil {
				return refuse(err)
			}
			return &SidecarFileErasePreview{
				Ok:            true,
				PreviewId:     newId([16]byte(preview.PreviewId)),
				ConfirmPath:   preview.Path,
				ConfirmWord:   sidecar.EvsFileEraseConfirmWord,
				Removed:       preview.Removed,
				VersionCount:  int64(preview.VersionCount),
				FreedBytes:    sidecarDropInt64Of(preview.FreedBytes),
				SealedBytes:   sidecarDropInt64Of(preview.SealedBytes),
				Holders:       sidecarErasureHoldersOf(preview.Holders),
				UnknownCopies: sidecar.SidecarErasureUnknownCopies,
			}
		}, connect.ApiCallback[*SidecarFileErasePreview](callback))
	})
}

// Erases the previewed file for good (§18.5, §11.12's file row). confirmPath and confirmWord are what the person typed,
// exactly as typed: anything but the preview's answers EVS_ERASE_CONFIRM with nothing changed, and a file written since
// the preview EVS_ERASE_STALE. EVS_ERASE_UNFINISHED says the file is removed and its older versions still stand, which
// erasing the same path again finishes.
func (self *SidecarEvs) EraseFile(repoId *Id, previewId *Id, confirmPath string, confirmWord string, callback SidecarFileErasedCallback) {
	trace(func() {
		sidecarEvsAnswer(func() *SidecarFileErased {
			refuse := func(err error) *SidecarFileErased {
				return &SidecarFileErased{Code: sidecarEvsCodeOf(err), Message: sidecarEvsMessageOf(err)}
			}
			ctx, err := self.callCtx()
			if err != nil {
				return refuse(err)
			}
			coreRepoId, err := sidecarEvsRepoIdOf(repoId)
			if err != nil {
				return refuse(err)
			}
			if previewId == nil {
				return refuse(sidecar.ErrEvsFileErasePreviewMissing)
			}
			if err := self.mayEraseFile(coreRepoId); err != nil {
				return refuse(err)
			}
			erased, err := self.backend.EraseFile(ctx, coreRepoId, &sidecar.EvsFileEraseArgs{
				PreviewId: sidecar.Id(previewId.id), ConfirmPath: confirmPath, ConfirmWord: confirmWord,
			})
			if err != nil {
				return refuse(err)
			}
			return &SidecarFileErased{Ok: true, Erasure: sidecarErasureOf(&sidecar.SidecarErasure{
				ErasureId: erased.ErasureId, State: erased.State, NextTry: erased.NextTry, Finish: erased.Finish,
			})}
		}, connect.ApiCallback[*SidecarFileErased](callback))
	})
}
