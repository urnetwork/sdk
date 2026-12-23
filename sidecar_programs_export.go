//go:build !ios_extension && (!js || sidecar_page)

// A program's export for the apps (DESIGN-COMPUTE §29.7, §15.3; PROG-M13-08): T15's export sheet and its write, a pair as
// every program act's is (sidecar_programs.go). ReviewExport answers the sheet (sidecar.ProgramExportReview's JSON) with
// its review id, and Export writes exactly what that sheet showed to the path the app's save dialog gave, where no file
// stands, answering sidecar.ProgramExportResult's JSON. They run over the local core's ProgramExport in process or, on
// the remote backend, over ur daemon's program.export.review and program.export (the root's program_export_daemon.go).
// Both are the person's acts in the app's UI, sent confirmed as Stop and Favorite are. Only explicitly selected history, citations
// and binary parts belong in the review. An accepted proposal identifies one derived program. Errors keep their codes. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's export methods, as program_export_daemon.go names them; TestProgramsExportWireMatchesTheDaemon holds
// them to that source on the legs that build it.
const (
	sidecarControlMethodProgramExportReview = "program.export.review"
	sidecarControlMethodProgramExport       = "program.export"
)

// program.export.review's params, as the daemon reads them.
type sidecarControlProgramExportReviewParams struct {
	Network   string   `json:"network,omitempty"`
	Program   string   `json:"program"`
	History   bool     `json:"history,omitempty"`
	Proposal  string   `json:"proposal,omitempty"`
	Citations []string `json:"citations,omitempty"`
	Binary    []string `json:"binary,omitempty"`
}

// program.export's params, as the daemon reads them.
type sidecarControlProgramExportParams struct {
	Network string `json:"network,omitempty"`
	Review  string `json:"review"`
	Path    string `json:"path"`
}

// ReviewExport's options.
type sidecarProgramsExportOptions struct {
	// Full programs need a separate history choice. A derived program also needs its accepted proposal.
	History   bool     `json:"history,omitempty"`
	Proposal  string   `json:"proposal,omitempty"`
	Citations []string `json:"citations,omitempty"`
	Binary    []string `json:"binary,omitempty"`
}

// The local core's export reviews, or the remote backend to call; one of them.
func (self *SidecarPrograms) exportBackend() (*sidecar.ProgramExport, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		exporter, err := self.args.local.ProgramExport()
		return exporter, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarProgramsNoCore
}

// Reviews the program's export, options JSON (history, proposal, citations and binary, "" for none): the sheet with its review id, JSON
// (sidecar.ProgramExportReview). Nothing is written.
func (self *SidecarPrograms) ReviewExport(programId string, optionsJson string) (string, error) {
	return self.reviewExportWithCtx(self.ctx(), programId, optionsJson)
}

// ReviewExport, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) reviewExportWithCtx(ctx context.Context, programId string, optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		options := &sidecarProgramsExportOptions{}
		if !validProgramOptions(optionsJson, options) ||
			!validProgramHistory(options.History, options.Proposal, options.Citations, options.Binary) {
			return "", errSidecarProgramsRequest
		}
		exporter, remote, err := self.exportBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramExportReviewParams{Network: sidecarSupportNetwork(remote), Program: id.String(),
				History: options.History, Proposal: options.Proposal, Citations: options.Citations, Binary: options.Binary}
			if err := remote.call(ctx, sidecarControlMethodProgramExportReview, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(exporter.Review(ctx, &sidecar.ProgramExportArgs{ProgramId: id, History: options.History, Proposal: options.Proposal, Citations: options.Citations, Binary: options.Binary}, true))
	})
}

// Writes exactly what reviewId's sheet showed to path, an absolute path where no file stands: what was written, JSON
// (sidecar.ProgramExportResult). The review is spent, whatever the outcome.
func (self *SidecarPrograms) Export(reviewId string, path string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if reviewId == "" || path == "" {
			return "", errSidecarProgramsRequest
		}
		exporter, remote, err := self.exportBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramExportParams{Network: sidecarSupportNetwork(remote), Review: reviewId, Path: path}
			if err := remote.call(self.ctx(), sidecarControlMethodProgramExport, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(exporter.ExportFile(self.ctx(), reviewId, path, true))
	})
}
