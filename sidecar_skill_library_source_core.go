//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_skill_library_source_core.go -- the core's skills (its skill_library.go)
// and its report of missing commands (missing_commands.go), as their page asks for
// them: what new sessions on this device start with.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The core in this process, or that of the daemon that has it
// (sidecar_skill_library_source_daemon.go).
type sidecarSkillLibraryCore interface {
	View(ctx context.Context) (*sidecar.SkillsView, error)
	SetLibrary(ctx context.Context, on bool) error
	SetKept(ctx context.Context, kept bool) error
	Update(ctx context.Context) error
	Remove(ctx context.Context, name string) error
	Missing(ctx context.Context) (*sidecar.MissingCommandsView, error)
	SetMissing(ctx context.Context, on bool) error
}

type sidecarSkillLibraryCoreSource struct {
	sidecarViewMember
	core sidecarSkillLibraryCore
}

func newSidecarSkillLibrarySource(owner *Sidecar, api *Api) sidecarSkillLibrarySource {
	member := newSidecarNetworkMember(owner, api)
	if member.core != nil {
		return &sidecarSkillLibraryCoreSource{sidecarViewMember: member, core: &sidecarSkillLibraryOwnCore{core: member.core}}
	}
	if daemon := newSidecarSkillLibraryDaemon(member.remote); daemon != nil {
		return &sidecarSkillLibraryCoreSource{sidecarViewMember: member, core: daemon}
	}
	return sidecarSkillLibraryNoSource{sidecarViewMember: member}
}

// Why the core did not do it.
func sidecarSkillLibraryActErrorOf(err error) error {
	if errors.Is(err, sidecar.ErrSkillsUnavailable) {
		return errSidecarViewNotBuilt()
	}
	return err
}

func (self *sidecarSkillLibraryCoreSource) skills(ctx context.Context) (*sidecarSkillLibraryRead, error) {
	view, err := self.core.View(ctx)
	if err != nil {
		return nil, err
	}
	return &sidecarSkillLibraryRead{on: view.DefaultOn, library: sidecarSkillLibraryHeldOf(view.Library), ownNames: view.Own}, nil
}

func (self *sidecarSkillLibraryCoreSource) setLibraryOn(ctx context.Context, on bool) error {
	return sidecarSkillLibraryActErrorOf(self.core.SetLibrary(ctx, on))
}

func (self *sidecarSkillLibraryCoreSource) setKept(ctx context.Context, kept bool) error {
	return sidecarSkillLibraryActErrorOf(self.core.SetKept(ctx, kept))
}

func (self *sidecarSkillLibraryCoreSource) update(ctx context.Context) error {
	return sidecarSkillLibraryActErrorOf(self.core.Update(ctx))
}

func (self *sidecarSkillLibraryCoreSource) removeOwn(ctx context.Context, name string) error {
	err := self.core.Remove(ctx, name)
	if errors.Is(err, sidecar.ErrSkillAbsent) {
		// another device of the person's was first
		return nil
	}
	return sidecarSkillLibraryActErrorOf(err)
}

func (self *sidecarSkillLibraryCoreSource) missing(ctx context.Context) (*sidecarMissingCommandsRead, error) {
	view, err := self.core.Missing(ctx)
	if err != nil {
		return nil, err
	}
	read := &sidecarMissingCommandsRead{on: view.DefaultOn}
	if waiting := sidecarMissingCommandsReportOf(view.Waiting, 0); 0 < waiting.Commands.Len() || 0 < waiting.OtherCount {
		read.waiting = waiting
	}
	for _, sent := range view.Sent {
		read.sent = append(read.sent, sidecarMissingCommandsReportOf(sent.Report, sent.TimeMillis))
	}
	return read, nil
}

func (self *sidecarSkillLibraryCoreSource) setMissingOn(ctx context.Context, on bool) error {
	return sidecarSkillLibraryActErrorOf(self.core.SetMissing(ctx, on))
}

// library is nil for a device that keeps none.
func sidecarSkillLibraryHeldOf(library *sidecar.SkillLibraryStatus) sidecarSkillLibraryHeld {
	switch {
	case library == nil:
		return sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryNone}
	case library.Deleted:
		return sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryDeleted}
	case 0 < library.Counter:
		// a newer one that waits, or that failed to come, leaves this one in use
		return sidecarSkillLibraryHeld{
			stateId: SidecarSkillLibraryHere, skillCount: library.SkillCount, madeAtMillis: library.MadeMillis, byteCount: library.ByteCount,
		}
	case library.Waits:
		return sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryWaiting}
	}
	return sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing, problemText: sidecarViewLine(library.Problem)}
}

func sidecarMissingCommandsReportOf(report *sidecar.MissingCommandsReport, sentAtMillis int64) *SidecarMissingCommandsReport {
	shown := &SidecarMissingCommandsReport{SentAtMillis: sentAtMillis, Commands: NewSidecarMissingCommandList()}
	if report == nil {
		return shown
	}
	shown.OtherCount = report.Other
	for _, command := range report.Commands {
		shown.Commands.Add(&SidecarMissingCommand{Name: command.Name, Count: command.Count})
	}
	return shown
}

// The core in this process. What it is asked is the person's own act: no agent
// reaches it.
type sidecarSkillLibraryOwnCore struct {
	core *sidecar.Sidecar
}

func (self *sidecarSkillLibraryOwnCore) View(ctx context.Context) (*sidecar.SkillsView, error) {
	skills, err := self.core.Skills()
	if err != nil {
		return nil, err
	}
	return skills.View(ctx, sidecar.Id{})
}

func (self *sidecarSkillLibraryOwnCore) SetLibrary(ctx context.Context, on bool) error {
	skills, err := self.core.Skills()
	if err != nil {
		return err
	}
	return skills.SetLibrary(ctx, sidecar.Id{}, on)
}

func (self *sidecarSkillLibraryOwnCore) host() (sidecar.SkillsHost, error) {
	skills, err := self.core.Skills()
	if err != nil {
		return nil, err
	}
	return skills.Host()
}

func (self *sidecarSkillLibraryOwnCore) SetKept(ctx context.Context, kept bool) error {
	host, err := self.host()
	if err != nil {
		return err
	}
	return host.SetKept(ctx, kept)
}

func (self *sidecarSkillLibraryOwnCore) Update(ctx context.Context) error {
	host, err := self.host()
	if err != nil {
		return err
	}
	return host.Update(ctx)
}

func (self *sidecarSkillLibraryOwnCore) Remove(ctx context.Context, name string) error {
	skills, err := self.core.Skills()
	if err != nil {
		return err
	}
	return skills.Remove(ctx, name)
}

func (self *sidecarSkillLibraryOwnCore) Missing(ctx context.Context) (*sidecar.MissingCommandsView, error) {
	missing, err := self.core.MissingCommands()
	if err != nil {
		return nil, err
	}
	return missing.View(sidecar.Id{})
}

func (self *sidecarSkillLibraryOwnCore) SetMissing(ctx context.Context, on bool) error {
	missing, err := self.core.MissingCommands()
	if err != nil {
		return err
	}
	return missing.Set(ctx, sidecar.Id{}, on)
}
