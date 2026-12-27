//go:build sidecar_alone

package main

// connect.go -- a sign-in at another company, as each app has it done in the person's own browser, and the private values that a
// person types for an agent. The browser isn't the app's and isn't here: the app only says which page it opens, as a prompt of
// the kind browserAsk, and the person does there what they do (../service_test.go).

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/urnetwork/sdk"
)

// The kind of the prompt that is a page in the person's browser. Its Act is the page's address, which no log gets.
const browserAsk = "browser"

// Where a page comes back by itself, to the core in the same device.
const connectLoopback = "http://127.0.0.1"

var errConnectLeft = errors.New("the sign-in was left")

type connectPage struct {
	Url         string `json:"url"`
	RedirectUri string `json:"redirect_uri"`
}

// A phone's and the Mac's: android sidecar/AndroidConnectHost.kt, apple Shared/Sidecar/Core/SidecarConnectBrowser.swift
type connectBrowser struct {
	app *app
}

func (self *connectBrowser) Open(requestJson string) (string, error) {
	page := &connectPage{}
	if err := json.Unmarshal([]byte(requestJson), page); err != nil || !strings.HasPrefix(page.Url, "https://") {
		return "", errConnectLeft
	}
	if page.RedirectUri == "" || strings.HasPrefix(page.RedirectUri, connectLoopback) {
		self.app.openPage(page.Url)
		return "", nil
	}
	answer := self.app.prompt(browserAsk, page.Url, "")
	back, err := argument[string](answer.Args)
	if err != nil || !answer.Yes || !strings.HasPrefix(*back, page.RedirectUri) {
		return "", errConnectLeft
	}
	return *back, nil
}

// The phone's own list of accounts, which a phone without Google Play services hasn't, and Apple's systems neither.
func (self *connectBrowser) Authorize(string) (string, error) { return "", errConnectLeft }

// Windows' and Linux's: windows Sidecar/Host/SidecarHost.cpp, linux sidecar/Host.cpp: OpenSignInPagesOf
type pageOpener struct {
	app *app
}

func (self *pageOpener) OpenPage(pageUrl string) bool {
	self.app.openPage(pageUrl)
	return true
}

// Hands a page to the person's browser, and doesn't wait for what they do there.
func (self *app) openPage(address string) {
	go self.prompt(browserAsk, address, "")
}

// One value of the person's for an agent's call, in the order of the dialog's fields. A saved one is only confirmed, and has none.
type privateValue struct {
	Value  string `json:"value"`
	ForRun bool   `json:"for_run"`
	Save   bool   `json:"save"`
}

// Submit in the dialog for a private value. android ui/settings/privacy/SecurePrompt.kt, apple
// Main/Sidecar/Privacy/HumanInputController.swift, windows and linux PrivateInput.cpp
func (self *app) submitPrivate(request *Request) (any, error) {
	target, err := self.target(request)
	if err != nil {
		return nil, err
	}
	dialog, ok := target.Interface().(*sdk.SidecarHumanInputViewController)
	if !ok || len(request.Args) != 2 {
		return nil, fmt.Errorf("%s takes no private value", target.Type())
	}
	version, err := argument[int64](request.Args[:1])
	if err != nil {
		return nil, err
	}
	values, err := argument[[]privateValue](request.Args[1:])
	if err != nil {
		return nil, err
	}
	inputs := sdk.NewSidecarPrivateInputs()
	defer inputs.Close()
	for _, value := range *values {
		if err := inputs.Add([]byte(value.Value), value.ForRun, value.Save); err != nil {
			return nil, err
		}
	}
	return true, dialog.Submit(*version, inputs)
}
