//go:build !ios_extension && (!js || sidecar_page)

// A program's import and trust for the apps (DESIGN-COMPUTE §29.9, §15.3; PROG-M13-10): T17's import sheet and its
// import, a pair as every program act's is (sidecar_programs.go), and Trust from T14's page. ReviewImport reads the
// .agentx file at the path the app's file picker or share sheet handed over through every reader check and answers
// the sheet (sidecar.ProgramImportReview's JSON) with its review id; Import writes that review's program, untrusted,
// under a new id, choicesJson ({"models": {agent: model}}) naming a model the sheet offers for each agent whose model
// it marks refused, and answers sidecar.ProgramImportResult's JSON. ReviewTrust and TrustVersion bind the next
// decision to the instructions the person read. They run over the local core's ProgramImport and ProgramList in process or, on the remote
// backend, over ur daemon's program.import.review, program.import, program.trust.review and program.trust (the root's
// program_import_daemon.go). Each is the person's act in the app's UI, sent confirmed as Stop and Favorite are. Errors
// keep their codes: a spent or expired review is sidecar.ErrProgramImportReviewExpired, a choice the sheet does not
// take sidecar.ErrProgramImportModelChoice. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's import and trust methods, as program_import_daemon.go names them; TestProgramsImportWireMatchesTheDaemon
// holds them to that source on the legs that build it.
const (
	sidecarControlMethodProgramImportReview = "program.import.review"
	sidecarControlMethodProgramImport       = "program.import"
	sidecarControlMethodProgramTrustReview  = "program.trust.review"
	sidecarControlMethodProgramTrust        = "program.trust"
	sidecarControlMethodProgramInstructions = "program.instructions"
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
	Version string `json:"version,omitempty"`
}

// program.instructions' params, as the daemon reads them.
type sidecarControlProgramInstructionsParams struct {
	Network      string  `json:"network,omitempty"`
	Program      string  `json:"program"`
	Version      string  `json:"version"`
	Agent        string  `json:"agent,omitempty"`
	Instructions *string `json:"instructions"`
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

// Reviews a regular .agentx file at an absolute path, returning sidecar.ProgramImportReview JSON.
// A shared file_kind "import" returns a freshly checked reference and offer with no review id.
// Show that review and use Get only after the person's separate confirmation. Ordinary sheets use Import.
func (self *SidecarPrograms) ReviewImport(path string) (string, error) {
	return self.reviewImportWithCtx(self.ctx(), path)
}

// ReviewImport, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) reviewImportWithCtx(ctx context.Context, path string) (string, error) {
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
			if err := remote.call(ctx, sidecarControlMethodProgramImportReview, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(importer.ReviewFile(ctx, path, true))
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
			// it may wait for a key to reach the daemon's log, and goes on without the app: a second program would be the
			// answer to a person told that this one failed
			if err := sidecarConfigSaveApart(self.ctx(), remote, sidecarControlMethodProgramImport, params, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(importer.Import(self.ctx(), reviewId, choices, true))
	})
}

// ReviewTrust returns the instructions for a person's review of this exact immutable
// version (QD-2056). Call only from an explicit review. Never persist or log this result.
func (self *SidecarPrograms) ReviewTrust(programId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		var review *sidecar.ProgramTrustReview
		if remote != nil {
			params := &sidecarControlProgramParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			review = &sidecar.ProgramTrustReview{}
			err = remote.call(self.ctx(), sidecarControlMethodProgramTrustReview, params, true, review)
		} else {
			review, err = list.TrustReview(self.ctx(), id)
		}
		if err != nil {
			return "", err
		}
		if review == nil || review.ProgramId != id || review.Version == (sidecar.Id{}) {
			return "", errSidecarProgramsRequest
		}
		return sidecarProgramsJson(review, nil)
	})
}

// TrustVersion grants trust only to the version shown by ReviewTrust. A refusal calls for
// another review, never a retry against the newest version.
func (self *SidecarPrograms) TrustVersion(programId string, version string) error {
	return traceWithError(func() error {
		read, err := sidecarProgramsId(version)
		if err != nil {
			return err
		}
		return self.trust(programId, &read)
	})
}

// Trust preserves the original newest-version call for existing authorized clients.
// A page with a separate review must use TrustVersion.
func (self *SidecarPrograms) Trust(programId string) error {
	return traceWithError(func() error {
		return self.trust(programId, nil)
	})
}

// SetInstructions saves the text the person wrote for one of the program's agents, "" for its entry agent, over exactly
// the version ReviewTrust showed. The answer is ProgramInstructionsResult as JSON: reapprove says that the program has a
// schedule, whose approval this edit voided. A program that changed since is refused, and calls for another review.
func (self *SidecarPrograms) SetInstructions(programId string, version string, agent string, instructions string, confirmed bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !confirmed {
			return "", sidecar.ErrProgramConfirmationRequired
		}
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		read, err := sidecarProgramsId(version)
		if err != nil {
			return "", err
		}
		list, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote == nil {
			return sidecarProgramsJson(list.SetInstructions(self.ctx(), id,
				&sidecar.ProgramInstructionsChange{Version: read, Agent: agent, Instructions: instructions}, true))
		}
		params := &sidecarControlProgramInstructionsParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Version: read.String(),
			Agent: agent, Instructions: &instructions}
		result := &sidecar.ProgramInstructionsResult{}
		if err := remote.call(self.ctx(), sidecarControlMethodProgramInstructions, params, true, result); err != nil {
			return "", err
		}
		if result.ProgramId != id || result.Version == (sidecar.Id{}) || result.Changed == (result.Version == read) {
			return "", errSidecarProgramsRequest
		}
		return sidecarProgramsJson(result, nil)
	})
}

func (self *SidecarPrograms) trust(programId string, version *sidecar.Id) error {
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
		if version != nil {
			params.Version = version.String()
		}
		result := &sidecar.ProgramTrustResult{}
		if err := remote.call(self.ctx(), sidecarControlMethodProgramTrust, params, true, result); err != nil {
			return err
		}
		if version != nil && (result.ProgramId != id || !result.Trusted) {
			return errSidecarProgramsRequest
		}
		return nil
	}
	_, err = list.Trust(self.ctx(), id, version, true)
	return err
}
