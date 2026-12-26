//go:build sidecar_alone

package main

// beta.go -- the beta of Burner and Bot in the builds that show it: android ui/account/beta/BetaAccess.kt and SdkBetaSdk.kt,
// apple Shared/Beta. The app reads where the account stands with its plan, as it starts and as it comes to the front, and tells
// its shell. Every other build shows nothing of the beta: its person asks on our site, and the server's word opens the shell.

import (
	"errors"
	"fmt"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// The app as its beta build: another way to the device, in a test channel.
func (self start) testing() (*start, error) {
	if self.testDistribution == "" {
		return nil, errors.New("the app has no beta build")
	}
	self.testChannel, self.distribution = true, self.testDistribution
	return &self, nil
}

// The card in Account: read, ask, or leave.
func (self *app) beta(act string) (*sdk.EarlyAccessSnapshot, error) {
	if !self.start.testChannel {
		return nil, errors.New("this build shows nothing of the beta")
	}
	args := &sdk.EarlyAccessArgs{Program: sdk.EarlyAccessProgramSidecar}
	var call func(callback connect.ApiCallback[*sdk.EarlyAccessResult])
	switch api := self.space.GetApi(); act {
	case "read":
	case "ask":
		call = func(callback connect.ApiCallback[*sdk.EarlyAccessResult]) { api.EarlyAccessRequest(args, callback) }
	case "leave":
		call = func(callback connect.ApiCallback[*sdk.EarlyAccessResult]) { api.EarlyAccessLeave(args, callback) }
	default:
		return nil, fmt.Errorf("the card has no %q", act)
	}
	if call != nil {
		result, err := awaitApi(call)
		if err != nil {
			return nil, err
		}
		if result.Error != nil {
			return nil, errors.New(result.Error.Message)
		}
	}
	return self.readBeta()
}

func (self *app) readBeta() (*sdk.EarlyAccessSnapshot, error) {
	self.stateLock.Lock()
	shell := self.shell
	self.stateLock.Unlock()
	if shell == nil {
		return nil, errors.New("nobody is signed in")
	}
	signInId := shell.GetSignInId()
	plan, err := awaitApi(func(callback connect.ApiCallback[*sdk.SubscriptionBalanceResult]) {
		self.space.GetApi().SubscriptionBalance(callback)
	})
	if err != nil {
		return nil, err
	}
	// no journey's person is a guest
	stands := sdk.NewEarlyAccessSnapshot(sdk.EarlyAccessProgramSidecar, plan, false)
	switch {
	case stands.IsAdmitted():
		shell.SetBeta(sdk.SidecarShellBetaMember, signInId)
	case stands.View == sdk.EarlyAccessViewHidden:
		shell.SetBeta(sdk.SidecarShellBetaNone, signInId)
	default:
		shell.SetBeta(sdk.SidecarShellBetaOffered, signInId)
	}
	return stands, nil
}

// A page that shows only while the shell is open: the compute balance under the transfer balance, wherever that is.
type shellPage interface{ SetOn(on bool) }

// The shell's line changed: it opened or closed, for whatever reason.
func (self *app) ShellChanged() {
	go self.followShell()
}

func (self *app) followShell() {
	self.followLock.Lock()
	defer self.followLock.Unlock()
	self.stateLock.Lock()
	shell, running := self.shell, self.running
	pages := []shellPage{}
	for _, view := range self.views {
		if page, ok := view.Interface().(shellPage); ok {
			pages = append(pages, page)
		}
	}
	self.stateLock.Unlock()
	if running == nil {
		return
	}
	open := shell.IsOpen()
	running.shellIs(open)
	for _, page := range pages {
		page.SetOn(open)
	}
}
