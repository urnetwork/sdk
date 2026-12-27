package fillkit

import (
	"bytes"

	"github.com/urnetwork/sidecar/fill"
)

// What the system asks for (NewRequest).
const (
	// The logins and passkeys of a site, to choose one.
	RequestLogins = "logins"
	// The logins of a site that make one-time codes.
	RequestCodes = "codes"
	// One login that the person chose above the keyboard: SetLogin names it, and what is asked of it is set by SetFill.
	RequestLogin = "login"
	// A new passkey.
	RequestPasskey = "passkey"
	// An address for any text field.
	RequestText = "text"
	// Keeps a password that the person typed into a form, or that MakePassword made.
	RequestSave = "save"
	// The page that the system shows when the person has just turned filling on.
	RequestSetup = "setup"
)

// What is asked of the one login of RequestLogin.
const (
	FillPassword = "password"
	FillPasskey  = "passkey"
	FillCode     = "code"
)

// The kinds of AddService.
const (
	ServiceUrl    = fill.ServiceUrl
	ServiceDomain = fill.ServiceDomain
	ServiceApp    = fill.ServiceApp
)

// One request of the system's. Filled by its setters before a Controller takes it, and not changed after.
type Request struct {
	kindId   string
	services []fill.Service
	appName  string

	loginId string
	fillId  string

	rpId           string
	clientDataHash []byte
	// the passkeys that the site takes, none for any, and those that must not stand for a new one to be made
	allowedIds  [][]byte
	excludedIds [][]byte
	userHandle  []byte
	passkeyUser string
	es256       bool

	saveId   string
	username string
	password string
	title    string
}

func NewRequest(kindId string) *Request {
	return &Request{kindId: kindId}
}

// Who asks, as the system says: a page's address, or a domain that the app that asks is tied to.
func (self *Request) AddService(kindId string, value string) {
	self.services = append(self.services, fill.Service{Kind: kindId, Value: value})
}

// The name of the app that asks, where the system tells it.
func (self *Request) SetAppName(name string) {
	self.appName = name
}

// The login that was chosen above the keyboard, by the id that the app gave the system, and what it is to fill.
func (self *Request) SetLogin(loginId string, fillId string) {
	self.loginId, self.fillId = loginId, fillId
}

// A passkey's request: the relying party, and the hash of the client data that the browser or the system made.
func (self *Request) SetPasskey(rpId string, clientDataHash []byte) {
	self.rpId, self.clientDataHash = rpId, bytes.Clone(clientDataHash)
}

func (self *Request) AllowPasskey(passkeyId []byte) {
	self.allowedIds = append(self.allowedIds, bytes.Clone(passkeyId))
}

func (self *Request) ExcludePasskey(passkeyId []byte) {
	self.excludedIds = append(self.excludedIds, bytes.Clone(passkeyId))
}

// The account that a new passkey is for.
func (self *Request) SetPasskeyUser(userHandle []byte, userName string) {
	self.userHandle, self.passkeyUser = bytes.Clone(userHandle), userName
}

// One of the signature algorithms that the site takes for a new passkey, COSE's number.
func (self *Request) AddAlgorithm(algorithm int) {
	if algorithm == fill.PasskeyAlgorithmEs256 {
		self.es256 = true
	}
}

// What is saved: the account's name, its password, and a title where the system has one.
func (self *Request) SetSaved(username string, password string, title string) {
	self.username, self.password, self.title = username, password, title
}

// The system's own id of a form, a UUID's 16 bytes: what is saved for one form twice is one login.
func (self *Request) SetSaveId(id []byte) {
	if len(id) == len(fill.Id{}) {
		self.saveId = string(id)
	}
}

// Draws a password for a form, by the site's own password rules, "" for none. It asks nobody and keeps nothing: the system
// asks to save it once it was used. "" where none can be drawn.
func MakePassword(rules string) string {
	password, err := fill.Password(fill.DefaultPasswordSettings().WithRules(rules))
	if err != nil {
		return ""
	}
	return password
}
