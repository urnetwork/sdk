//go:build sidecar_alone

package main

// left.go -- what earlier sign-ins left on this device, as each app offers to erase it on the screen where nobody is signed in
// (DESIGN.md, decision 1471): the sdk's own page, over the one host that the app has or opens for it. android LeftData.kt, apple
// LeftData.swift, windows LeftDataPane.cpp, linux account/LeftData.cpp.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/urnetwork/sdk"
)

// How long the person looks for the offer, which has no sign for "nothing": it only reads this device.
const leftLook = 10 * time.Second

func (self *app) openLeft() (*sdk.SidecarLeftDataViewController, error) {
	self.stateLock.Lock()
	running, space := self.running, self.space
	self.stateLock.Unlock()
	if running != nil {
		return nil, errors.New("somebody is signed in, and the app doesn't ask")
	}
	var page *sdk.SidecarLeftDataViewController
	if self.desktop != nil {
		page = self.desktop.OpenLeftDataViewController()
	} else {
		opened, err := self.openHost(nil, nil)
		if err != nil {
			return nil, err
		}
		page = opened.(*hostSidecar).host.OpenLeftDataViewController(space)
	}
	page.Start()
	return page, nil
}

func awaitLeft(page *sdk.SidecarLeftDataViewController, wait time.Duration, states ...string) *sdk.SidecarLeftDataSnapshot {
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if shown := page.GetSnapshot(); slices.Contains(states, shown.StateId) || !time.Now().Before(end) {
			return shown
		}
	}
}

// The offer with its rows, or an empty one for nothing.
func (self *app) leftData() (*sdk.SidecarLeftDataSnapshot, error) {
	page, err := self.openLeft()
	if err != nil {
		return nil, err
	}
	defer page.Close()
	return awaitLeft(page, leftLook, sdk.SidecarLeftDataOffer, sdk.SidecarLeftDataOffersUrLogout), nil
}

// The question, with the rows of these ids alone left chosen, and its red button: what the page says at the end.
func (self *app) eraseLeftData(args []json.RawMessage) (*sdk.SidecarLeftDataSnapshot, error) {
	chosen, err := argument[[]string](args)
	if err != nil {
		return nil, err
	}
	page, err := self.openLeft()
	if err != nil {
		return nil, err
	}
	defer page.Close()
	awaitLeft(page, leftLook, sdk.SidecarLeftDataOffer)
	page.Ask()
	asked := awaitLeft(page, leftLook, sdk.SidecarLeftDataAsked)
	if asked.StateId != sdk.SidecarLeftDataAsked {
		return nil, fmt.Errorf("the app doesn't ask what goes: %q", asked.StateId)
	}
	for i := range asked.Rows.Len() {
		row := asked.Rows.Get(i)
		page.Choose(row.Id, slices.Contains(*chosen, row.Id))
	}
	page.Erase()
	return awaitLeft(page, callTimeout, sdk.SidecarLeftDataErased, sdk.SidecarLeftDataFailed), nil
}
