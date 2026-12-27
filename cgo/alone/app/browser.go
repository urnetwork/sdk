//go:build sidecar_alone

package main

// browser.go -- the browser in which an app opens another company's page for a sign-in: the sheet of a phone and of the Mac (android
// AndroidConnectHost.kt, apple SidecarConnectBrowser.swift), and the person's own on Windows and Linux (windows Sidecar/Shell/Links.cpp,
// linux sidecar/ExternalLaunch.cpp). The person is asked first, and what they say is their answer to that company.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errSignInLeft = errors.New("the sign-in was left")

// the page can't be reached: a browser says so and stays open
var errNoPage = errors.New("no such page")

// The longest that a phone waits for a page, whatever the sign-in allows.
const signInTimeout = 15 * time.Minute

type browser struct {
	ask func(kind string, act string, subject string) bool
}

// Goes to address and on, until a page answers or the way leads back to the app at redirect. The answer is that address.
func (self *browser) visit(address string, redirect string) (string, error) {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "https" || !self.ask("page", "open", target.Host) {
		return "", errSignInLeft
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", errSignInLeft
	}
	back := ""
	client := &http.Client{CheckRedirect: func(next *http.Request, _ []*http.Request) error {
		if redirect != "" && strings.HasPrefix(next.URL.String(), redirect) {
			back = next.URL.String()
			return http.ErrUseLastResponse
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return "", errNoPage
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil || redirect != "" && back == "" {
		// it is somewhere else than back in the app
		return "", errNoPage
	}
	return back, nil
}

// See sdk.SidecarConnectHost. A page that comes back to the core itself is only opened.
func (self *browser) Open(requestJson string) (string, error) {
	page := &struct {
		Url           string `json:"url"`
		Redirect      string `json:"redirect_uri"`
		ExpiresMillis int64  `json:"expires_at_ms"`
	}{}
	if err := json.Unmarshal([]byte(requestJson), page); err != nil {
		return "", errSignInLeft
	}
	if page.Redirect == "" || strings.HasPrefix(page.Redirect, "http://127.0.0.1") {
		go self.visit(page.Url, "")
		return "", nil
	}
	timeout := signInTimeout
	if page.ExpiresMillis != 0 {
		timeout = min(timeout, time.Until(time.UnixMilli(page.ExpiresMillis)))
	}
	back, err := self.visit(page.Url, page.Redirect)
	if errors.Is(err, errNoPage) {
		time.Sleep(timeout)
		err = errSignInLeft
	}
	return back, err
}

// Android's account picker: a person without a Google account on the phone has nothing to pick there.
func (self *browser) Authorize(requestJson string) (string, error) { return "", errSignInLeft }

// See sdk.SidecarPageOpener.
func (self *browser) OpenPage(pageUrl string) bool {
	go self.visit(pageUrl, "")
	return true
}
