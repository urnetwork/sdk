//go:build !sidecar_page

package sdk

// The Bittensor wallet-connect session helper: the protocol every app runs to
// prove it holds a Bittensor (TAO) coldkey, for sign-in (POST /auth/login and
// /auth/network-create) and for the subnet payout wallet (POST /sn/wallet),
// including the network payout consent (Api.SnNetworkConsentChallenge).
// The apps own only the wallet transport (open a page, read an extension,
// show a form); everything that decides what is signed and whether a result
// is acceptable lives here.
//
// Supported wallets (product decision 2026-10-03, UPGRADE.md §4.6):
//   - Talisman. Documented interface: the browser extension injects
//     window.injectedWeb3["talisman"] (the Polkadot.js extension API:
//     enable, accounts.get, signer.signRaw). Talisman publishes no deep link
//     or WalletConnect interface for its mobile app.
//   - TAO.com. The browser extension injects
//     window.injectedWeb3["@opentensor/bittensor-extension"], the same
//     Polkadot.js extension API (read in its Chrome Web Store package, v3.0.26,
//     not run, and not documented by TAO.com, so a page must handle it being
//     missing). Its popup has no place to sign pasted text: only a website's
//     request signs. Its iOS app publishes no interface, so manual there.
//   - WalletConnect (product decision 2026-10-04): any substrate wallet that
//     speaks WalletConnect v2 (Nova, Nightly, ...), over the polkadot
//     namespace (polkadot_signMessage) on the Bittensor finney chain.
//
// Transport per platform (BittensorWalletTransportFor):
//
//	               web            macos/windows/linux   ios/android
//	talisman       extension      browser_bridge        manual
//	taocom         extension      browser_bridge        manual
//	walletconnect  walletconnect  browser_bridge        browser_bridge
//	manual         manual         manual                manual
//
// manual is signing by hand with btcli or any wallet that can sign a pasted
// message, for the screens that offer it under its own name (ur.io). It is not
// a product, so it has no display name and is not in BittensorWalletIdList.
//
// On the apps, WalletConnect runs on the bridge page (a QR on desktop, an
// "Open wallet" deep link on a phone) with the app's configured
// WalletConnect project id (SetWalletConnectProjectId), as the pre-helper
// bridge did.
//
// browser_bridge opens https://ur.io/wallet-connect with provider=bittensor,
// the same bridge page the Solana flow opens (solana_wallet_bridge.go), in the
// system browser. One page serves both chains: it signs the text it is handed
// and calls no backend, so it works for whichever server issued the challenge.
// The page drives the wallet (an extension, or a WalletConnect pairing) and
// returns to the app on the
// app's own registered redirect link (the caller passes it: the apps keep
// their existing schemes, e.g. urnetwork://bittensor-sign-message on apple
// and the desktop apps, ur://bittensor-sign-message on android).
//
// The proof is always the same: an sr25519 signature by the coldkey over the
// exact single-use message_template issued by POST /auth/wallet-challenge
// (blockchain TAO). The server verifies it (model.UseWalletAuthChallenge);
// nothing here replaces that check. The client-side checks exist so a wrong
// result (another challenge, another purpose, a different account than the
// one the user typed, a malformed address or signature, an expired
// challenge) is refused with a precise reason before a round trip.
//
// All exported functions are pure and safe for concurrent use. A
// BittensorWalletSession is safe for concurrent use.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/urnetwork/sdk/sn/protocol"
)

const (
	BittensorWalletTalisman = "talisman"
	BittensorWalletTaoCom   = "taocom"
	// any WalletConnect v2 substrate wallet (Nova, Nightly, ...)
	BittensorWalletWalletConnect = "walletconnect"
	// signing by hand: btcli, or any wallet that can sign a pasted message
	BittensorWalletManual = "manual"
)

const (
	// the wallet's browser extension, in the same browser as the page
	BittensorWalletTransportExtension = "extension"
	// open BittensorWalletBridgeUrl in the system browser (which has the
	// extension) and receive the result on the app's redirect link
	BittensorWalletTransportBrowserBridge = "browser_bridge"
	// the user pastes the address and a signature over the challenge
	BittensorWalletTransportManual = "manual"
	// a WalletConnect v2 session run by the page itself (web)
	BittensorWalletTransportWalletConnect = "walletconnect"
)

const (
	BittensorWalletPlatformWeb     = "web"
	BittensorWalletPlatformIos     = "ios"
	BittensorWalletPlatformAndroid = "android"
	BittensorWalletPlatformMacos   = "macos"
	BittensorWalletPlatformWindows = "windows"
	BittensorWalletPlatformLinux   = "linux"
)

// Purposes, echoed through the bridge so a return reaches the flow that
// asked. "login" and "create" sign in (create = the second signature for a
// new network); "connect" proves the subnet payout wallet; "add" adds the
// wallet as a sign-in method to the signed-in network (POST /auth/add-auth);
// "consent" signs the network payout consent (SetNetworkConsentChallenge),
// and only a consent session takes one. "fleet" signs the coldkey's
// authorization of a Top 200 spot's hotkey (SetFleetAuthorization), and only a
// fleet session takes one.
// An "add" return must never reach a sign-in flow: a login or create session
// refuses it with purpose_mismatch, so it cannot sign in as the added wallet.
const (
	BittensorWalletPurposeLogin   = "login"
	BittensorWalletPurposeCreate  = "create"
	BittensorWalletPurposeConnect = "connect"
	BittensorWalletPurposeAdd     = "add"
	BittensorWalletPurposeConsent = "consent"
	BittensorWalletPurposeFleet   = "fleet"
)

const (
	BittensorWalletStateIdle           = "idle"
	BittensorWalletStateChallenge      = "challenge"
	BittensorWalletStateAwaitingWallet = "awaiting_wallet"
	BittensorWalletStateSigned         = "signed"
	BittensorWalletStateFailed         = "failed"
	BittensorWalletStateCancelled      = "cancelled"
)

// Stable codes in BittensorWalletResult.ErrorCode, for localization.
const (
	BittensorWalletErrorWallet              = "wallet_error"
	BittensorWalletErrorNotReturn           = "not_bittensor_return"
	BittensorWalletErrorNoChallenge         = "no_challenge"
	BittensorWalletErrorInvalidChallenge    = "invalid_challenge"
	BittensorWalletErrorExpired             = "challenge_expired"
	BittensorWalletErrorPurposeMismatch     = "purpose_mismatch"
	BittensorWalletErrorMessageMismatch     = "message_mismatch"
	BittensorWalletErrorInvalidAddress      = SnErrorCodeInvalidAddress
	BittensorWalletErrorAddressMismatch     = "address_mismatch"
	BittensorWalletErrorInvalidSignature    = "invalid_signature"
	BittensorWalletErrorUnsupportedWallet   = "unsupported_wallet"
	BittensorWalletErrorUnsupportedPlatform = "unsupported_platform"
	BittensorWalletErrorWrongTransport      = "wrong_transport"
	BittensorWalletErrorNotAwaiting         = "not_awaiting_wallet"
)

// The bridge page's own codes for a failure it hands back
// (?errorCode=<code>&errorMessage=<its English text>). HandleBridgeReturn
// answers such a return with ErrorCode wallet_error and passes the page's code
// on in BittensorWalletResult.BridgeErrorCode, so an app can show its own
// translation; for a code it does not know, an app shows ErrorMessage. Pages
// before these codes send errorCode=-1, which is passed on as "".
const (
	// the wallet does not offer the account of the typed address, so
	// nothing was signed
	BittensorWalletBridgeErrorAddressNotInWallet = "address_not_in_wallet"
	// a signature came back from another account than the typed one
	BittensorWalletBridgeErrorAddressMismatch = BittensorWalletErrorAddressMismatch
	// the wallet's extension (Talisman) is not in the browser
	BittensorWalletBridgeErrorExtensionNotFound = "extension_not_found"
	// the wallet shared no account with the page
	BittensorWalletBridgeErrorNoAccount = "no_account"
	// the extension has not allowed the page to use an account: the user
	// rejected or closed its connect window, holds no account in it, removed
	// the site from its connected sites, or a connect request is still open
	BittensorWalletBridgeErrorExtensionNotAuthorized = "extension_not_authorized"
	// the user declined the connection or the signature in the wallet
	BittensorWalletBridgeErrorUserRejected = "user_rejected"
	// the WalletConnect pairing or request expired before the wallet answered
	BittensorWalletBridgeErrorWalletConnectExpired = "walletconnect_expired"
	// the page has no WalletConnect project id
	BittensorWalletBridgeErrorWalletConnectUnavailable = "walletconnect_unavailable"
	// the page was opened without the parameters it needs
	BittensorWalletBridgeErrorInvalidRequest = "invalid_request"
	// any other failure; the page's text says what
	BittensorWalletBridgeErrorWallet = BittensorWalletErrorWallet

	// the errorCode of pages before these codes: no code
	bittensorWalletBridgeErrorLegacy = "-1"
)

const (
	// The page both chains' bridges open; provider=bittensor selects this flow.
	BittensorWalletBridgeUrl = "https://ur.io/wallet-connect"
	// the Polkadot.js extension api name Talisman injects under
	// window.injectedWeb3
	BittensorTalismanInjectedName = "talisman"
	// the name TAO.com's extension injects there (its package name)
	BittensorTaoComInjectedName = "@opentensor/bittensor-extension"
	// the app name shown by the extension's authorization prompt
	BittensorWalletDappName = "URnetwork"

	bittensorChallengeHeader = "Sign in to URnetwork"
	// the server's challenge lifetime when the result omits expires_in
	bittensorChallengeDefaultExpiresInSeconds = 300
	// sr25519 signatures are 64 bytes
	bittensorSignatureByteCount = 64
	// a consent hand-back's bound: Chromium drops an external-protocol url
	// longer than 2,048 characters
	bittensorConsentReturnMaxLength = 1500
)

const (
	// the WalletConnect polkadot-namespace chain id of Bittensor finney
	// (CAIP-13: the first 32 hex characters of the genesis hash)
	BittensorWalletConnectChain  = "polkadot:2f0555cc76fc2840a25a6ea3b9637146"
	BittensorWalletConnectMethod = "polkadot_signMessage"
)

// BittensorWalletIdList returns the supported wallet ids in display order.
func BittensorWalletIdList() *StringList {
	walletIds := NewStringList()
	walletIds.Add(BittensorWalletTalisman)
	walletIds.Add(BittensorWalletTaoCom)
	walletIds.Add(BittensorWalletWalletConnect)
	return walletIds
}

// BittensorWalletDisplayName is the wallet's product name ("" if unknown).
// Product names are not translated.
func BittensorWalletDisplayName(walletId string) string {
	switch walletId {
	case BittensorWalletTalisman:
		return "Talisman"
	case BittensorWalletTaoCom:
		return "TAO.com"
	case BittensorWalletWalletConnect:
		return "WalletConnect"
	default:
		return ""
	}
}

// BittensorWalletInjectedName is the window.injectedWeb3 key of the wallet's
// extension, or "" when it has none.
func BittensorWalletInjectedName(walletId string) string {
	switch walletId {
	case BittensorWalletTalisman:
		return BittensorTalismanInjectedName
	case BittensorWalletTaoCom:
		return BittensorTaoComInjectedName
	default:
		return ""
	}
}

// BittensorWalletTransportFor picks the transport for a wallet on a
// platform. Returns "" for an unknown wallet or platform.
func BittensorWalletTransportFor(walletId string, platform string) string {
	switch walletId {
	case BittensorWalletTalisman, BittensorWalletTaoCom, BittensorWalletWalletConnect, BittensorWalletManual:
	default:
		return ""
	}
	var mobile bool
	switch platform {
	case BittensorWalletPlatformWeb, BittensorWalletPlatformMacos, BittensorWalletPlatformWindows, BittensorWalletPlatformLinux:
	case BittensorWalletPlatformIos, BittensorWalletPlatformAndroid:
		mobile = true
	default:
		return ""
	}
	switch {
	case walletId == BittensorWalletManual:
		return BittensorWalletTransportManual
	case platform == BittensorWalletPlatformWeb:
		if walletId == BittensorWalletWalletConnect {
			return BittensorWalletTransportWalletConnect
		}
		return BittensorWalletTransportExtension
	case !mobile:
		return BittensorWalletTransportBrowserBridge
	case walletId == BittensorWalletWalletConnect:
		// WalletConnect pairs on the bridge page, which deep links to the
		// wallet app
		return BittensorWalletTransportBrowserBridge
	default:
		// Talisman and TAO.com have no extension on a phone and document no
		// mobile deep link
		return BittensorWalletTransportManual
	}
}

// BittensorChallengeMessage is a parsed /auth/wallet-challenge
// message_template.
type BittensorChallengeMessage struct {
	Challenge string
	// unix seconds
	Timestamp int64
}

// ParseBittensorChallengeMessage checks the message is exactly the server's
// three LF-separated lines (header, "Challenge: ", "Timestamp: "), the same
// rule as the server's parser. A CRLF, an extra line or a <Bytes> wrapper is
// refused: the server would reject a signature over it.
func ParseBittensorChallengeMessage(message string) (*BittensorChallengeMessage, error) {
	lines := strings.Split(message, "\n")
	if len(lines) != 3 ||
		lines[0] != bittensorChallengeHeader ||
		!strings.HasPrefix(lines[1], "Challenge: ") ||
		!strings.HasPrefix(lines[2], "Timestamp: ") {
		return nil, fmt.Errorf("%s: not a wallet challenge message", BittensorWalletErrorInvalidChallenge)
	}
	challenge := strings.TrimPrefix(lines[1], "Challenge: ")
	if challenge == "" {
		return nil, fmt.Errorf("%s: empty challenge", BittensorWalletErrorInvalidChallenge)
	}
	timestamp, err := strconv.ParseInt(strings.TrimPrefix(lines[2], "Timestamp: "), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s: bad timestamp", BittensorWalletErrorInvalidChallenge)
	}
	return &BittensorChallengeMessage{
		Challenge: challenge,
		Timestamp: timestamp,
	}, nil
}

// BittensorSignRawData is the signRaw / polkadot_signMessage `data` for a
// message: its UTF-8 bytes as 0x-prefixed lowercase hex. With type "bytes"
// the extension wraps it in <Bytes>…</Bytes> before signing, which the
// server accepts; the message submitted is always the unwrapped text.
func BittensorSignRawData(message string) string {
	return "0x" + hex.EncodeToString([]byte(message))
}

// NormalizeBittensorSignature returns the signature as 0x + 128 lowercase hex
// characters, or "" when it holds no 64-byte hex signature. Accepts what wallets
// and btcli print: with or without 0x, either case, surrounding whitespace, a
// line break inside it (btcli 9 breaks it at the terminal's width), and btcli's
// labels or --json output around it.
func NormalizeBittensorSignature(signature string) string {
	var hexText strings.Builder
	for _, token := range strings.FieldsFunc(signature, isBittensorSignatureSeparator) {
		if strings.HasPrefix(token, "0x") || strings.HasPrefix(token, "0X") {
			token = token[2:]
		}
		if _, err := hex.DecodeString(token + token); err == nil {
			hexText.WriteString(token)
		}
	}
	raw, err := hex.DecodeString(hexText.String())
	if err != nil || len(raw) != bittensorSignatureByteCount {
		return ""
	}
	return "0x" + hex.EncodeToString(raw)
}

// What separates a signature from what is around it in a paste.
func isBittensorSignatureSeparator(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("\"'`,:;=(){}[]", r)
}

// BittensorSignRequest is what the extension transport passes to
// injectedWeb3[InjectedName].enable(DappName) and then signer.signRaw, or
// what the web walletconnect transport sends as Method on Chain with params
// { address, message: Data }.
type BittensorSignRequest struct {
	WalletId     string
	InjectedName string
	DappName     string
	// walletconnect transport only
	Chain  string
	Method string
	// the account to sign with; "" = the extension's first account
	Address string
	// signRaw { address, data, type }
	Data string
	Type string
}

// BittensorWalletProof is a signed challenge ready to submit.
type BittensorWalletProof struct {
	WalletId string
	Purpose  string
	// ss58, prefix 42
	Address string
	// the issued message_template, byte for byte
	Message string
	// 0x + 128 hex
	Signature string
}

// WalletAuthArgs is the wallet_auth object for /auth/login,
// /auth/network-create and /auth/add-auth.
func (self *BittensorWalletProof) WalletAuthArgs() *WalletAuthArgs {
	return &WalletAuthArgs{
		PublicKey:  self.Address,
		Signature:  self.Signature,
		Message:    self.Message,
		Blockchain: TAO,
	}
}

// BittensorWalletResult is the outcome of handing a wallet result to the
// session: a Proof, or an ErrorCode (BittensorWalletError*) with a detail
// message. ErrorMessage carries the wallet's own text for wallet_error.
type BittensorWalletResult struct {
	Proof        *BittensorWalletProof
	ErrorCode    string
	ErrorMessage string
	// for a wallet_error from the bridge page, the page's code for the
	// failure (BittensorWalletBridgeError*); "" when the page sent none
	BridgeErrorCode string
}

func (self *BittensorWalletResult) Ok() bool {
	return self.Proof != nil && self.ErrorCode == ""
}

// BittensorWalletReturn is the parsed query of a bridge hand-back:
// ?address&signature&message&purpose&wallet on success,
// ?errorCode&errorMessage[&purpose] on failure, where errorCode is a
// BittensorWalletBridgeError* code (-1 from pages before the codes).
type BittensorWalletReturn struct {
	Address      string
	Signature    string
	Message      string
	Purpose      string
	WalletId     string
	ErrorCode    string
	ErrorMessage string
}

// ParseBittensorWalletReturn parses a bridge hand-back uri that starts with
// redirectLink (scheme, host and path compared case-insensitively for the
// scheme and host). The page builds the query with URLSearchParams, so "+"
// is a space.
func ParseBittensorWalletReturn(uri string, redirectLink string) (*BittensorWalletReturn, error) {
	values, err := parseBittensorWalletReturnValues(uri, redirectLink)
	if err != nil {
		return nil, err
	}
	return &BittensorWalletReturn{
		Address:      values.Get("address"),
		Signature:    values.Get("signature"),
		Message:      values.Get("message"),
		Purpose:      values.Get("purpose"),
		WalletId:     values.Get("wallet"),
		ErrorCode:    values.Get("errorCode"),
		ErrorMessage: values.Get("errorMessage"),
	}, nil
}

// The query of a hand-back on redirectLink.
func parseBittensorWalletReturnValues(uri string, redirectLink string) (url.Values, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorNotReturn, err)
	}
	r, err := url.Parse(redirectLink)
	if err != nil || r.Scheme == "" {
		return nil, fmt.Errorf("%s: bad redirect link", BittensorWalletErrorNotReturn)
	}
	if !strings.EqualFold(u.Scheme, r.Scheme) ||
		!strings.EqualFold(u.Host, r.Host) ||
		strings.TrimSuffix(u.Path, "/") != strings.TrimSuffix(r.Path, "/") {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorNotReturn, uri)
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorNotReturn, err)
	}
	return values, nil
}

// BittensorWalletSession runs one proof: pick a wallet, take a challenge,
// hand the wallet's answer back, get a proof or a precise refusal. One
// session per challenge; a new attempt is a new session (the server
// consumes each challenge once).
//
// Flow:
//
//	session := NewBittensorWalletSession(wallet, platform, purpose, redirectLink)
//	api.AuthWalletChallenge(session.ChallengeArgs(typedAddress), ...)
//	session.SetChallenge(result, nowMillis)
//	switch session.Transport():
//	case extension:      req := session.SignRequest(); ...signRaw...; session.HandleSignature(addr, sig, now)
//	case browser_bridge: open session.BridgeUrl(); on return session.HandleBridgeReturn(uri, now)
//	case manual:         show session.Message(); session.HandleSignature(typedAddr, pastedSig, now)
//
// Times are passed in (unix millis) so the expiry rule is deterministic.
type BittensorWalletSession struct {
	walletId     string
	platform     string
	transport    string
	purpose      string
	redirectLink string

	stateLock              sync.Mutex
	walletConnectProjectId string
	state                  string
	expectedAddress        string
	message                string
	expiresAtMillis        int64
	// a consent session's hand-back token, fresh for each challenge
	bridgeState string
	proof       *BittensorWalletProof
	errorCode   string
}

// NewBittensorWalletSession checks the wallet, platform and purpose.
// redirectLink is the app's registered hand-back link (only the
// browser_bridge transport uses it).
func NewBittensorWalletSession(walletId string, platform string, purpose string, redirectLink string) (*BittensorWalletSession, error) {
	transport := BittensorWalletTransportFor(walletId, BittensorWalletPlatformWeb)
	if transport == "" {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorUnsupportedWallet, walletId)
	}
	transport = BittensorWalletTransportFor(walletId, platform)
	if transport == "" {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorUnsupportedPlatform, platform)
	}
	switch purpose {
	case BittensorWalletPurposeLogin, BittensorWalletPurposeCreate, BittensorWalletPurposeConnect, BittensorWalletPurposeAdd, BittensorWalletPurposeConsent, BittensorWalletPurposeFleet:
	default:
		return nil, fmt.Errorf("unknown purpose: %s", purpose)
	}
	if transport == BittensorWalletTransportBrowserBridge {
		r, err := url.Parse(redirectLink)
		if err != nil || r.Scheme == "" {
			return nil, fmt.Errorf("the browser bridge needs a redirect link")
		}
	}
	return &BittensorWalletSession{
		walletId:     walletId,
		platform:     platform,
		transport:    transport,
		purpose:      purpose,
		redirectLink: redirectLink,
		state:        BittensorWalletStateIdle,
	}, nil
}

func (self *BittensorWalletSession) WalletId() string {
	return self.walletId
}

func (self *BittensorWalletSession) Platform() string {
	return self.platform
}

func (self *BittensorWalletSession) Transport() string {
	return self.transport
}

func (self *BittensorWalletSession) Purpose() string {
	return self.purpose
}

func (self *BittensorWalletSession) State() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state
}

// ErrorCode is the code of the last refusal ("" if none).
func (self *BittensorWalletSession) ErrorCode() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.errorCode
}

// Message is the challenge text to sign ("" before SetChallenge). Manual
// entry shows it for the user to sign elsewhere.
func (self *BittensorWalletSession) Message() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.message
}

// ExpiresAtMillis is when the challenge expires (0 before SetChallenge).
func (self *BittensorWalletSession) ExpiresAtMillis() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.expiresAtMillis
}

// Proof is the accepted proof (nil until signed).
func (self *BittensorWalletSession) Proof() *BittensorWalletProof {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.proof
}

// ChallengeArgs is the /auth/wallet-challenge request. A non-empty
// expectedAddress (the address the user typed) binds the challenge to it on
// the server, and the session then refuses any other signing account.
func (self *BittensorWalletSession) ChallengeArgs(expectedAddress string) *AuthWalletChallengeArgs {
	expectedAddress = strings.TrimSpace(expectedAddress)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.expectedAddress = expectedAddress
	args := &AuthWalletChallengeArgs{
		Blockchain: TAO,
		Purpose:    self.purpose,
	}
	if expectedAddress != "" {
		args.WalletAddress = expectedAddress
	}
	return args
}

// SetChallenge takes the /auth/wallet-challenge result. The message must be
// a well-formed challenge; the expiry is nowMillis + expires_in. A consent or
// fleet session refuses it: each signs only its own message. A cancelled session
// takes no late challenge.
func (self *BittensorWalletSession) SetChallenge(result *AuthWalletChallengeResult, nowMillis int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == BittensorWalletStateCancelled {
		return fmt.Errorf("%s: the session was cancelled", BittensorWalletErrorNotAwaiting)
	}
	if self.handsBackByToken() {
		self.failWithLock(BittensorWalletErrorPurposeMismatch)
		return fmt.Errorf("%s: a %s session signs no sign-in challenge", BittensorWalletErrorPurposeMismatch, self.purpose)
	}
	if result == nil || result.Error != nil || result.MessageTemplate == "" {
		self.failWithLock(BittensorWalletErrorNoChallenge)
		return fmt.Errorf("%s: the server did not return a challenge", BittensorWalletErrorNoChallenge)
	}
	if _, err := ParseBittensorChallengeMessage(result.MessageTemplate); err != nil {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return err
	}
	expiresIn := result.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = bittensorChallengeDefaultExpiresInSeconds
	}
	self.message = result.MessageTemplate
	self.expiresAtMillis = nowMillis + expiresIn*1000
	self.proof = nil
	self.errorCode = ""
	self.state = BittensorWalletStateChallenge
	return nil
}

// SetNetworkConsentChallenge takes an Api.SnNetworkConsentChallenge result,
// for a consent session only. The message must be a network consent statement
// that names the result's coldkey: it is kept verbatim and the signing
// account is bound to the statement's coldkey. The expiry counts from receipt,
// for the statement's own lifetime (expires_at - issued_at), as a login's
// does, so the device clock does not matter. A cancelled session takes no late
// challenge.
func (self *BittensorWalletSession) SetNetworkConsentChallenge(result *SnNetworkConsentChallengeResult, nowMillis int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == BittensorWalletStateCancelled {
		return fmt.Errorf("%s: the session was cancelled", BittensorWalletErrorNotAwaiting)
	}
	if self.purpose != BittensorWalletPurposeConsent {
		self.failWithLock(BittensorWalletErrorPurposeMismatch)
		return fmt.Errorf("%s: a %s session signs no network consent", BittensorWalletErrorPurposeMismatch, self.purpose)
	}
	if result == nil {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return fmt.Errorf("%s: no network consent challenge", BittensorWalletErrorInvalidChallenge)
	}
	statement, err := decodeSnNetworkConsentStatement(result.Message)
	if err != nil {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return fmt.Errorf("%s: %w", BittensorWalletErrorInvalidChallenge, err)
	}
	address := strings.TrimSpace(result.ColdkeySs58)
	coldkey, err := snColdkeyBytes(address)
	if err != nil {
		self.failWithLock(BittensorWalletErrorInvalidAddress)
		return fmt.Errorf("%s: %s", BittensorWalletErrorInvalidAddress, address)
	}
	if coldkey != statement.Coldkey {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return fmt.Errorf("%s: the network consent names another coldkey than %s", BittensorWalletErrorInvalidChallenge, address)
	}
	// the address is the statement's coldkey: one key has one prefix-42 form
	self.expectedAddress = address
	self.message = result.Message
	self.expiresAtMillis = nowMillis + (statement.ExpiresAt-statement.IssuedAt)*1000
	self.bridgeState = rand.Text()
	self.proof = nil
	self.errorCode = ""
	self.state = BittensorWalletStateChallenge
	return nil
}

// How long a fleet session waits for the wallet. The authorization has no expiry of
// its own, and a wallet on another device takes its user a while.
const bittensorFleetAuthorizationLifetime = 30 * time.Minute

// SetFleetAuthorization takes SnFleetClaimSnapshot's WalletMessage and WalletAddress,
// for a fleet session only. The message must be a fleet hotkey authorization that
// names the address as its coldkey: it is kept verbatim and only that account may
// sign. A cancelled session takes no late message.
func (self *BittensorWalletSession) SetFleetAuthorization(message string, coldkeySs58 string, nowMillis int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == BittensorWalletStateCancelled {
		return fmt.Errorf("%s: the session was cancelled", BittensorWalletErrorNotAwaiting)
	}
	if self.purpose != BittensorWalletPurposeFleet {
		self.failWithLock(BittensorWalletErrorPurposeMismatch)
		return fmt.Errorf("%s: a %s session signs no fleet authorization", BittensorWalletErrorPurposeMismatch, self.purpose)
	}
	authorization, err := protocol.ParseFleetHotkeyAuthorization(message)
	if err != nil {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return fmt.Errorf("%s: %w", BittensorWalletErrorInvalidChallenge, err)
	}
	address := strings.TrimSpace(coldkeySs58)
	coldkey, err := snColdkeyBytes(address)
	if err != nil {
		self.failWithLock(BittensorWalletErrorInvalidAddress)
		return fmt.Errorf("%s: %s", BittensorWalletErrorInvalidAddress, address)
	}
	if coldkey != authorization.Coldkey {
		self.failWithLock(BittensorWalletErrorInvalidChallenge)
		return fmt.Errorf("%s: the authorization names another coldkey than %s", BittensorWalletErrorInvalidChallenge, address)
	}
	self.expectedAddress = address
	self.message = message
	self.expiresAtMillis = nowMillis + bittensorFleetAuthorizationLifetime.Milliseconds()
	self.bridgeState = rand.Text()
	self.proof = nil
	self.errorCode = ""
	self.state = BittensorWalletStateChallenge
	return nil
}

// Whether the session's message goes to the bridge page in the fragment and comes back
// as its hash with the session's token: a consent and a fleet authorization, which say
// more about a network than a server log should keep.
func (self *BittensorWalletSession) handsBackByToken() bool {
	return self.purpose == BittensorWalletPurposeConsent || self.purpose == BittensorWalletPurposeFleet
}

// SetWalletConnectProjectId sets the app's WalletConnect Cloud project id,
// passed to the bridge page as wc_project_id for the walletconnect wallet
// ("" = the page's own configured id).
func (self *BittensorWalletSession) SetWalletConnectProjectId(projectId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.walletConnectProjectId = strings.TrimSpace(projectId)
}

// SignRequest is the extension transport's signRaw request, or the web
// walletconnect transport's polkadot_signMessage request. It moves the
// session to awaiting_wallet.
func (self *BittensorWalletSession) SignRequest() (*BittensorSignRequest, error) {
	if self.transport != BittensorWalletTransportExtension && self.transport != BittensorWalletTransportWalletConnect {
		return nil, fmt.Errorf("%s: %s", BittensorWalletErrorWrongTransport, self.transport)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.message == "" {
		return nil, fmt.Errorf("%s: no challenge", BittensorWalletErrorNoChallenge)
	}
	self.state = BittensorWalletStateAwaitingWallet
	request := &BittensorSignRequest{
		WalletId:     self.walletId,
		InjectedName: BittensorWalletInjectedName(self.walletId),
		DappName:     BittensorWalletDappName,
		Address:      self.expectedAddress,
		Data:         BittensorSignRawData(self.message),
		Type:         "bytes",
	}
	if self.transport == BittensorWalletTransportWalletConnect {
		request.Chain = BittensorWalletConnectChain
		request.Method = BittensorWalletConnectMethod
	}
	return request, nil
}

// BridgeUrl is the ur.io page the browser_bridge transport opens:
//
//	https://ur.io/wallet-connect?provider=bittensor&method=signMessage
//	  &wallet=<id>&message=<text>&purpose=<purpose>&redirect_link=<link>
//	  [&address=<expected ss58>] [&wc_project_id=<id>, walletconnect only]
//
// `wallet` makes the page use only that wallet's extension. A consent or fleet
// session's message goes in the fragment, which never reaches a server, as
// the unpadded base64url (RFC 4648 §5) of its exact bytes, with the session's
// hand-back token in the query:
//
//	https://ur.io/wallet-connect?provider=bittensor&method=signMessage
//	  &wallet=<id>&purpose=<consent|fleet>&redirect_link=<link>&address=<coldkey>
//	  &state=<token> [&wc_project_id=<id>]#message=<base64url>
//
// It moves the session to awaiting_wallet.
func (self *BittensorWalletSession) BridgeUrl() (string, error) {
	if self.transport != BittensorWalletTransportBrowserBridge {
		return "", fmt.Errorf("%s: %s", BittensorWalletErrorWrongTransport, self.transport)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.message == "" {
		return "", fmt.Errorf("%s: no challenge", BittensorWalletErrorNoChallenge)
	}
	values := url.Values{}
	values.Set("provider", "bittensor")
	values.Set("method", "signMessage")
	values.Set("wallet", self.walletId)
	values.Set("purpose", self.purpose)
	values.Set("redirect_link", self.redirectLink)
	if self.expectedAddress != "" {
		values.Set("address", self.expectedAddress)
	}
	if self.walletId == BittensorWalletWalletConnect && self.walletConnectProjectId != "" {
		values.Set("wc_project_id", self.walletConnectProjectId)
	}
	self.state = BittensorWalletStateAwaitingWallet
	if self.handsBackByToken() {
		values.Set("state", self.bridgeState)
		return BittensorWalletBridgeUrl + "?" + values.Encode() + "#message=" + base64.RawURLEncoding.EncodeToString([]byte(self.message)), nil
	}
	values.Set("message", self.message)
	return BittensorWalletBridgeUrl + "?" + values.Encode(), nil
}

// IsReturn reports whether uri is a hand-back on this session's redirect
// link (for routing an incoming url to the session).
func (self *BittensorWalletSession) IsReturn(uri string) bool {
	if self.redirectLink == "" {
		return false
	}
	_, err := ParseBittensorWalletReturn(uri, self.redirectLink)
	return err == nil
}

// HandleBridgeReturn checks a browser_bridge hand-back; a session of another
// transport refuses it, as HandleSignature refuses a bridge session. A return
// for another purpose is refused without changing the session (it belongs to
// another flow). A failure the page hands back is wallet_error, with the
// page's text and its BittensorWalletBridgeError* code. A consent or fleet
// session takes only its own hand-back (handleTokenReturn).
func (self *BittensorWalletSession) HandleBridgeReturn(uri string, nowMillis int64) *BittensorWalletResult {
	if self.transport != BittensorWalletTransportBrowserBridge {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorWrongTransport, ErrorMessage: self.transport}
	}
	if self.handsBackByToken() {
		return self.handleTokenReturn(uri, nowMillis)
	}
	r, err := ParseBittensorWalletReturn(uri, self.redirectLink)
	if err != nil {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotReturn, ErrorMessage: err.Error()}
	}
	if r.Purpose != "" && r.Purpose != self.purpose {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorPurposeMismatch, ErrorMessage: r.Purpose}
	}
	if r.ErrorCode != "" || r.ErrorMessage != "" {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.state != BittensorWalletStateAwaitingWallet {
			return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotAwaiting}
		}
		self.failWithLock(BittensorWalletErrorWallet)
		bridgeErrorCode := r.ErrorCode
		if bridgeErrorCode == bittensorWalletBridgeErrorLegacy {
			bridgeErrorCode = ""
		}
		return &BittensorWalletResult{
			ErrorCode:       BittensorWalletErrorWallet,
			ErrorMessage:    r.ErrorMessage,
			BridgeErrorCode: bridgeErrorCode,
		}
	}
	if r.Purpose == "" {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorPurposeMismatch}
	}
	if r.WalletId != "" && r.WalletId != self.walletId {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorUnsupportedWallet, ErrorMessage: r.WalletId}
	}
	return self.accept(r.Address, r.Signature, r.Message, true, nowMillis)
}

// A consent or fleet hand-back names the session's token (state) and the SHA-256 of the
// message, never the message, in at most bittensorConsentReturnMaxLength
// characters:
//
//	<redirect_link>?address=<coldkey>&signature=<hex>&purpose=<purpose>
//	  &state=<token>&message_sha256=<64 lowercase hex> [&wallet=<id>]
//	<redirect_link>?errorCode=<code>&purpose=<purpose>&state=<token>
//
// Only a return of this attempt, with its token, ends the waiting session: any
// other is refused and the session keeps waiting, so an opener of the app's
// link cannot end it. No text from a return is passed on, and only a known
// BittensorWalletBridgeError* code. The proof's message is the session's own.
func (self *BittensorWalletSession) handleTokenReturn(uri string, nowMillis int64) *BittensorWalletResult {
	values, err := parseBittensorWalletReturnValues(uri, self.redirectLink)
	if err != nil || bittensorConsentReturnMaxLength < len(uri) {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotReturn}
	}
	if values.Get("purpose") != self.purpose {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorPurposeMismatch}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state != BittensorWalletStateAwaitingWallet {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotAwaiting}
	}
	if values.Get("state") != self.bridgeState || values.Has("message") {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotReturn}
	}
	if values.Has("errorCode") || values.Has("errorMessage") {
		self.failWithLock(BittensorWalletErrorWallet)
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorWallet, BridgeErrorCode: bittensorWalletKnownBridgeError(values.Get("errorCode"))}
	}
	if self.expiresAtMillis <= nowMillis {
		self.failWithLock(BittensorWalletErrorExpired)
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorExpired}
	}
	messageSha256 := sha256.Sum256([]byte(self.message))
	if values.Get("message_sha256") != hex.EncodeToString(messageSha256[:]) {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorMessageMismatch}
	}
	if values.Get("address") != self.expectedAddress {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorAddressMismatch}
	}
	if walletId := values.Get("wallet"); walletId != "" && walletId != self.walletId {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorUnsupportedWallet}
	}
	signature := NormalizeBittensorSignature(values.Get("signature"))
	if signature == "" {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorInvalidSignature}
	}
	self.proof = &BittensorWalletProof{
		WalletId:  self.walletId,
		Purpose:   self.purpose,
		Address:   self.expectedAddress,
		Message:   self.message,
		Signature: signature,
	}
	self.errorCode = ""
	self.state = BittensorWalletStateSigned
	return &BittensorWalletResult{Proof: self.proof}
}

// The bridge page's code when it is one of BittensorWalletBridgeError*, else "".
func bittensorWalletKnownBridgeError(code string) string {
	switch code {
	case BittensorWalletBridgeErrorAddressNotInWallet,
		BittensorWalletBridgeErrorAddressMismatch,
		BittensorWalletBridgeErrorExtensionNotFound,
		BittensorWalletBridgeErrorNoAccount,
		BittensorWalletBridgeErrorExtensionNotAuthorized,
		BittensorWalletBridgeErrorUserRejected,
		BittensorWalletBridgeErrorWalletConnectExpired,
		BittensorWalletBridgeErrorWalletConnectUnavailable,
		BittensorWalletBridgeErrorInvalidRequest,
		BittensorWalletBridgeErrorWallet:
		return code
	default:
		return ""
	}
}

// HandleSignature checks an extension signRaw result or a manual entry
// (typed address, pasted signature) against the issued challenge.
func (self *BittensorWalletSession) HandleSignature(address string, signature string, nowMillis int64) *BittensorWalletResult {
	if self.transport == BittensorWalletTransportBrowserBridge {
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorWrongTransport, ErrorMessage: self.transport}
	}
	return self.accept(address, signature, "", false, nowMillis)
}

// Cancel abandons the session; a late return is then refused.
func (self *BittensorWalletSession) Cancel() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == BittensorWalletStateSigned {
		return
	}
	self.state = BittensorWalletStateCancelled
}

func (self *BittensorWalletSession) accept(address string, signature string, returnedMessage string, checkMessage bool, nowMillis int64) *BittensorWalletResult {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	fail := func(code string, detail string) *BittensorWalletResult {
		self.failWithLock(code)
		return &BittensorWalletResult{ErrorCode: code, ErrorMessage: detail}
	}

	switch self.state {
	case BittensorWalletStateAwaitingWallet:
	case BittensorWalletStateChallenge:
		// manual entry needs no wallet hop
		if self.transport != BittensorWalletTransportManual {
			return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotAwaiting}
		}
	case BittensorWalletStateFailed:
		// manual entry may be corrected and retried against the same challenge
		if self.transport != BittensorWalletTransportManual || self.message == "" {
			return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotAwaiting}
		}
	default:
		return &BittensorWalletResult{ErrorCode: BittensorWalletErrorNotAwaiting}
	}
	if self.message == "" {
		return fail(BittensorWalletErrorNoChallenge, "")
	}
	if self.expiresAtMillis <= nowMillis {
		return fail(BittensorWalletErrorExpired, "")
	}
	// the bridge echoes the message it signed; it must be the one issued
	if checkMessage && returnedMessage != self.message {
		return fail(BittensorWalletErrorMessageMismatch, "")
	}
	address = strings.TrimSpace(address)
	if !ValidateSs58(address) {
		return fail(BittensorWalletErrorInvalidAddress, address)
	}
	if self.expectedAddress != "" && address != self.expectedAddress {
		return fail(BittensorWalletErrorAddressMismatch, address)
	}
	normalizedSignature := NormalizeBittensorSignature(signature)
	if normalizedSignature == "" {
		return fail(BittensorWalletErrorInvalidSignature, "")
	}
	self.proof = &BittensorWalletProof{
		WalletId:  self.walletId,
		Purpose:   self.purpose,
		Address:   address,
		Message:   self.message,
		Signature: normalizedSignature,
	}
	self.errorCode = ""
	self.state = BittensorWalletStateSigned
	return &BittensorWalletResult{Proof: self.proof}
}

func (self *BittensorWalletSession) failWithLock(code string) {
	self.errorCode = code
	self.state = BittensorWalletStateFailed
}
