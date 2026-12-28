//go:build !ios_extension && (!js || sidecar_page)

// CL2's project picker (QD-1857, QD-2013). The Google adapter spends the browser's redirect once, lists its
// projects, and keeps the token until the setup ends. Only an unexpired, listed choice can close a picker.

package sdk

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The open sign-in and the browser redirect, empty when the adapter's loopback received it.
type sidecarControlCloudProjectsParams struct {
	Network     string     `json:"network,omitempty"`
	SignInId    sidecar.Id `json:"sign_in_id"`
	RedirectUrl string     `json:"redirect_url,omitempty"`
}

// The app's choices on one open sign-in. Billing is absent where the cloud gave no answer.
type sidecarCloudProjects struct {
	SignInId  sidecar.Id              `json:"sign_in_id"`
	ExpiresMs int64                   `json:"expires_ms"`
	Projects  []*sidecar.CloudProject `json:"projects"`
}

// Opens Google sign-in and answers its id, expiry and the projects the person can choose, as JSON.
func (self *SidecarCloudSetup) Projects(callback SidecarBytesCallback) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarBytes, error) {
			list, err := self.projects(self.ctx())
			if err != nil {
				return &SidecarBytes{Code: sidecarCloudCodeOf(err), Message: err.Error()}, nil
			}
			data, err := json.Marshal(list)
			if err != nil {
				return nil, err
			}
			return &SidecarBytes{Ok: true, Data: data}, nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Reads the list through the same wizard that began the sign-in and retains it only for that choice.
func (self *SidecarCloudSetup) projects(ctx context.Context) (*sidecarCloudProjects, error) {
	start, redirect, err := self.openSignIn(ctx, &sidecar.CloudSignInBeginArgs{Cloud: sidecar.CloudGcp}, true)
	if err != nil {
		return nil, err
	}
	if start.Cloud != sidecar.CloudGcp || start.ExpiresMs <= self.now().UnixMilli() {
		return nil, errSidecarCloudSignInLeft
	}
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	list := &sidecarCloudProjects{SignInId: start.SignInId, ExpiresMs: start.ExpiresMs}
	if remote != nil {
		params := &sidecarControlCloudProjectsParams{
			Network: sidecarSupportNetwork(remote), SignInId: start.SignInId, RedirectUrl: redirect,
		}
		err = remote.call(ctx, sidecarControlMethodCloudProjects, params, false, &list.Projects)
	} else {
		if list.Projects, err = wizard.SignInProjects(ctx, start.SignInId, redirect); err != nil {
			// nobody can go on with it
			wizard.SignInLeave(start.SignInId)
		}
	}
	if err != nil {
		return nil, err
	}
	if list.Projects == nil {
		list.Projects = []*sidecar.CloudProject{}
	}
	now := self.now().UnixMilli()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, errSidecarCloudClosed
	}
	for id, open := range self.pickers {
		if open.ExpiresMs <= now {
			delete(self.pickers, id)
		}
	}
	if list.ExpiresMs <= now {
		return nil, errSidecarCloudSignInLeft
	}
	self.pickers[list.SignInId] = list
	return list, nil
}

// Lets go of one of Projects' open sign-ins that its person left, with the token
// it holds.
func (self *SidecarCloudSetup) leaveProjects(signInId sidecar.Id) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.pickers, signInId)
	}()
	if wizard, _, err := self.backend(); err == nil && wizard != nil {
		go wizard.SignInLeave(signInId)
	}
}

// Completes one of Projects' open sign-ins, answering the selected project alone.
func (self *SidecarCloudSetup) SignInProject(signInId *Id, project string, callback SidecarResultCallback) {
	id, requestErr := sidecarCloudStackId(signInId)
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			if requestErr != nil || project == "" {
				return sidecarCloudResultOf("", errSidecarCloudRequest), nil
			}
			if err := self.takeProject(id, project); err != nil {
				return sidecarCloudResultOf("", err), nil
			}
			answer, err := json.Marshal(map[string]string{"project": project, "redirect_url": ""})
			if err != nil {
				return nil, err
			}
			return sidecarCloudResultOf(self.finishSignIn(self.ctx(), id, string(answer))), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Checks and spends a sign-in once, leaving its picker open if the requested project is absent.
func (self *SidecarCloudSetup) takeProject(id sidecar.Id, project string) error {
	now := self.now().UnixMilli()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return errSidecarCloudClosed
	}
	list := self.pickers[id]
	if list == nil || list.ExpiresMs <= now {
		delete(self.pickers, id)
		return &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "no such sign-in is open"}
	}
	if !slices.ContainsFunc(list.Projects, func(choice *sidecar.CloudProject) bool {
		return choice != nil && choice.Id == project
	}) {
		return &sidecar.CloudError{Code: sidecar.CloudCodeInvalid, Reason: "pick a listed project"}
	}
	delete(self.pickers, id)
	return nil
}
