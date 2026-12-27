//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_projects_source.go -- the Team's projects of one Sidecar's
// member, from its core or its daemon, which hold them to the same rules: only a
// person asks, takes a question back, shows a repository or ends access.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

type sidecarTeamProjectsSourceSettings struct {
	// How often the projects are read again while they are shown, for what no
	// event tells of: each read has the device look for news of its team, too.
	RefreshInterval time.Duration
	ReadTimeout     time.Duration
	// How long an act is waited for. The person reads what a sheet asks and confirms it within that time, for which the
	// sheet itself gives them two minutes, and ending access lands in the network's log then.
	ActTimeout time.Duration
}

func defaultSidecarTeamProjectsSourceSettings() *sidecarTeamProjectsSourceSettings {
	return &sidecarTeamProjectsSourceSettings{
		RefreshInterval: 30 * time.Second,
		ReadTimeout:     30 * time.Second,
		ActTimeout:      180 * time.Second,
	}
}

// See sidecarTeamProjectsSource.
type sidecarTeamProjectsCoreSource struct {
	owner    *Sidecar
	settings *sidecarTeamProjectsSourceSettings
}

// The Team's projects as the person signed in to api sees them. It ends with
// Close, or with the Sidecar.
func (self *Sidecar) OpenTeamProjectsViewController(api *Api) *SidecarTeamProjectsViewController {
	return newSidecarTeamProjectsViewController(self.ctx, &sidecarTeamProjectsCoreSource{owner: self, settings: defaultSidecarTeamProjectsSourceSettings()},
		newSidecarViewMember(self, api), defaultSidecarTeamProjectsSettings())
}

// The daemon's calls, and their params as far as an app sends them.
const (
	sidecarControlMethodDirectoryProjects  = "directory.projects"
	sidecarControlMethodDirectoryAsk       = "directory.request"
	sidecarControlMethodDirectoryCancel    = "directory.cancel"
	sidecarControlMethodDirectoryShow      = "directory.announce"
	sidecarControlMethodDirectoryHide      = "directory.revoke"
	sidecarControlMethodDirectoryAccessEnd = "directory.access.end"
)

// Asks for what people wrote, the projects' names among it.
const sidecarControlTeamProjectsInclude = "include"

type sidecarControlTeamProjectsParams struct {
	Network   string      `json:"network,omitempty"`
	RepoId    *sidecar.Id `json:"repo_id,omitempty"`
	Untrusted string      `json:"untrusted"`
}

type sidecarControlTeamProjectsReply struct {
	Projects []*sidecar.TeamProject `json:"projects"`
}

type sidecarControlTeamProjectAskParams struct {
	Network            string `json:"network,omitempty"`
	Target             string `json:"target"`
	Role               string `json:"role"`
	Reason             string `json:"reason,omitempty"`
	GrantExpiresMillis int64  `json:"grant_expires_millis"`
	LifetimeMillis     int64  `json:"lifetime_millis"`
}

type sidecarControlTeamProjectCancelParams struct {
	Network string     `json:"network,omitempty"`
	Id      sidecar.Id `json:"id"`
}

type sidecarControlTeamProjectRepoParams struct {
	Network     string      `json:"network,omitempty"`
	RepoId      sidecar.Id  `json:"repo_id"`
	DisplayName string      `json:"display_name,omitempty"`
	Subject     *sidecar.Id `json:"subject,omitempty"`
}

// The Sidecar's events, as the projects hear those that can change them.
type sidecarTeamProjectsHears func()

func (self sidecarTeamProjectsHears) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventState, sidecar.SidecarEventAccessRequest, sidecar.SidecarEventAccessDecided:
		self()
	}
}

// See sidecarTeamProjectsSource.
func (self *sidecarTeamProjectsCoreSource) follow(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	events := self.owner.AddEventListener(sidecarTeamProjectsHears(changed))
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

// The projects that are shown, or the one of repoId.
func (self *sidecarTeamProjectsCoreSource) projects(ctx context.Context, repoId *sidecar.Id) ([]*sidecar.TeamProject, error) {
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return core.TeamProjects(ctx, &sidecar.TeamProjectsArgs{RepoId: repoId})
	case remote != nil:
		reply, err := sidecarDaemonCall[sidecarControlTeamProjectsReply](ctx, remote, sidecarControlMethodDirectoryProjects, false, func(network string) any {
			return &sidecarControlTeamProjectsParams{Network: network, RepoId: repoId, Untrusted: sidecarControlTeamProjectsInclude}
		})
		if err != nil {
			return nil, sidecarRemoteKnown(err, sidecar.ErrDirectoryNone)
		}
		return reply.Projects, nil
	}
	return nil, errSidecarViewUnavailable
}

// See sidecarTeamProjectsSource. The repository that is open is read where the Team has no list too: whom its owner gave
// access is theirs to see and to end.
func (self *sidecarTeamProjectsCoreSource) read(ctx context.Context, pageId string) (*sidecarTeamProjectsReading, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	reading := &sidecarTeamProjectsReading{}
	shown, err := self.projects(ctx, nil)
	if err != nil && !(pageId != "" && errors.Is(err, sidecar.ErrDirectoryNone)) {
		return nil, self.readError(err)
	}
	for _, project := range shown {
		if project != nil {
			reading.projects = append(reading.projects, sidecarTeamProjectFactOf(project))
		}
	}
	if pageId == "" {
		return reading, nil
	}
	repoId, err := sidecar.ParseId(pageId)
	if err != nil {
		return reading, nil
	}
	own, err := self.projects(ctx, &repoId)
	if err != nil {
		return nil, self.readError(err)
	}
	for _, project := range own {
		if project != nil && project.RepoId == repoId {
			reading.page = sidecarTeamProjectFactOf(project)
		}
	}
	return reading, nil
}

func (self *sidecarTeamProjectsCoreSource) readError(err error) error {
	switch {
	case sidecarGitMissing(err):
		// a daemon of an earlier version
		return errSidecarViewNotBuilt()
	case errors.Is(err, sidecar.ErrDirectoryNone), errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return errSidecarViewUnavailable
	case self.owner.GetState() == sidecarRemoteStateOffline:
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

func sidecarTeamProjectIdText(id sidecar.Id) string {
	if id == (sidecar.Id{}) {
		return ""
	}
	return id.String()
}

func sidecarTeamProjectAccessOf(role protocol.RepoGrantRole) string {
	switch role {
	case protocol.RepoGrantRole_REPO_GRANT_ROLE_READER:
		return sidecarAccessLook
	case protocol.RepoGrantRole_REPO_GRANT_ROLE_WRITER:
		return sidecarAccessChange
	case protocol.RepoGrantRole_REPO_GRANT_ROLE_DEPOSIT:
		return sidecarAccessDeposit
	}
	return ""
}

func sidecarTeamProjectFactOf(project *sidecar.TeamProject) *sidecarTeamProjectFact {
	fact := &sidecarTeamProjectFact{
		repoId: project.RepoId.String(), name: sidecarViewLine(project.Name), description: sidecarShownText(project.Description),
		shown: project.Shown, offered: project.Offered, memberId: sidecarTeamProjectIdText(project.MemberId),
		personName: sidecarViewLine(project.MemberName), deviceName: sidecarViewLine(project.DeviceName),
		own: project.Own, open: project.Open, read: project.Read, write: project.Write, mayRead: project.MayRead, mayWrite: project.MayWrite,
		named: project.Named, untilMillis: project.UntilMillis, admin: project.Admin,
	}
	if request := project.Request; request != nil {
		fact.request = &sidecarTeamProjectRequest{
			id: request.RequestId.String(), state: string(request.State), accessId: sidecarTeamProjectAccessOf(protocol.RepoGrantRole(request.Role)),
			answerUntilMillis: request.NotAfterMillis, accessUntilMillis: request.AccessUntilMillis, landing: request.Landing, mine: request.Mine,
		}
	}
	for _, access := range project.Access {
		if access == nil {
			continue
		}
		fact.access = append(fact.access, &SidecarTeamProjectAccess{
			Key: access.Subject.String(), MemberId: sidecarTeamProjectIdText(access.MemberId), PersonName: sidecarViewLine(access.MemberName),
			DeviceName: sidecarViewLine(access.DeviceName), OneDevice: !access.SubjectIsMember,
			AccessId: sidecarTeamProjectAccessOf(access.Role), UntilMillis: access.ExpiresMillis,
		})
	}
	return fact
}

// Makes one act of the person's: over the core, or as the daemon's method.
func (self *sidecarTeamProjectsCoreSource) act(
	ctx context.Context,
	onCore func(ctx context.Context, core *sidecar.Sidecar) error,
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return sidecarTeamProjectActError(onCore(ctx, core), false)
	case remote != nil:
		_, err := sidecarDaemonCall[struct{}](ctx, remote, method, confirmed, paramsOf)
		return sidecarTeamProjectActError(sidecarRemoteKnown(err, sidecarTeamProjectKnownErrors...), sidecarRemoteUnanswered(err))
	}
	return &sidecarTeamProjectError{id: SidecarTeamProjectErrorOff}
}

// The refusals that a screen has words for, which a daemon answers by their text.
var sidecarTeamProjectKnownErrors = []error{
	sidecar.ErrDirectoryNone, sidecar.ErrDirectoryPrivateNeedsDirectory, sidecar.ErrDirectoryRequestLimit, sidecar.ErrDirectoryRequestsClosed,
	sidecar.ErrDirectoryRequestTarget, sidecar.ErrDirectoryRequestUnknown, sidecar.ErrDirectoryRequestDecided,
	sidecar.ErrRepoAccessUnknown, sidecar.ErrRepoAccessGone, sidecar.ErrRepoAccessAdmin, sidecar.ErrDirectoryRepoRight,
	sidecar.ErrSidecarActPending,
}

// What a screen says of an act's error. unanswered is whether a daemon may have done it without an answer.
func sidecarTeamProjectActError(err error, unanswered bool) error {
	is := func(errs ...error) bool {
		for _, each := range errs {
			if errors.Is(err, each) {
				return true
			}
		}
		return false
	}
	id := SidecarTeamProjectErrorFailed
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrDirectoryNone, sidecar.ErrDirectoryPrivateNeedsDirectory):
		id = SidecarTeamProjectErrorOff
	case is(sidecar.ErrDirectoryRequestLimit):
		id = SidecarTeamProjectErrorLimit
	case is(sidecar.ErrDirectoryRequestsClosed):
		id = SidecarTeamProjectErrorClosed
	case is(sidecar.ErrDirectoryRequestTarget, sidecar.ErrDirectoryRequestUnknown, sidecar.ErrDirectoryRequestDecided, sidecar.ErrRepoAccessUnknown, sidecar.ErrRepoAccessGone):
		id = SidecarTeamProjectErrorGone
	case is(sidecar.ErrRepoAccessAdmin, sidecar.ErrDirectoryRepoRight):
		id = SidecarTeamProjectErrorElsewhere
	case sidecarSaveKeyReason(err) != "":
		id = SidecarTeamProjectErrorNotConfirmed
	case is(errSidecarRemoteNotSent):
		id = SidecarTeamProjectErrorOffline
	case unanswered, is(sidecar.ErrSidecarActPending, context.DeadlineExceeded):
		id = SidecarTeamProjectErrorUnsure
	}
	return &sidecarTeamProjectError{id: id, cause: err}
}

// See sidecarTeamProjectsSource. The question ends with the time it asks for, so a yes always gives some.
func (self *sidecarTeamProjectsCoreSource) ask(ctx context.Context, asking sidecarTeamProjectAsking) error {
	repoId, err := sidecar.ParseId(asking.repoId)
	if err != nil || asking.hours <= 0 {
		return &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
	}
	role := protocol.RepoGrantRole_REPO_GRANT_ROLE_READER
	if asking.accessId == sidecarAccessChange {
		role = protocol.RepoGrantRole_REPO_GRANT_ROLE_WRITER
	}
	untilMillis := sidecarAccessUntil(asking.hours, time.Now())
	lifetime := min(time.Duration(asking.hours)*time.Hour, sidecar.DirectoryRequestDefaultExpiry)
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		client := core.Directory()
		if client == nil {
			return sidecar.ErrDirectoryNone
		}
		_, err := client.Request(ctx, &sidecar.DirectoryRequestAsk{
			Target: &protocol.RequestTarget{RepoId: repoId.Bytes()}, Role: uint32(role), GrantExpiresMillis: untilMillis,
			NotAfter: lifetime, Reason: asking.reason, FiledBy: sidecar.DirectoryFiledByPerson,
		})
		return err
	}, sidecarControlMethodDirectoryAsk, true, func(network string) any {
		return &sidecarControlTeamProjectAskParams{
			Network: network, Target: "repo:" + repoId.String(), Role: sidecarTeamProjectAccessOf(role), Reason: asking.reason,
			GrantExpiresMillis: untilMillis, LifetimeMillis: lifetime.Milliseconds(),
		}
	})
}

// See sidecarTeamProjectsSource.
func (self *sidecarTeamProjectsCoreSource) takeBack(ctx context.Context, requestId string) error {
	id, err := sidecar.ParseId(requestId)
	if err != nil {
		return &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		client := core.Directory()
		if client == nil {
			return sidecar.ErrDirectoryNone
		}
		return client.Cancel(ctx, id)
	}, sidecarControlMethodDirectoryCancel, false, func(network string) any {
		return &sidecarControlTeamProjectCancelParams{Network: network, Id: id}
	})
}

// See sidecarTeamProjectsSource.
func (self *sidecarTeamProjectsCoreSource) setShown(ctx context.Context, repoId string, name string, shown bool) error {
	id, err := sidecar.ParseId(repoId)
	if err != nil {
		return &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
	}
	if !shown {
		return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
			client := core.Directory()
			if client == nil {
				return sidecar.ErrDirectoryNone
			}
			_, err := client.RevokeRepo(ctx, &sidecar.DirectoryRevokeArgs{RepoId: id, Confirmed: true})
			return err
		}, sidecarControlMethodDirectoryHide, true, func(network string) any {
			return &sidecarControlTeamProjectRepoParams{Network: network, RepoId: id}
		})
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		_, err := core.AnnounceRepoToTeam(ctx, &sidecar.DirectoryRepoAnnounceArgs{RepoId: id, DisplayName: name, Confirmed: true})
		return err
	}, sidecarControlMethodDirectoryShow, true, func(network string) any {
		return &sidecarControlTeamProjectRepoParams{Network: network, RepoId: id, DisplayName: name}
	})
}

// See sidecarTeamProjectsSource.
func (self *sidecarTeamProjectsCoreSource) endAccess(ctx context.Context, repoId string, subjectId string) error {
	id, err := sidecar.ParseId(repoId)
	subject, subjectErr := sidecar.ParseId(subjectId)
	if err != nil || subjectErr != nil {
		return &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
	}
	return self.act(ctx, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.EndRepoAccess(ctx, &sidecar.RepoAccessEndArgs{
			RepoId: id, Subject: subject, Confirmed: true, Check: sidecarStandingCheckOf(ctx, self.owner),
		})
	}, sidecarControlMethodDirectoryAccessEnd, true, func(network string) any {
		return &sidecarControlTeamProjectRepoParams{Network: network, RepoId: id, Subject: &subject}
	})
}
