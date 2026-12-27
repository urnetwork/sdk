//go:build !ios_extension && (!js || sidecar_page)

// A program's shares for the apps (DESIGN-COMPUTE §29.11, §15.3; PROG-M13-15): the share sheet and its filing, a pair as
// every program act's is (sidecar_programs.go), and revoking. ReviewShare answers the sheet (sidecar.ProgramShareReview's
// JSON) with its review id, the link, the devices that will serve the share and the warning where none of them is always
// on. Share files kind 28 for exactly what that sheet showed and answers sidecar.ProgramShareResult's JSON: pending with
// the approval's id until a person approves it on an approval-capable device, the app calling Share again with the same
// review, then shared with the link. Unshare revokes one share and UnshareAll every share of a program, the person's
// acts with no approval since they narrow; so is NarrowShare, which leaves a share's link to the network's members alone.
// A share is for the members unless the options' audience says anyone, any URnetwork account. They run over the local core's ProgramShares in process or, on the remote
// backend, over ur daemon's program.share.review, program.share, program.unshare and program.share.narrow (the root's
// program_share_daemon.go). Each is the person's act in the app's UI, sent confirmed as Stop and Favorite are. A
// derived program needs an accepted editor proposal. Selecting history and binary parts is separate from permission
// to read history while editing. Errors keep their codes. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The daemon's share methods, as program_share_daemon.go names them; TestProgramsShareWireMatchesTheDaemon holds them
// to that source on the legs that build it.
const (
	sidecarControlMethodProgramShareReview = "program.share.review"
	sidecarControlMethodProgramShare       = "program.share"
	sidecarControlMethodProgramUnshare     = "program.unshare"
	sidecarControlMethodProgramShareNarrow = "program.share.narrow"
)

// program.share.review's params, as the daemon reads them.
type sidecarControlProgramShareReviewParams struct {
	Network   string   `json:"network,omitempty"`
	Program   string   `json:"program"`
	Goal      string   `json:"goal,omitempty"`
	History   bool     `json:"history,omitempty"`
	Proposal  string   `json:"proposal,omitempty"`
	Citations []string `json:"citations,omitempty"`
	Binary    []string `json:"binary,omitempty"`
	// What the person says of an import on its page.
	Description string `json:"description,omitempty"`
	Audience    string `json:"audience,omitempty"`
}

// program.share.narrow's params, as the daemon reads them.
type sidecarControlProgramShareNarrowParams struct {
	Network string `json:"network,omitempty"`
	Share   string `json:"share"`
}

// program.share's params, as the daemon reads them.
type sidecarControlProgramShareParams struct {
	Network string `json:"network,omitempty"`
	Review  string `json:"review"`
}

// program.unshare's params, as the daemon reads them.
type sidecarControlProgramUnshareParams struct {
	Network string `json:"network,omitempty"`
	Share   string `json:"share,omitempty"`
	Program string `json:"program,omitempty"`
	All     bool   `json:"all,omitempty"`
}

// ReviewShare's options.
type sidecarProgramsShareOptions struct {
	// Unreviewed goal text cannot grant permission to run the editor.
	Goal string `json:"goal,omitempty"`
	// History and binary parts require separate choices on the archive sheet.
	History   bool     `json:"history,omitempty"`
	Proposal  string   `json:"proposal,omitempty"`
	Citations []string `json:"citations,omitempty"`
	Binary    []string `json:"binary,omitempty"`
	// What the person typed on the Share page of an import, which has no description of its own: anyone with the link
	// sees it. Refused for any other program.
	Description string `json:"description,omitempty"`
	// A SidecarShare* audience, the network's members for "".
	Audience string `json:"audience,omitempty"`
}

// The local core's shares, or the remote backend to call; one of them.
func (self *SidecarPrograms) shareBackend() (*sidecar.ProgramShares, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		shares, err := self.args.local.ProgramShares()
		return shares, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarProgramsNoCore
}

// Reviews the program's share, options JSON (proposal, history, citations, binary, an import's description and audience, ""
// for none): the sheet with its review id, JSON (sidecar.ProgramShareReview). Nothing is written.
func (self *SidecarPrograms) ReviewShare(programId string, optionsJson string) (string, error) {
	return self.reviewShareWithCtx(self.ctx(), programId, optionsJson)
}

// ReviewShare, ended by ctx as well, for a view that closes before the answer.
func (self *SidecarPrograms) reviewShareWithCtx(ctx context.Context, programId string, optionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		options := &sidecarProgramsShareOptions{}
		if !validProgramOptions(optionsJson, options) ||
			!slices.Contains([]string{"", SidecarShareTeam, SidecarShareAnyone}, options.Audience) ||
			!validProgramHistory(options.History, options.Proposal, options.Citations, options.Binary) {
			return "", errSidecarProgramsRequest
		}
		shares, remote, err := self.shareBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramShareReviewParams{Network: sidecarSupportNetwork(remote), Program: id.String(),
				Goal: options.Goal, History: options.History, Proposal: options.Proposal, Citations: options.Citations, Binary: options.Binary,
				Description: options.Description, Audience: options.Audience}
			if err := remote.call(ctx, sidecarControlMethodProgramShareReview, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(shares.Review(ctx, &sidecar.ProgramShareArgs{ProgramId: id, Goal: options.Goal,
			History: options.History, Proposal: options.Proposal, Citations: options.Citations, Binary: options.Binary,
			Description: options.Description, Audience: options.Audience}, true))
	})
}

// Files kind 28 for exactly what reviewId's sheet showed: what came of it, JSON (sidecar.ProgramShareResult), pending
// with the approval's id until a person approves it, then shared with the link. Call it again with the same review
// while pending.
func (self *SidecarPrograms) Share(reviewId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if reviewId == "" {
			return "", errSidecarProgramsRequest
		}
		shares, remote, err := self.shareBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecarControlProgramShareParams{Network: sidecarSupportNetwork(remote), Review: reviewId}
			if err := remote.call(self.ctx(), sidecarControlMethodProgramShare, params, true, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(shares.Share(sidecar.WithPersonStart(self.ctx(), sidecar.SidecarActionProgramShare), reviewId, true))
	})
}

// Revokes the share: the person's act in the app's UI. Every serving device answers 404 at its next request.
func (self *SidecarPrograms) Unshare(shareId string) error {
	return traceWithError(func() error {
		if shareId == "" {
			return errSidecarProgramsRequest
		}
		shares, remote, err := self.shareBackend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramUnshareParams{Network: sidecarSupportNetwork(remote), Share: shareId}
			return remote.call(self.ctx(), sidecarControlMethodProgramUnshare, params, true, &sidecar.ProgramUnshareResult{})
		}
		_, err = shares.Unshare(self.ctx(), shareId, true)
		return err
	})
}

// Leaves the share to the network's members alone, under the same link: the person's act in the app's UI, as Unshare is.
// An account of another network is refused at its next request, and what it opened or saved stays with it. Nothing makes
// the share wider again.
func (self *SidecarPrograms) NarrowShare(shareId string) error {
	return traceWithError(func() error {
		if shareId == "" {
			return errSidecarProgramsRequest
		}
		shares, remote, err := self.shareBackend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramShareNarrowParams{Network: sidecarSupportNetwork(remote), Share: shareId}
			return remote.call(self.ctx(), sidecarControlMethodProgramShareNarrow, params, true, &sidecar.ProgramShareNarrowResult{})
		}
		_, err = shares.Narrow(self.ctx(), shareId, true)
		return err
	})
}

// Revokes every share of the program: the person's act, as Unshare is.
func (self *SidecarPrograms) UnshareAll(programId string) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		shares, remote, err := self.shareBackend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecarControlProgramUnshareParams{Network: sidecarSupportNetwork(remote), Program: id.String(), All: true}
			return remote.call(self.ctx(), sidecarControlMethodProgramUnshare, params, true, &sidecar.ProgramUnshareResult{})
		}
		_, err = shares.UnshareAll(self.ctx(), id, true)
		return err
	})
}
