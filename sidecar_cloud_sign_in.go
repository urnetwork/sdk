//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_cloud_sign_in.go -- a desktop app's sign-in to the person's own cloud,
// which `ur daemon` runs (the core's daemon_cloud_sign_in.go) and whose page the
// app's launcher opens (sidecar_page_opener.go). ur keeps the verifier and the
// token; the app gets the projects.
//
// The sign-in belongs to the session that asked: it stays open until a project
// is picked, and its end ends the sign-in.

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodCloudSignIn     = "cloud.sign_in"
	sidecarControlNotifyCloudSignInPage = "cloud.sign_in.page"
)

type sidecarControlCloudSignInParams struct {
	Network          string      `json:"network,omitempty"`
	Cloud            string      `json:"cloud,omitempty"`
	StackId          sidecar.Id  `json:"stack_id"`
	ExpectedMemberId *sidecar.Id `json:"expected_member_id,omitempty"`
}

type sidecarControlCloudSignInPage struct {
	Url string `json:"url"`
}

type sidecarControlCloudSignedIn struct {
	Account   string                  `json:"account,omitempty"`
	SignInId  sidecar.Id              `json:"sign_in_id"`
	ExpiresMs int64                   `json:"expires_ms,omitempty"`
	Projects  []*sidecar.CloudProject `json:"projects,omitempty"`
}

// A sign-in in ur that waits for a project, and the session it belongs to.
type sidecarCloudRemoteSignIn struct {
	signInId sidecar.Id
	remote   sidecarBackend
	session  *sidecarRemoteSession
	end      context.CancelFunc
}

func (self *sidecarCloudRemoteSignIn) close() {
	self.end()
	self.session.close()
}

// The daemon and the app's launcher, where the app signs in to a cloud through
// them.
func (self *sidecarCloudCoreSource) signInRemote() (sidecarBackend, SidecarPageOpener, bool) {
	core, remote := self.owner.viewBackends()
	opener := self.owner.pageOpenerNow()
	return remote, opener, core == nil && remote != nil && opener != nil
}

// Runs one sign-in in ur, whose page opener opens and paged hears of. The answer's
// session is open; ctx is only the wait's.
func (self *sidecarCloudCoreSource) runSignIn(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, params *sidecarControlCloudSignInParams, paged func(open func() bool, opened bool)) (*sidecarControlCloudSignedIn, *sidecarCloudRemoteSignIn, error) {
	if self.memberId == (sidecar.Id{}) {
		return nil, nil, &sidecarCloudRefusal{id: SidecarCloudErrorOtherMember}
	}
	params.Network, params.ExpectedMemberId = sidecarSupportNetwork(remote), &self.memberId
	sessionCtx, end := context.WithCancel(self.owner.Support().ctx())
	stop := context.AfterFunc(ctx, end)
	signIn := &sidecarCloudRemoteSignIn{remote: remote, session: newSidecarRemoteSession(remote), end: end}
	kept := false
	defer func() {
		if !kept {
			signIn.close()
		}
	}()
	shown, refused := atomic.Bool{}, atomic.Bool{}
	answer := &sidecarControlCloudSignedIn{}
	err := signIn.session.callNotified(sessionCtx, sidecarControlMethodCloudSignIn, params, true, answer, func(method string, params json.RawMessage) {
		if method != sidecarControlNotifyCloudSignInPage {
			return
		}
		page := &sidecarControlCloudSignInPage{}
		if json.Unmarshal(params, page) != nil || !sidecarPageAddress(page.Url) || shown.Load() {
			// not a page to send anybody to: the sign-in ends here
			refused.Store(true)
			end()
			return
		}
		shown.Store(true)
		open := func() bool { return opener.OpenPage(page.Url) }
		paged(open, open())
	})
	switch {
	case err == nil && stop():
		kept = true
		signIn.signInId = answer.SignInId
		return answer, signIn, nil
	case ctx.Err() != nil:
		return nil, nil, errSidecarCloudLeft
	case refused.Load():
		return nil, nil, &sidecarCloudRefusal{id: SidecarCloudErrorRefused}
	case errors.Is(err, errSidecarRemoteNoMethod), sidecarRemoteParamUnknown(err):
		return nil, nil, &sidecarCloudRefusal{id: SidecarErrorUnsupported}
	case sidecarCloudCodeOf(err) != "":
		return nil, nil, sidecarCloudRefusalOf(err)
	case sidecarRemoteRefused(err) && !sidecarRemoteUnanswered(err):
		return nil, nil, &sidecarCloudRefusal{id: SidecarCloudErrorRefused}
	case !shown.Load():
		// nobody signed in anywhere yet, so nothing was made
		return nil, nil, &sidecarCloudRefusal{id: SidecarCloudErrorUnavailable}
	}
	return nil, nil, err
}

// The projects of a sign-in to Google in ur, which pickProjectRemote or
// leaveSignIn ends.
func (self *sidecarCloudCoreSource) projectsRemote(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, paged func(open func() bool, opened bool)) (*sidecarCloudProjects, error) {
	answer, signIn, err := self.runSignIn(ctx, remote, opener, &sidecarControlCloudSignInParams{Cloud: sidecar.CloudGcp}, paged)
	if err != nil {
		return nil, err
	}
	before := func() *sidecarCloudRemoteSignIn {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		before := self.remoteSignIn
		self.remoteSignIn = signIn
		return before
	}()
	if before != nil {
		before.close()
	}
	return &sidecarCloudProjects{SignInId: answer.SignInId, ExpiresMs: answer.ExpiresMs, Projects: answer.Projects}, nil
}

// Signs in to a machine that stands. ur keeps its key.
func (self *sidecarCloudCoreSource) signInToRemote(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, stackId sidecar.Id, paged func(open func() bool, opened bool)) error {
	_, signIn, err := self.runSignIn(ctx, remote, opener, &sidecarControlCloudSignInParams{StackId: stackId}, paged)
	if signIn != nil {
		signIn.close()
	}
	return err
}

// The sign-in in ur that signInId names, taken; nil where the core has it.
func (self *sidecarCloudCoreSource) takeRemoteSignIn(signInId string) *sidecarCloudRemoteSignIn {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	signIn := self.remoteSignIn
	if signIn == nil || signIn.signInId.String() != signInId {
		return nil
	}
	self.remoteSignIn = nil
	return signIn
}

// Ends signIn with the project to use, on the session it belongs to.
func (self *sidecarCloudCoreSource) pickProjectRemote(ctx context.Context, signIn *sidecarCloudRemoteSignIn, projectId string) (string, error) {
	defer signIn.close()
	answer, err := json.Marshal(map[string]string{"project": projectId, "redirect_url": ""})
	if err != nil {
		return "", err
	}
	params := &sidecarControlCloudSignInEndParams{Network: sidecarSupportNetwork(signIn.remote), SignInId: signIn.signInId, Answer: string(answer)}
	credential := &sidecar.CloudCredential{}
	if err := signIn.session.call(ctx, sidecarControlMethodCloudSignInEnd, params, false, credential); err != nil {
		return "", sidecarCloudRefusalOf(err)
	}
	return credential.Account, nil
}

// See sidecarCloudSetupViewSource.
func (self *sidecarCloudCoreSource) leaveSignIn(signInId string) {
	if signIn := self.takeRemoteSignIn(signInId); signIn != nil {
		signIn.close()
		return
	}
	if setup, err := self.setup(); err == nil {
		if id, err := sidecar.ParseId(signInId); err == nil {
			setup.leaveProjects(id)
		}
	}
}
