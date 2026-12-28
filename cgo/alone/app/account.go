//go:build sidecar_alone

package main

// account.go -- what an app does with a page's answer itself: the end of the sign-in to a Team, and the API keys, whose pages call
// Api and have no controller (android ui/account/ApiKeysViewModel.kt, apple Main/Account/ApiKeys/ApiKeysStore.swift, windows
// ApiKeysPage.cpp, linux ApiKeysPage.cpp).

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sdk"
)

// Hears that this sign-in's Team is over for the person, who left it or closed it.
type teamEnd chan string

func (self teamEnd) TeamLeft(networkId string) {
	self.end(networkId)
}

func (self teamEnd) TeamDeleted(networkId string) {
	self.end(networkId)
}

func (self teamEnd) end(networkId string) {
	select {
	case self <- networkId:
	default:
	}
}

func (self teamEnd) forget() {
	select {
	case <-self:
	default:
	}
}

// The network whose sign-in the app has to end now, or ended.
func (self teamEnd) take() (any, error) {
	select {
	case networkId := <-self:
		return networkId, nil
	case <-time.After(callTimeout):
		return nil, errors.New("the app hasn't heard that the Team is over")
	}
}

// Create API key, with the name that the person typed: the whole answer, which has the key itself this once.
func (self *app) createApiKey(args []json.RawMessage) (any, error) {
	name, err := argument[string](args)
	if err != nil {
		return nil, err
	}
	return awaitApi(func(callback connect.ApiCallback[*sdk.CreateApiKeyResult]) {
		self.space.GetApi().CreateApiKey(&sdk.CreateApiKeyArgs{Name: *name}, callback)
	})
}

func (self *app) apiKeys() (any, error) {
	return awaitApi(func(callback connect.ApiCallback[*sdk.ListApiKeysResult]) { self.space.GetApi().ListApiKeys(callback) })
}

func (self *app) deleteApiKey(args []json.RawMessage) (any, error) {
	id, err := argument[sdk.Id](args)
	if err != nil {
		return nil, err
	}
	return awaitApi(func(callback connect.ApiCallback[*sdk.DeleteApiKeyResult]) {
		self.space.GetApi().DeleteApiKey(&sdk.DeleteApiKeyArgs{Id: id}, callback)
	})
}
