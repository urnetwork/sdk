//go:build sidecar_alone

package main

// left.go -- what earlier sign-ins left on this device, as each app asks for it on the screen where nobody is signed in and has it
// erased (DESIGN.md, decision 1471). android SdkSidecarHost.kt, apple SidecarAppConnection.swift: leftData and eraseLeftData, over the
// one host that the app has or opens for it. windows SdkHost.cpp: OpenSignedOutDaemon, linux SdkHost.cpp: OpenSignedOutSidecarDaemon.

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sdk"
)

type leftAnswer struct {
	left *sdk.SidecarLeftData
	err  error
}

type leftCallback chan leftAnswer

func (self leftCallback) Result(left *sdk.SidecarLeftData, err error) {
	self <- leftAnswer{left: left, err: err}
}

// What asks for it, and closes it afterwards where it was opened for the one question.
type leftAsker struct {
	left  func(callback sdk.SidecarLeftDataCallback)
	erase func(ids *sdk.StringList, callback sdk.SidecarResultCallback)
	close func()
}

func (self *app) leftAsker() (*leftAsker, error) {
	self.stateLock.Lock()
	running, space := self.running, self.space
	self.stateLock.Unlock()
	if running != nil {
		return nil, errors.New("somebody is signed in, and the app doesn't ask")
	}
	if self.start.hostClass == "" {
		daemon := space.GetApi().OpenSidecarDaemon(space.GetAsyncLocalState().GetLocalState(), nil, sdk.DefaultSidecarDaemonSettings())
		return &leftAsker{left: daemon.LeftData, erase: daemon.EraseLeftData, close: daemon.Close}, nil
	}
	opened, err := self.openHost(nil, nil)
	if err != nil {
		return nil, err
	}
	host := opened.(*hostSidecar).host
	return &leftAsker{
		left: func(callback sdk.SidecarLeftDataCallback) { host.LeftData(space, callback) },
		erase: func(ids *sdk.StringList, callback sdk.SidecarResultCallback) {
			host.EraseLeftData(space, ids, callback)
		},
		close: func() {},
	}, nil
}

// The rows of the question.
func (self *app) leftData() (*sdk.SidecarLeftData, error) {
	asker, err := self.leftAsker()
	if err != nil {
		return nil, err
	}
	defer asker.close()
	read := make(leftCallback, 1)
	asker.left(read)
	select {
	case answer := <-read:
		return answer.left, answer.err
	case <-time.After(callTimeout):
		return nil, errors.New("what is left has not been told")
	}
}

// The red button, with the ids of the rows that the person left chosen.
func (self *app) eraseLeftData(args []json.RawMessage) (*sdk.SidecarResult, error) {
	chosen, err := argument[[]string](args)
	if err != nil {
		return nil, err
	}
	asker, err := self.leftAsker()
	if err != nil {
		return nil, err
	}
	defer asker.close()
	ids := sdk.NewStringList()
	for _, id := range *chosen {
		ids.Add(id)
	}
	erased := make(resultCallback, 1)
	asker.erase(ids, erased)
	select {
	case result := <-erased:
		return result, nil
	case <-time.After(callTimeout):
		return nil, errors.New("the erase has not answered")
	}
}
