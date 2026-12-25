//go:build !sidecar_page

package sdk

// The rules for the apps' pay web views: the web view that shows the ur.io pay
// page (PaySheetUrl) or the embedded checkout bridge (CheckoutBridgeUrl) in
// the apps without a native Stripe sheet (windows, linux, the macOS
// direct-download build and the android web pay flavors).
//
// Those pages hand control back to the app in two ways: the top document
// navigates to an app link (PaySheetReturnLink, CheckoutRedirectLink), and
// the pay page posts {type: "ur-pay", status} to the host. Each app took both
// from anything in its web view: a message relayed from any frame (Stripe's
// frames, a bank's 3D Secure frame) and an app link from any document, and
// the web view loaded any page a link led to. The server confirms every
// payment, so a false "succeeded" only starts the app's confirmation poll,
// but the purchase flow belongs to the pages the app opened. So:
//
//   - a ur-pay message counts only when the top document that posts it is on
//     PayWebViewOrigin, checked for each message (IsPayWebViewMessageSource);
//   - an app link hands back only from a document on PayWebViewOrigin;
//   - a navigation is decided by PayWebViewNavigationFor: the pay pages and
//     Stripe's hosts load in the web view, a link the user follows off
//     them opens in the system browser, a payment step's own loads (a payment
//     method that goes through Stripe to the bank and back, the bank's pages)
//     keep loading, and nothing else loads: no file, content or javascript
//     url, no plain http, and no other app's link;
//   - the system browser takes only web and mail links
//     (IsPayWebViewSystemBrowserUri), never another scheme a page names.
//
// The apps keep only what is their own: which document is showing, whether a
// navigation is a link the user followed, and how to cancel it.

import (
	"net/url"
	"strings"
)

// the origin of the pages the pay web views open (PaySheetUrl,
// CheckoutBridgeUrl): the one origin whose top document may post a ur-pay
// message or hand control back
const PayWebViewOrigin = "https://ur.io"

// What a pay web view does with a navigation (PayWebViewNavigationFor).
const (
	// the web view loads it
	PayWebViewNavigationLoad = "load"
	// an app link from the pay pages: never loaded, the app takes it as the
	// pages' hand-back (PaySheetReturnLink, CheckoutRedirectLink)
	PayWebViewNavigationHandBack = "hand_back"
	// a link off the pay pages: cancelled in the web view and opened in the
	// system browser
	PayWebViewNavigationSystemBrowser = "system_browser"
	// cancelled, and opened nowhere
	PayWebViewNavigationRefuse = "refuse"
)

// the scheme of the app links the pay pages hand back with
const payWebViewAppScheme = "urnetwork"

// Stripe's hosts, which a payment step loads at the top level: 3D Secure and
// redirect authentication (hooks.stripe.com), Stripe.js (js.stripe.com),
// Checkout (checkout.stripe.com) and a redirect-based payment method's start
// (pm-redirects.stripe.com), so every host under stripe.com. Stripe's own site
// at stripe.com itself, where its terms and privacy links go, is not one. The
// windows app's PaymentWindow.h keeps the first three for the windows it
// leaves in the app.
const payWebViewStripeDomain = "stripe.com"

func isPayWebViewStripeHost(host string) bool {
	return strings.HasSuffix(host, "."+payWebViewStripeDomain)
}

// An https url's host, lowercased, when the url names a host with no user
// info and no port other than https's own; "" otherwise.
func payWebViewHttpsHost(u *url.URL) string {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return ""
	}
	if port := u.Port(); port != "" && port != "443" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func payWebViewParse(uri string) *url.URL {
	if uri == "" || strings.ContainsAny(uri, " \t\r\n\\") {
		return nil
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme == "" {
		return nil
	}
	return u
}

// True when `documentUri`, a document's url or its origin, is on
// PayWebViewOrigin: https, the host exactly, no user info, no port but 443.
func isPayWebViewOrigin(documentUri string) bool {
	origin := payWebViewParse(PayWebViewOrigin)
	return payWebViewHttpsHost(payWebViewParse(documentUri)) == payWebViewHttpsHost(origin)
}

// A document the pay flow itself shows: the pay pages, Stripe's hosts, or
// none yet ("" or a blank page).
func isPayWebViewOwnDocument(documentUri string) bool {
	switch strings.ToLower(documentUri) {
	case "", "about:blank":
		return true
	}
	if isPayWebViewOrigin(documentUri) {
		return true
	}
	return isPayWebViewStripeHost(payWebViewHttpsHost(payWebViewParse(documentUri)))
}

// True when a ur-pay message may count: the top document that posted it,
// `documentUri` (its url or its origin), is on PayWebViewOrigin. A platform
// that cannot tell which frame posted a message passes the top document and
// keeps its handler out of reach of the page's frames.
func IsPayWebViewMessageSource(documentUri string) bool {
	return isPayWebViewOrigin(documentUri)
}

// What a pay web view does with a navigation to `uri` (one of
// PayWebViewNavigation*).
//
// `documentUri` is the document the navigation starts from: the top document
// showing (its url or origin), or the frame that asked when the platform names
// it; "" before the first page. `userLink` is true for a link the user
// followed in the top document (a click or a tap, not a script's or the
// server's redirect, and not a frame's navigation of itself). A platform that
// cannot tell a frame's navigation from the top document's passes false, so a
// bank's 3D Secure frame keeps its own links.
//
//   - urnetwork:// hands back only from a document on PayWebViewOrigin;
//   - https on PayWebViewOrigin or one of Stripe's hosts loads;
//   - another https page opens in the system browser when the user followed a
//     link to it from the pay flow's own pages, and loads otherwise: a
//     redirect-based payment method goes from Stripe's host to the bank by a
//     server redirect, and the bank's pages go on from there;
//   - a plain http or mailto link the user followed opens in the system
//     browser; otherwise it is refused;
//   - about:blank and about:srcdoc load (blank windows and srcdoc frames),
//     and so do data and blob urls that are not a link the user followed (a
//     frame's own content: a platform that cannot tell a frame's navigation
//     from the top document's passes them here too);
//   - anything else is refused: file, content and javascript urls, intents,
//     and any other app's link.
func PayWebViewNavigationFor(uri string, documentUri string, userLink bool) string {
	u := payWebViewParse(uri)
	if u == nil {
		return PayWebViewNavigationRefuse
	}
	switch u.Scheme {
	case payWebViewAppScheme:
		if isPayWebViewOrigin(documentUri) {
			return PayWebViewNavigationHandBack
		}
		return PayWebViewNavigationRefuse
	case "https":
		host := payWebViewHttpsHost(u)
		if host == "" {
			// user info or a port: never one of the pay flow's pages
			if userLink {
				return PayWebViewNavigationSystemBrowser
			}
			return PayWebViewNavigationRefuse
		}
		if isPayWebViewOrigin(uri) || isPayWebViewStripeHost(host) {
			return PayWebViewNavigationLoad
		}
		if userLink && isPayWebViewOwnDocument(documentUri) {
			return PayWebViewNavigationSystemBrowser
		}
		return PayWebViewNavigationLoad
	case "http", "mailto":
		if userLink {
			return PayWebViewNavigationSystemBrowser
		}
		return PayWebViewNavigationRefuse
	case "about":
		switch strings.ToLower(uri) {
		case "about:blank", "about:srcdoc":
			return PayWebViewNavigationLoad
		}
		return PayWebViewNavigationRefuse
	case "data", "blob":
		// a frame's own content (a bank's challenge page can build one); its
		// document has no origin of its own, so it never hands back or
		// speaks for the payment, and a link to one loads nowhere
		if userLink {
			return PayWebViewNavigationRefuse
		}
		return PayWebViewNavigationLoad
	}
	return PayWebViewNavigationRefuse
}

// True when a pay web view may hand `uri` to the system browser (a link off
// the pay pages, a window a page opens): an http or https url with a host, or
// a mailto link. Any other scheme a page names (file, smb, another app's link)
// is never handed to the system.
func IsPayWebViewSystemBrowserUri(uri string) bool {
	u := payWebViewParse(uri)
	if u == nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return u.Opaque == "" && u.Hostname() != ""
	case "mailto":
		return true
	}
	return false
}
