//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_repository_folders_source.go -- who may change files in which folders
// of a repository, from the core of one Sidecar or its daemon, which hold the
// acts to the same rules: a person's alone, built on the rules that they saw.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarRepositoryFoldersSourceSettings struct {
	// How often the page is read again while it is shown, for what no event tells of: a role whose people changed, and
	// where the branches stand.
	RefreshInterval time.Duration
	ReadTimeout     time.Duration
	// How long an act is waited for: the person reads what a sheet asks and confirms it within that time.
	ActTimeout time.Duration
	// Putting files back and setting a branch back read and write the repository's own content.
	ContentTimeout time.Duration
	// The most folders of one listing.
	FolderCount int
}

func defaultSidecarRepositoryFoldersSourceSettings() *sidecarRepositoryFoldersSourceSettings {
	return &sidecarRepositoryFoldersSourceSettings{
		RefreshInterval: 30 * time.Second,
		ReadTimeout:     30 * time.Second,
		ActTimeout:      180 * time.Second,
		ContentTimeout:  600 * time.Second,
		FolderCount:     500,
	}
}

// See sidecarRepositoryFoldersSource.
type sidecarRepositoryFoldersCoreSource struct {
	owner    *Sidecar
	settings *sidecarRepositoryFoldersSourceSettings
}

// Who may change files in which folders of a repository, as the person signed
// in to api sees it. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenRepositoryFoldersViewController(api *Api) *SidecarRepositoryFoldersViewController {
	return newSidecarRepositoryFoldersViewController(self.ctx, &sidecarRepositoryFoldersCoreSource{owner: self, settings: defaultSidecarRepositoryFoldersSourceSettings()},
		newSidecarViewMember(self, api), defaultSidecarRepositoryFoldersSettings())
}

// The daemon's calls, and their params as far as an app sends them.
const (
	sidecarControlMethodEvsFolders        = "evs.folders"
	sidecarControlMethodEvsFoldersNames   = "evs.folders.names"
	sidecarControlMethodEvsFoldersChange  = "evs.folders.change"
	sidecarControlMethodEvsFoldersPutBack = "evs.folders.put_back"
	sidecarControlMethodEvsFoldersReset   = "evs.folders.reset"
)

type sidecarControlEvsFoldersParams struct {
	Network  string      `json:"network,omitempty"`
	RepoId   sidecar.Id  `json:"repo_id"`
	Branches bool        `json:"branches,omitempty"`
	Path     string      `json:"path,omitempty"`
	Limit    int         `json:"limit,omitempty"`
	Change   string      `json:"change,omitempty"`
	At       uint64      `json:"at,omitempty"`
	Subject  *sidecar.Id `json:"subject,omitempty"`
	Folders  []string    `json:"folders,omitempty"`
	RefId    *sidecar.Id `json:"ref_id,omitempty"`
}

type sidecarControlEvsFoldersNamesReply struct {
	Names []string `json:"names"`
	More  bool     `json:"more"`
}

// The Sidecar's events, as the page hears those that can change it.
type sidecarRepositoryFoldersHears func()

func (self sidecarRepositoryFoldersHears) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventState, sidecar.SidecarEventEvsAlarm:
		self()
	}
}

// See sidecarRepositoryFoldersSource.
func (self *sidecarRepositoryFoldersCoreSource) follow(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	events := self.owner.AddEventListener(sidecarRepositoryFoldersHears(changed))
	go func() {
		ticker := time.NewTicker(self.settings.RefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				changed()
			}
		}
	}()
	return newSub(func() {
		cancel()
		events.Close()
	})
}

// One question of the page's: to the core, or as the daemon's method.
func sidecarRepositoryFoldersRead[T any](
	ctx context.Context,
	self *sidecarRepositoryFoldersCoreSource,
	onCore func(ctx context.Context, core *sidecar.Sidecar) (*T, error),
	method string,
	params *sidecarControlEvsFoldersParams,
) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		reply, err := onCore(ctx, core)
		return reply, self.readError(err)
	case remote != nil:
		reply, err := sidecarDaemonCall[T](ctx, remote, method, false, func(network string) any {
			params.Network = network
			return params
		})
		return reply, self.readError(sidecarRemoteKnown(err, sidecarRepositoryFoldersKnownErrors...))
	}
	return nil, errSidecarViewUnavailable
}

func (self *sidecarRepositoryFoldersCoreSource) readError(err error) error {
	switch {
	case err == nil:
		return nil
	case sidecarGitMissing(err):
		// a daemon of an earlier version
		return errSidecarViewNotBuilt()
	case errors.Is(err, sidecar.ErrRepoFoldersGone), errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return errSidecarViewUnavailable
	case self.owner.GetState() == sidecarRemoteStateOffline:
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

// See sidecarRepositoryFoldersSource.
func (self *sidecarRepositoryFoldersCoreSource) read(ctx context.Context, repoIdText string) (*sidecarFoldersReading, error) {
	repoId, err := sidecar.ParseId(repoIdText)
	if err != nil {
		return nil, errSidecarViewUnavailable
	}
	folders, err := sidecarRepositoryFoldersRead(ctx, self, func(ctx context.Context, core *sidecar.Sidecar) (*sidecar.RepoFolders, error) {
		return core.RepoFolders(ctx, &sidecar.RepoFoldersArgs{RepoId: repoId, Branches: true})
	}, sidecarControlMethodEvsFolders, &sidecarControlEvsFoldersParams{RepoId: repoId, Branches: true})
	if err != nil {
		return nil, err
	}
	return sidecarFoldersReadingOf(folders), nil
}

// The core's words for the page's. Whatever this version of the app has no word for reads as the plainest that is true.
func sidecarFoldersReadingOf(folders *sidecar.RepoFolders) *sidecarFoldersReading {
	reading := &sidecarFoldersReading{
		stateId: SidecarFoldersWaiting, canChange: folders.Admin, at: int64(folders.At), othersWrite: folders.OthersWrite, full: folders.Full,
		breachCount: folders.BreachCount, canPutBack: folders.CanPutBack, canMakeRepository: folders.CanMakeRepo,
	}
	switch folders.State {
	case sidecar.RepoFoldersFree:
		reading.stateId = SidecarFoldersFree
	case sidecar.RepoFoldersHeld:
		reading.stateId = SidecarFoldersHeld
	case sidecar.RepoFoldersUpdate:
		reading.stateId = SidecarFoldersUpdate
	}
	switch folders.Roles {
	case sidecar.RepoFolderRolesSoon:
		reading.roleChangeId = SidecarFoldersRolesSoon
	case sidecar.RepoFolderRolesAsk:
		reading.roleChangeId = SidecarFoldersRolesAsk
	case sidecar.RepoFolderRolesElsewhere:
		reading.roleChangeId = SidecarFoldersRolesElsewhere
	}
	for _, rule := range folders.Rules {
		if rule == nil {
			continue
		}
		who := sidecarFoldersWhoOf(&rule.RepoFolderWho)
		// a folder goes back to the core as it came, so its name isn't made fit to show
		reading.rules = append(reading.rules, &SidecarFoldersRule{Key: who.Key, Who: who, Everywhere: rule.Everywhere, Folders: sidecarFoldersListOf(rule.Folders)})
	}
	for _, person := range folders.People {
		if person == nil {
			continue
		}
		row := &SidecarFoldersPerson{
			Key: person.MemberId.String(), Name: sidecarViewLine(person.Name), Own: person.Own, WritesId: SidecarFoldersWritesNone,
			Folders: sidecarFoldersListOf(person.Folders), WhyId: SidecarFoldersWhyOthers, DeviceDiffers: person.DeviceDiffers,
		}
		switch person.Writes {
		case sidecar.RepoFolderWritesAll:
			row.WritesId = SidecarFoldersWritesAll
		case sidecar.RepoFolderWritesSome:
			row.WritesId = SidecarFoldersWritesSome
		}
		switch person.Why {
		case sidecar.RepoFolderWhyRule:
			row.WhyId = SidecarFoldersWhyRule
		case sidecar.RepoFolderWhyRole:
			row.WhyId = SidecarFoldersWhyRole
		case sidecar.RepoFolderWhyReads:
			row.WhyId = SidecarFoldersWhyReads
		}
		reading.people = append(reading.people, row)
	}
	for _, who := range folders.Choices {
		if who != nil {
			reading.choices = append(reading.choices, sidecarFoldersWhoOf(who))
		}
	}
	for _, branch := range folders.Branches {
		if branch == nil {
			continue
		}
		row := &SidecarFoldersBranch{
			Key: branch.RefId.String(), Name: sidecarViewLine(branch.Name), StateId: SidecarFoldersBranchNext, PersonName: sidecarViewLine(branch.PersonName),
			DeviceName: sidecarViewLine(branch.DeviceName), Path: sidecarViewLine(branch.Path), CanReset: branch.CanReset,
		}
		switch branch.State {
		case sidecar.RepoFolderBranchHeld:
			row.StateId = SidecarFoldersBranchHeld
		case sidecar.RepoFolderBranchStopped:
			row.StateId = SidecarFoldersBranchStopped
		}
		reading.branches = append(reading.branches, row)
	}
	for _, breach := range folders.Breaches {
		if breach == nil {
			continue
		}
		row := &SidecarFoldersBreach{
			Key: breach.PushId.String() + "/" + breach.Path, Path: sidecarViewLine(breach.Path), KindId: SidecarFoldersBreachChanged,
			PersonName: sidecarViewLine(breach.PersonName), DeviceName: sidecarViewLine(breach.DeviceName), AtMillis: breach.AtMillis,
		}
		switch sidecar.EvsPrefixIgnoredKind(breach.Kind) {
		case sidecar.EvsPrefixIgnoredCreate:
			row.KindId = SidecarFoldersBreachAdded
		case sidecar.EvsPrefixIgnoredRemove:
			row.KindId = SidecarFoldersBreachRemoved
		}
		reading.breaches = append(reading.breaches, row)
	}
	for _, change := range folders.Changes {
		if change == nil {
			continue
		}
		reading.changes = append(reading.changes, &SidecarFoldersChange{
			Key: strconv.FormatUint(change.At, 10), AtMillis: change.AtMillis, PersonName: sidecarViewLine(change.PersonName),
			DeviceName: sidecarViewLine(change.DeviceName), Now: change.Now, Unreadable: change.Unreadable,
		})
	}
	sidecarFoldersSort(reading)
	return reading
}

func sidecarFoldersListOf(folders []string) *StringList {
	list := NewStringList()
	list.addAll(folders...)
	return list
}

func sidecarFoldersWhoOf(who *sidecar.RepoFolderWho) *SidecarFoldersWho {
	row := &SidecarFoldersWho{
		Key: who.Subject.String(), KindId: SidecarFoldersWhoDevice, Name: sidecarViewLine(who.Name), RoleId: who.Role,
		PeopleCount: int64(who.People), DeviceCount: int64(who.Devices), Own: who.Own, CanChangeRules: who.ChangesRules, Gone: who.Gone,
	}
	switch who.Kind {
	case sidecar.RepoFolderWhoPerson:
		row.KindId = SidecarFoldersWhoPerson
	case sidecar.RepoFolderWhoRole:
		row.KindId = SidecarFoldersWhoRole
	case sidecar.RepoFolderWhoTag:
		row.KindId = SidecarFoldersWhoTag
	case sidecar.RepoFolderWhoEveryone:
		row.KindId = SidecarFoldersWhoEveryone
	case sidecar.RepoFolderWhoPeople:
		row.KindId = SidecarFoldersWhoPeople
	case sidecar.RepoFolderWhoServers:
		row.KindId = SidecarFoldersWhoServers
	case sidecar.RepoFolderWhoTemporary:
		row.KindId = SidecarFoldersWhoTemporary
	}
	return row
}

// See sidecarRepositoryFoldersSource. A name that a screen can't show as it is isn't offered; the person can write it.
func (self *sidecarRepositoryFoldersCoreSource) folders(ctx context.Context, repoIdText string, path string) (*sidecarFoldersListing, error) {
	repoId, err := sidecar.ParseId(repoIdText)
	if err != nil {
		return nil, errSidecarViewUnavailable
	}
	reply, err := sidecarRepositoryFoldersRead(ctx, self, func(ctx context.Context, core *sidecar.Sidecar) (*sidecarControlEvsFoldersNamesReply, error) {
		names, more, err := core.RepoFolderNames(ctx, repoId, path, self.settings.FolderCount)
		return &sidecarControlEvsFoldersNamesReply{Names: names, More: more}, err
	}, sidecarControlMethodEvsFoldersNames, &sidecarControlEvsFoldersParams{RepoId: repoId, Path: path, Limit: self.settings.FolderCount})
	if err != nil {
		return nil, err
	}
	shown := slices.DeleteFunc(reply.Names, func(name string) bool { return sidecarViewLine(name) != name })
	return &sidecarFoldersListing{names: shown, more: reply.More || len(shown) != len(reply.Names)}, nil
}

// The refusals that a screen has words for, which a daemon answers by their text.
var sidecarRepositoryFoldersKnownErrors = []error{
	sidecar.ErrRepoFoldersGone, sidecar.ErrRepoFoldersAdmin, sidecar.ErrRepoFoldersNobody, sidecar.ErrRepoFoldersFull, sidecar.ErrRepoFoldersTooMany,
	sidecar.ErrRepoFoldersWaiting, sidecar.ErrRepoFoldersUpdate, sidecar.ErrRepoFoldersNotAllowed, sidecar.ErrAclPrefixRulesMoved,
	sidecar.ErrSidecarActPending, sidecar.ErrEvsGitOutcomePending, sidecar.ErrSidecarActPresence,
}

// What a screen says of an act's error. unanswered is whether a daemon may have done it without an answer.
func sidecarRepositoryFoldersActError(err error, unanswered bool) error {
	is := func(errs ...error) bool {
		return slices.ContainsFunc(errs, func(each error) bool { return errors.Is(err, each) })
	}
	id := SidecarFoldersErrorFailed
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrAclPrefixRulesMoved):
		id = SidecarFoldersErrorMoved
	case is(sidecar.ErrRepoFoldersGone, sidecar.ErrRepoFoldersNobody):
		id = SidecarFoldersErrorGone
	case is(sidecar.ErrRepoFoldersAdmin):
		id = SidecarFoldersErrorElsewhere
	case is(sidecar.ErrRepoFoldersWaiting):
		id = SidecarFoldersErrorWaiting
	case is(sidecar.ErrRepoFoldersUpdate):
		id = SidecarFoldersErrorUpdate
	case is(sidecar.ErrRepoFoldersTooMany):
		id = SidecarFoldersErrorTooMany
	case is(sidecar.ErrRepoFoldersFull):
		id = SidecarFoldersErrorFull
	case is(sidecar.ErrRepoFoldersNotAllowed):
		id = SidecarFoldersErrorNotAllowed
	case sidecarSaveKeyReason(err) != "":
		id = SidecarFoldersErrorNotConfirmed
	case is(errSidecarRemoteNotSent):
		id = SidecarFoldersErrorOffline
	case unanswered, is(sidecar.ErrSidecarActPending, sidecar.ErrEvsGitOutcomePending, context.DeadlineExceeded):
		id = SidecarFoldersErrorUnsure
	}
	return &sidecarFoldersError{id: id, cause: err}
}

// Makes one act of the person's: over the core, or as the daemon's method.
func sidecarRepositoryFoldersAct[T any](
	ctx context.Context,
	self *sidecarRepositoryFoldersCoreSource,
	timeout time.Duration,
	onCore func(ctx context.Context, core *sidecar.Sidecar) (*T, error),
	method string,
	params *sidecarControlEvsFoldersParams,
) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		answer, err := onCore(ctx, core)
		return answer, sidecarRepositoryFoldersActError(err, false)
	case remote != nil:
		answer, err := sidecarDaemonCall[T](ctx, remote, method, true, func(network string) any {
			params.Network = network
			return params
		})
		return answer, sidecarRepositoryFoldersActError(sidecarRemoteKnown(err, sidecarRepositoryFoldersKnownErrors...), sidecarRemoteUnanswered(err))
	}
	return nil, &sidecarFoldersError{id: SidecarFoldersErrorOff}
}

// The core's change for each act of the page's that changes the rules.
var sidecarFoldersChanges = map[string]string{
	SidecarFoldersActSave:      sidecar.RepoFoldersSave,
	SidecarFoldersActRemove:    sidecar.RepoFoldersRemove,
	SidecarFoldersActLift:      sidecar.RepoFoldersLift,
	SidecarFoldersActOthersOn:  sidecar.RepoFoldersOthersOn,
	SidecarFoldersActOthersOff: sidecar.RepoFoldersOthersOff,
	SidecarFoldersActRoles:     sidecar.RepoFoldersRoles,
}

// See sidecarRepositoryFoldersSource.
func (self *sidecarRepositoryFoldersCoreSource) save(ctx context.Context, saving sidecarFoldersSaving) error {
	repoId, err := sidecar.ParseId(saving.repoId)
	change := sidecarFoldersChanges[saving.actId]
	if err != nil || change == "" {
		return &sidecarFoldersError{id: SidecarFoldersErrorGone}
	}
	subject := sidecar.Id{}
	if saving.whoKey != "" {
		if subject, err = sidecar.ParseId(saving.whoKey); err != nil {
			return &sidecarFoldersError{id: SidecarFoldersErrorGone}
		}
	}
	_, err = sidecarRepositoryFoldersAct(ctx, self, self.settings.ActTimeout, func(ctx context.Context, core *sidecar.Sidecar) (*struct{}, error) {
		return &struct{}{}, core.ChangeRepoFolders(ctx, &sidecar.RepoFoldersChangeArgs{
			RepoId: repoId, Change: change, At: uint64(saving.at), Subject: subject, Folders: saving.folders,
			Confirmed: true, Check: sidecarStandingCheckOf(ctx, self.owner),
		})
	}, sidecarControlMethodEvsFoldersChange, &sidecarControlEvsFoldersParams{
		RepoId: repoId, Change: change, At: uint64(saving.at), Subject: &subject, Folders: saving.folders,
	})
	return err
}

// See sidecarRepositoryFoldersSource.
func (self *sidecarRepositoryFoldersCoreSource) putBack(ctx context.Context, repoIdText string) (int, int, error) {
	repoId, err := sidecar.ParseId(repoIdText)
	if err != nil {
		return 0, 0, &sidecarFoldersError{id: SidecarFoldersErrorGone}
	}
	done, err := sidecarRepositoryFoldersAct(ctx, self, self.settings.ContentTimeout, func(ctx context.Context, core *sidecar.Sidecar) (*sidecar.RepoFoldersPutBack, error) {
		return core.PutBackRepoFolders(ctx, repoId, true)
	}, sidecarControlMethodEvsFoldersPutBack, &sidecarControlEvsFoldersParams{RepoId: repoId})
	if err != nil {
		return 0, 0, err
	}
	return done.Count, done.Left, nil
}

// See sidecarRepositoryFoldersSource.
func (self *sidecarRepositoryFoldersCoreSource) reset(ctx context.Context, repoIdText string, branchKey string) error {
	repoId, err := sidecar.ParseId(repoIdText)
	refId, refErr := sidecar.ParseId(branchKey)
	if err != nil || refErr != nil {
		return &sidecarFoldersError{id: SidecarFoldersErrorGone}
	}
	_, err = sidecarRepositoryFoldersAct(ctx, self, self.settings.ContentTimeout, func(ctx context.Context, core *sidecar.Sidecar) (*struct{}, error) {
		_, err := core.ResetRepoBranch(ctx, repoId, refId, true)
		return &struct{}{}, err
	}, sidecarControlMethodEvsFoldersReset, &sidecarControlEvsFoldersParams{RepoId: repoId, RefId: &refId})
	return err
}
