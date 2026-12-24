//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"io"

	"github.com/urnetwork/sidecar"
)

// Where one view's program file comes from, and where it goes.
type sidecarProgramFiles interface {
	// the core's review of the file at path
	review(ctx context.Context, path string) ([]byte, error)
	// writes what the review of reviewId said to path. A page gives none, and gets
	// the name of its file in the answer (written_file)
	export(reviewId string, path string) ([]byte, error)
	// the view closed
	close()
}

// A device's: paths, which its core or its daemon reads and writes. The app deletes
// its own.
type sidecarProgramDiskFiles struct {
	programs *SidecarPrograms
}

func (self *sidecarProgramDiskFiles) review(ctx context.Context, path string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.reviewImportWithCtx(ctx, path))
}

func (self *sidecarProgramDiskFiles) export(reviewId string, path string) ([]byte, error) {
	if path == "" {
		return nil, errSidecarProgramsRequest
	}
	return sidecarProgramsAnswer(self.programs.Export(reviewId, path))
}

func (self *sidecarProgramDiskFiles) close() {}

// A page's, which has no disk: the files that pass between it and its Worker
// (sidecar_page_files.go), of the core in that Worker.
type sidecarProgramPageFiles struct {
	// the owner's lifetime: a write outlives the screen
	ctx context.Context
	// the core's reviews of a program's file, nil for a page that has no core
	core  *sidecar.ProgramPageHostArgs
	files *sidecarPageViewFiles
}

func (self *sidecarProgramPageFiles) review(ctx context.Context, path string) ([]byte, error) {
	return sidecarProgramsAnswer(traceWithReturnError(func() (string, error) {
		if self.core == nil {
			return "", errSidecarProgramsNoCore
		}
		importer, err := self.core.Import()
		if err != nil {
			return "", err
		}
		input, err := self.files.read(path)
		if err != nil {
			return "", err
		}
		return sidecarProgramsJson(importer.Review(ctx, input, true))
	}))
}

type sidecarProgramPageExport struct {
	*sidecar.ProgramExportResult
	WrittenFile string `json:"written_file"`
}

func (self *sidecarProgramPageFiles) export(reviewId string, path string) ([]byte, error) {
	return sidecarProgramsAnswer(traceWithReturnError(func() (string, error) {
		// the Worker names the file
		if reviewId == "" || path != "" {
			return "", errSidecarProgramsRequest
		}
		if self.core == nil {
			return "", errSidecarProgramsNoCore
		}
		exporter, err := self.core.Export()
		if err != nil {
			return "", err
		}
		written := &sidecarProgramPageExport{}
		written.WrittenFile, err = self.files.write(func(output io.Writer) (err error) {
			written.ProgramExportResult, err = exporter.Export(self.ctx, reviewId, output, true)
			return err
		})
		return sidecarProgramsJson(written, err)
	}))
}

func (self *sidecarProgramPageFiles) close() {
	self.files.close()
}
