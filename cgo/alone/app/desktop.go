//go:build sidecar_alone

package main

// desktop.go -- where an app is asked from outside its own window: the menu beside a desktop's clock, and the system's sheet on
// a site's form.

import (
	"errors"
	"path/filepath"
	"reflect"

	"github.com/urnetwork/sdk"
)

// apple app/network/Shared/ViewModels/NetworkMenuStore.swift: open(api:device:readsDaemon:)
// windows app/src/App/SdkHost.cpp, and linux app/src/SdkHost.cpp: OpenNetworkMenuController
func (self *app) openMenu() (*sdk.NetworkMenuViewController, error) {
	self.stateLock.Lock()
	space, running := self.space, self.running
	self.stateLock.Unlock()
	api, local := space.GetApi(), space.GetAsyncLocalState().GetLocalState()
	switch self.start.menu {
	case "socket":
		settings := sdk.DefaultSidecarSettings()
		// the folder that the app's sandbox shares with ur
		settings.DaemonSocketDir = filepath.Join(self.config.Directory, "group")
		return api.OpenNetworkMenuViewControllerWithDaemonSettings(local, settings), nil
	case "daemon":
		return api.OpenNetworkMenuViewControllerWithDaemon(local), nil
	case "sidecar":
		if running != nil {
			if owner := running.sidecar(); owner != nil {
				return api.OpenNetworkMenuViewControllerWithSidecar(owner), nil
			}
		}
		return api.OpenNetworkMenuViewController(), nil
	}
	return nil, errors.New("this app has no menu of its own beside the clock")
}

// android autofill/AutofillBookController.kt and credential/ProviderBook.kt: the calls that the system's sheet makes
func (self *app) book(owner *sdk.Sidecar) (reflect.Value, error) {
	if !self.start.fills {
		return reflect.Value{}, errors.New("the system asks this app for no sign-in of a site")
	}
	mail := owner.GetMail()
	if mail == nil {
		return reflect.Value{}, errors.New("the app has no mail now")
	}
	return reflect.ValueOf(mail.Book()), nil
}
