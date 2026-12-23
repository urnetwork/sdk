//go:build !ios_extension && !js

package sdk

// sidecar_program_archive_view_source.go -- a program's file or share on this
// device's core or its daemon.

import (
	"context"
	"encoding/json"
)

type sidecarProgramArchiveCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs  *SidecarPrograms
	isShare   bool
	programId string
}

func newSidecarProgramArchiveSource(owner *Sidecar, api *Api, act string, programId string) sidecarProgramArchiveSource {
	return &sidecarProgramArchiveCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
		isShare:                act == SidecarProgramShare,
		programId:              programId,
	}
}

func (self *sidecarProgramArchiveCoreSource) reviewEditor(ctx context.Context, options []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.editor(ctx, self.programId, string(options), false))
}

func (self *sidecarProgramArchiveCoreSource) propose(ctx context.Context, options []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.editor(ctx, self.programId, string(options), true))
}

func (self *sidecarProgramArchiveCoreSource) decide(ctx context.Context, token string, decision string, instructions map[string]string, plans map[string]string) ([]byte, error) {
	if 0 < len(plans) {
		encodedPlans, err := json.Marshal(plans)
		if err != nil {
			return nil, err
		}
		return sidecarProgramsAnswer(self.programs.DecideExportWithPlans(token, string(encodedPlans)))
	}
	encodedInstructions := ""
	if 0 < len(instructions) {
		encoded, err := json.Marshal(instructions)
		if err != nil {
			return nil, err
		}
		encodedInstructions = string(encoded)
	}
	return sidecarProgramsAnswer(self.programs.DecideExport(token, decision, encodedInstructions))
}

func (self *sidecarProgramArchiveCoreSource) review(ctx context.Context, programId string, options []byte) ([]byte, error) {
	if self.isShare {
		return sidecarProgramsAnswer(self.programs.reviewShareWithCtx(ctx, programId, string(options)))
	}
	return sidecarProgramsAnswer(self.programs.reviewExportWithCtx(ctx, programId, string(options)))
}

func (self *sidecarProgramArchiveCoreSource) act(ctx context.Context, token string, path string) ([]byte, error) {
	if self.isShare {
		return sidecarProgramsAnswer(self.programs.Share(token))
	}
	return sidecarProgramsAnswer(self.programs.Export(token, path))
}

func (self *sidecarProgramArchiveCoreSource) deviceNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if devices := self.owner.GetApprovals().GetDevices(); devices != nil {
		for _, device := range devices.getAll() {
			if device.SidecarId != nil {
				names[device.SidecarId.IdStr] = sidecarShownText(device.Name)
			}
		}
	}
	return names
}

// The disclosures a review names, for the sources of the screens that show them.
type sidecarCoreDisclosures struct {
	owner *Sidecar
}

func (self *sidecarCoreDisclosures) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	texts := []*SidecarDisclosureText{}
	for _, id := range ids {
		if text, err := readSidecarDisclosureText(ctx, self.owner, id); err == nil {
			texts = append(texts, text)
		}
	}
	return texts
}

// Records the person's acceptance of the version of a disclosure they read, and
// of no other: the core records the version it last gave out.
func (self *sidecarCoreDisclosures) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	memory := self.owner.disclosureMemoryOf()
	if shown := memory.shown(disclosureId); shown == nil || int64(shown.version) != version {
		return errSidecarReview
	}
	args := *self.owner.computeArgs()
	args.ctx = ctx
	return ackSidecarDisclosure(&args, memory, disclosureId)
}
