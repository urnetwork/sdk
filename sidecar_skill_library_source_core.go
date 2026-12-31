//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_skill_library_source_core.go -- the core's skills (its skill_library.go)
// and its report of missing commands (missing_commands.go), as the pages ask for
// them: what new sessions on this device start with, the switch of one that is open,
// and what the library has for a search.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The core in this process, or that of the daemon that has it
// (sidecar_skill_library_source_daemon.go).
type sidecarSkillLibraryCore interface {
	// a session by its run's id, and new ones by the zero id
	View(ctx context.Context, runId sidecar.Id) (*sidecar.SkillsView, error)
	SetLibrary(ctx context.Context, runId sidecar.Id, on bool) error
	// the library's skills alone, whatever a switch says
	FindInLibrary(ctx context.Context, needed string, count int) ([]*sidecar.SkillFound, error)
	Get(ctx context.Context, name string) error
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

func newSidecarSkillLibrarySource(owner *Sidecar, api *Api) sidecarSkillLibraryAllSource {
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
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotBuilt, cause: err}
	}
	return err
}

func (self *sidecarSkillLibraryCoreSource) skills(ctx context.Context) (*sidecarSkillLibraryRead, error) {
	view, err := self.core.View(ctx, sidecar.Id{})
	if err != nil {
		return nil, err
	}
	return &sidecarSkillLibraryRead{
		on: view.DefaultOn, library: sidecarSkillLibraryHeldOf(view.Library), ownNames: view.Own, ownProblemText: sidecarViewLine(view.OwnProblem),
	}, nil
}

func (self *sidecarSkillLibraryCoreSource) setLibraryOn(ctx context.Context, on bool) error {
	return sidecarSkillLibraryActErrorOf(self.core.SetLibrary(ctx, sidecar.Id{}, on))
}

func (self *sidecarSkillLibraryCoreSource) sessionLibraryOn(ctx context.Context, runId string) (on bool, isHere bool, err error) {
	id, err := sidecar.ParseId(runId)
	if err != nil || id == (sidecar.Id{}) {
		return false, false, nil
	}
	view, err := self.core.View(ctx, id)
	if err != nil || view.Library == nil || view.On == nil {
		return false, false, err
	}
	return *view.On, true, nil
}

func (self *sidecarSkillLibraryCoreSource) setSessionLibraryOn(ctx context.Context, runId string, on bool) error {
	id, err := sidecar.ParseId(runId)
	if err != nil || id == (sidecar.Id{}) {
		// the zero id would be new sessions
		return &sidecarReadError{id: SidecarSkillLibraryErrorGone}
	}
	err = self.core.SetLibrary(ctx, id, on)
	if errors.Is(err, sidecar.ErrSidecarStoreAbsent) {
		return &sidecarReadError{id: SidecarSkillLibraryErrorGone, cause: err}
	}
	return sidecarSkillLibraryActErrorOf(err)
}

func (self *sidecarSkillLibraryCoreSource) find(ctx context.Context, needed string, count int) (*sidecarLibrarySkills, error) {
	view, err := self.core.View(ctx, sidecar.Id{})
	if err != nil {
		return nil, err
	}
	if held := sidecarSkillLibraryHeldOf(view.Library); held.stateId != SidecarSkillLibraryHere {
		// an empty answer would say that SkillHub has nothing
		return nil, errSidecarViewUnavailable
	}
	found, err := self.core.FindInLibrary(ctx, needed, count)
	if err != nil {
		return nil, err
	}
	answer := &sidecarLibrarySkills{ownNames: view.Own}
	for _, skill := range found {
		if skill.Origin == sidecar.SkillOriginLibrary {
			answer.skills = append(answer.skills, &SidecarLibrarySkill{
				Key: skill.Name, Name: sidecarViewLine(skill.Name), Description: sidecarViewLine(skill.Description),
				Repository: sidecarViewLine(skill.Repository), License: sidecarViewLine(skill.License),
			})
		}
	}
	return answer, nil
}

func (self *sidecarSkillLibraryCoreSource) copyToOwn(ctx context.Context, name string) error {
	err := self.core.Get(ctx, name)
	switch {
	case errors.Is(err, sidecar.ErrSkillOwned):
		return nil
	case errors.Is(err, sidecar.ErrSkillAbsent):
		return &sidecarReadError{id: SidecarSkillLibraryErrorGone, cause: err}
	}
	return sidecarSkillLibraryActErrorOf(err)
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
	case !library.Kept:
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

func (self *sidecarSkillLibraryOwnCore) View(ctx context.Context, runId sidecar.Id) (*sidecar.SkillsView, error) {
	skills, err := self.core.Skills()
	if err != nil {
		return nil, err
	}
	return skills.View(ctx, runId)
}

func (self *sidecarSkillLibraryOwnCore) SetLibrary(ctx context.Context, runId sidecar.Id, on bool) error {
	skills, err := self.core.Skills()
	if err != nil {
		return err
	}
	return skills.SetLibrary(ctx, runId, on)
}

func (self *sidecarSkillLibraryOwnCore) FindInLibrary(ctx context.Context, needed string, count int) ([]*sidecar.SkillFound, error) {
	skills, err := self.core.Skills()
	if err != nil {
		return nil, err
	}
	return skills.FindInLibrary(ctx, needed, count)
}

func (self *sidecarSkillLibraryOwnCore) Get(ctx context.Context, name string) error {
	skills, err := self.core.Skills()
	if err != nil {
		return err
	}
	_, err = skills.Get(ctx, name)
	return err
}

func (self *sidecarSkillLibraryOwnCore) host() (sidecar.SkillsHost, error) {
	skills, err := self.core.Skills()
	if err != nil {
		return nil, err
	}
	return skills.Host()
}

func (self *sidecarSkillLibraryOwnCore) SetKept(ctx context.Context, kept bool) error {
	skills, err := self.core.Skills()
	if err != nil {
		return err
	}
	return skills.SetKept(ctx, kept)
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
