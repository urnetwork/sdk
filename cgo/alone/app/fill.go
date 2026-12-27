//go:build sidecar_alone

package main

// fill.go -- what an iPhone, an iPad and a Mac have for filling in other apps: a folder that the app shares with its AutoFill
// extension, the system's switch, a key of the chip whose every use asks the person, and the system's list of suggestions. The
// extension is the released library (fillkit), which knows the app by that folder and those keys alone. apple
// app/network/Shared/Sidecar/Core/SidecarFillHost.swift and app/fill/FillViewController.swift.

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/fillkit"
)

// See sdk.SidecarFillHost.
type fillHost struct {
	*keyStore
	folder string
	ask    func(kind string, act string, subject string) bool
}

// The names in the vault of what isn't one of the app's secrets.
const (
	fillSwitchName      = "fill switch"
	fillUnlockName      = "fill unlock key"
	fillSuggestionsName = "fill suggestions"
)

func newFillHost(directory string, ask func(kind string, act string, subject string) bool) (*fillHost, error) {
	keys, err := newKeyStore(filepath.Join(directory, "fill-keys"))
	folder := filepath.Join(directory, "fill")
	return &fillHost{keyStore: keys, folder: folder, ask: ask}, errors.Join(err, os.MkdirAll(folder, 0o700))
}

func (self *fillHost) Folder() string { return self.folder }

func (self *fillHost) SystemStatus() string {
	if _, err := os.Stat(self.path(fillSwitchName)); err != nil {
		return sdk.SidecarFillSystemOff
	}
	return sdk.SidecarFillSystemOn
}

// The system asks its own question, and the person answers.
func (self *fillHost) TurnOn() {
	if self.ask("fill", "turn_on", "") {
		self.put(fillSwitchName, []byte("on"))
	}
}

func (self *fillHost) unlockKey() *ecdh.PrivateKey {
	encoded, err := os.ReadFile(self.path(fillUnlockName))
	if err != nil {
		return nil
	}
	key, err := x509.ParseECPrivateKey(encoded)
	if err != nil {
		return nil
	}
	private, err := key.ECDH()
	if err != nil {
		return nil
	}
	return private
}

func (self *fillHost) UnlockKey(create bool) []byte {
	private := self.unlockKey()
	if private == nil && create {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil
		}
		encoded, err := x509.MarshalECPrivateKey(key)
		if err != nil || self.put(fillUnlockName, encoded) != nil {
			return nil
		}
		private = self.unlockKey()
	}
	if private == nil {
		return nil
	}
	return private.PublicKey().Bytes()
}

func (self *fillHost) RemoveUnlockKey() bool {
	err := os.Remove(self.path(fillUnlockName))
	return err == nil || errors.Is(err, os.ErrNotExist)
}

type fillSuggestion struct {
	KindId    string `json:"kind_id"`
	LoginId   string `json:"login_id"`
	Origin    string `json:"origin"`
	RpId      string `json:"rp_id"`
	PasskeyId []byte `json:"passkey_id"`
	Label     string `json:"label"`
}

func (self *fillHost) SetIdentities(identities *sdk.SidecarFillIdentityList) bool {
	suggestions := []*fillSuggestion{}
	for i := range identities.Len() {
		each := identities.Get(i)
		suggestions = append(suggestions, &fillSuggestion{KindId: each.KindId, LoginId: each.LoginId, Origin: each.Origin, RpId: each.RpId, PasskeyId: each.PasskeyId, Label: each.Label})
	}
	encoded, err := json.Marshal(suggestions)
	return err == nil && self.put(fillSuggestionsName, encoded) == nil
}

func (self *fillHost) suggestions() []*fillSuggestion {
	suggestions := []*fillSuggestion{}
	if encoded, err := os.ReadFile(self.path(fillSuggestionsName)); err == nil {
		json.Unmarshal(encoded, &suggestions)
	}
	return suggestions
}

// The extension's half of the key: each use asks the person, once for each request.
type fillKey struct {
	host     *fillHost
	unlocked bool
}

func (self *fillKey) PublicKey() []byte { return self.host.UnlockKey(false) }

func (self *fillKey) SharedSecret(peer []byte) *fillkit.Unlocked {
	private := self.host.unlockKey()
	if private == nil {
		return fillkit.NewUnlocked(fillkit.UnlockNoKey, nil)
	}
	if !self.unlocked && !self.host.ask("unlock", "fill", "") {
		return fillkit.NewUnlocked(fillkit.UnlockCanceled, nil)
	}
	self.unlocked = true
	public, err := ecdh.P256().NewPublicKey(peer)
	if err != nil {
		return fillkit.NewUnlocked(fillkit.UnlockFailed, nil)
	}
	secret, err := private.ECDH(public)
	if err != nil {
		return fillkit.NewUnlocked(fillkit.UnlockFailed, nil)
	}
	return fillkit.NewUnlocked(fillkit.UnlockOk, secret)
}

// What the system asks the extension, and what the person does on its page.
type fillArgs struct {
	KindId string `json:"kind_id"`
	// the site's address, or for a passkey its relying party
	Url            string   `json:"url"`
	RpId           string   `json:"rp_id"`
	ClientDataHash []byte   `json:"client_data_hash"`
	LoginId        string   `json:"login_id"`
	FillId         string   `json:"fill_id"`
	AllowPasskeys  [][]byte `json:"allow_passkeys"`
	UserHandle     []byte   `json:"user_handle"`
	UserName       string   `json:"user_name"`
	// the account of the row that the person takes, "" for the only one
	Account string `json:"account"`
	// the person makes a new login on the page, in place of taking one
	SignUp bool `json:"sign_up"`
}

type fillAnswer struct {
	StateId string   `json:"state_id"`
	EmptyId string   `json:"empty_id"`
	Rows    []string `json:"rows"`
	// what the system was answered, nil where the page ended without
	Outcome *fillkit.Outcome `json:"outcome"`
}

// The system starts the extension above a form, and the person goes through its page.
func (self *app) fill(args []json.RawMessage) (any, error) {
	asked, err := argument[fillArgs](args)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	host, app := self.autoFill, self.host
	self.stateLock.Unlock()
	if host == nil {
		return nil, errors.New("the system asks this app for no sign-in of a site")
	}
	if host.SystemStatus() != sdk.SidecarFillSystemOn {
		return nil, errors.New("the person hasn't turned Burner on in the system's settings, so the system starts no extension")
	}
	request := fillkit.NewRequest(asked.KindId)
	if asked.Url != "" {
		request.AddService(fillkit.ServiceUrl, asked.Url)
	}
	if asked.LoginId != "" {
		request.SetLogin(asked.LoginId, asked.FillId)
	}
	if asked.RpId != "" {
		request.SetPasskey(asked.RpId, asked.ClientDataHash)
	}
	for _, id := range asked.AllowPasskeys {
		request.AllowPasskey(id)
	}
	if asked.UserName != "" {
		request.SetPasskeyUser(asked.UserHandle, asked.UserName)
		request.AddAlgorithm(-7)
	}
	stamp, _ := base64.StdEncoding.DecodeString(host.GetSecret(sdk.SidecarFillSecretShared).ValueBase64)
	page := fillkit.NewController(host.folder, stamp, &fillKey{host: host}, request)
	defer page.Close()
	page.Start()
	answer, err := walkFillPage(page, asked)
	if err == nil && app != nil && answer.Outcome != nil && answer.Outcome.KindId != fillkit.OutcomeCanceled {
		// the extension's word to the app that something may have been saved
		app.FillChanged()
	}
	return answer, err
}

func walkFillPage(page *fillkit.Controller, asked *fillArgs) (*fillAnswer, error) {
	confirmed, listed, placed := false, false, false
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		now := page.GetSnapshot()
		answer := &fillAnswer{StateId: now.StateId, EmptyId: now.EmptyId, Rows: []string{}, Outcome: now.Outcome}
		for i := range now.Rows.Len() {
			answer.Rows = append(answer.Rows, now.Rows.Get(i).Detail)
		}
		switch now.StateId {
		case fillkit.StateDone:
			return answer, nil
		case fillkit.StateLocked:
			if !now.Unlocking {
				// the person said no
				return answer, nil
			}
		case fillkit.StateNotSetUp, fillkit.StateNoSite, fillkit.StateUnsupported:
			return answer, nil
		case fillkit.StateList:
			switch {
			case listed:
			case asked.SignUp && now.CanSignUp:
				listed = true
				page.SignUp()
			case asked.SignUp || now.EmptyId != fillkit.EmptyNone:
				return answer, nil
			default:
				for i := range now.Rows.Len() {
					if row := now.Rows.Get(i); asked.Account == "" && now.Rows.Len() == 1 || asked.Account != "" && row.Detail == asked.Account {
						listed = true
						page.Choose(row.Id)
						break
					}
				}
				if !listed {
					return answer, nil
				}
			}
		case fillkit.StateSignUp, fillkit.StatePasskey, fillkit.StateSave:
			if now.StateId == fillkit.StatePasskey && asked.Account != "" && !placed {
				// the login that the passkey goes into
				placed = true
				for i := range now.Rows.Len() {
					if row := now.Rows.Get(i); row.Detail == asked.Account {
						page.Choose(row.Id)
					}
				}
				continue
			}
			if now.CanConfirm && !confirmed {
				confirmed = true
				page.Confirm()
			}
		}
	}
	return nil, errors.New("the extension's page stands still")
}

func (self *app) fillSuggestions() (any, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.autoFill == nil {
		return nil, errors.New("this system shows no suggestions of the app's")
	}
	return self.autoFill.suggestions(), nil
}
