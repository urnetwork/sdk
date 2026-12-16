//go:build !ios_extension && !js

// A program's import and trust for the apps (DESIGN-COMPUTE §29.9, §15.3; PROG-M13-10): T17's import sheet and its
// import, a pair as every program act's is (sidecar_programs.go), and Trust from T14's page. ReviewImport reads the
// .agentx file at the path the app's file picker or share sheet handed over through every reader check and answers
// the sheet (sidecar.ProgramImportReview's JSON) with its review id; Import writes that review's program, untrusted,
// under a new id, choicesJson ({"models": {agent: model}}) naming a model the sheet offers for each agent whose model
// it marks refused, and answers sidecar.ProgramImportResult's JSON; Trust trusts the program, its newest version, as
// the page showed it. They run over the local core's ProgramImport and ProgramList in process or, on the remote
// backend, over ur daemon's program.import.review, program.import and program.trust (the root's
// program_import_daemon.go). Each is the person's act in the app's UI, sent confirmed as Stop and Favorite are. Errors
// keep their codes: a spent or expired review is sidecar.ErrProgramImportReviewExpired, a choice the sheet does not
// take sidecar.ErrProgramImportModelChoice. Safe for concurrent use.

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's import and trust methods, as program_import_daemon.go names them; TestProgramsImportWireMatchesTheDaemon
// holds them to that source on the legs that build it.
const (
	sidecarControlMethodProgramImportReview = "program.import.review"
	sidecarControlMethodProgramImport       = "program.import"
	sidecarControlMethodProgramTrust        = "program.trust"
)

// program.import.review's params, as the daemon reads them.
type sidecarControlProgramImportReviewParams struct {
	Network string `json:"network,omitempty"`
	Path    string `json:"path"`
}

// program.import's params, as the daemon reads them.
type sidecarControlProgramImportParams struct {
	Network string            `json:"network,omitempty"`
	Review  string            `json:"review"`
	Models  map[string]string `json:"models,omitempty"`
}

// program.trust's params, as the daemon reads them.
type sidecarControlProgramTrustParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program"`
}

// The local core's import reviews, or the remote backend to call; one of them.
func (self *SidecarPrograms) importBackend() (*sidecar.ProgramImport, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		importer, err := self.args.local.ProgramImport()
		return importer, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarProgramsNoCore
}

// Reviews the .agentx file at path, an absolute path to a regular file, for import: the sheet with its review id, JSON
// (sidecar.ProgramImportReview). Nothing is written.
func (self *SidecarPrograms) ReviewImport(path string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if path == "" {
			return "", errSidecarProgramsRequest
		}
		importer, remote, err := self.importBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramImportReviewParams{Network: sidecarSupportNetwork(remote), Path: path}
			if err := remote.call(self.ctx(), sidecarControlMethodProgramImportReview, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(importer.ReviewFile(self.ctx(), path, true))
	})
}

// Writes reviewId's program, untrusted, with the person's model choices as JSON ({"models": {agent: model}}, "" for
// none): what was written, JSON (sidecar.ProgramImportResult). A choice the sheet does not take leaves the review open.
func (self *SidecarPrograms) Import(reviewId string, choicesJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if reviewId == "" {
			return "", errSidecarProgramsRequest
		}
		choices := &sidecar.ProgramImportChoices{}
		if err := sidecarComputeDecode(choicesJson, choices); err != nil {
			return "", errSidecarProgramsRequest
		}
		importer, remote, err := self.importBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramImportParams{Network: sidecarSupportNetwork(remote), Review: reviewId, Models: choices.Models}
			if err := remote.call(self.ctx(), sidecarControlMethodProgramImport, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(importer.Import(self.ctx(), reviewId, choices, true))
	})
}

// Trusts the program, its newest version as the app's page showed it with its instructions: the person's act in the
// app's UI. Its new runs start untainted; trusting a trusted program writes nothing.
func (self *SidecarPrograms) Trust(programId string) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		list, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramTrustParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			return remote.call(self.ctx(), sidecarControlMethodProgramTrust, params, true, &sidecar.ProgramTrustResult{})
		}
		_, err = list.Trust(self.ctx(), id, nil, true)
		return err
	})
}
