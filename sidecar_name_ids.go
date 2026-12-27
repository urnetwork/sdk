//go:build !ios_extension && !sidecar_page

package sdk

// The ids of a network name's screens (DESIGN-NAMES.md; DESIGN-UI.md's N1 to N6).
// An app has one text for each, name_<what>_<id>, and draws an id it doesn't
// know as the one named in the comment. Untyped, so that gomobile exports them
// on every platform.

// What ties the name to its network (SidecarNamePageSnapshot.BindingId).
const (
	SidecarNameBindingNone = ""
	// claimed with X: never "verified"
	SidecarNameBindingX = "x"
	// a person decided a case about it
	SidecarNameBindingDecision = "decision"
)

// Where a claim with X is on this device (SidecarNamePageSnapshot.StepId).
const (
	SidecarNameStepNone = ""
	// what X learns and what is kept, before X
	SidecarNameStepConsent = "consent"
	// X's address is asked for
	SidecarNameStepOpening = "opening"
	// the browser is at X
	SidecarNameStepBrowser = "browser"
	// the browser came back, and the handle is read
	SidecarNameStepChecking = "checking"
	// what a claim would do: nothing is claimed yet
	SidecarNameStepOffer    = "offer"
	SidecarNameStepClaiming = "claiming"
)

// What a claim would do (SidecarNameOffer.OutcomeId).
const (
	// nobody has the name: it is this network's at once
	SidecarNameOfferFree = "free"
	// somebody has it: they are told, and it moves on the day unless they object
	SidecarNameOfferHeld = "held"
	// a person decides, and why
	SidecarNameOfferPerson = "person"
	// this network has it already: the claim ties it to the X account
	SidecarNameOfferMine = "mine"
	// it can't be claimed with X, and why
	SidecarNameOfferNo = "no"
)

// Why (SidecarNameOffer.ReasonId, SidecarNameClaim.ReasonId,
// SidecarNameNotice.ReasonId). An unknown one is "other".
const (
	SidecarNameReasonNone = ""

	// a person decides:
	// the X account is younger than 90 days, or marked as parody
	SidecarNameReasonXNew    = "x_new"
	SidecarNameReasonXParody = "x_parody"
	// the name was claimed with another X account before
	SidecarNameReasonOtherX = "other_x"
	// another network has the name with the same X account
	SidecarNameReasonSameX = "same_x"
	// a person decided about it before, or a case about it is open
	SidecarNameReasonDecided  = "decided"
	SidecarNameReasonOpenCase = "open_case"
	// the name is a known brand's
	SidecarNameReasonBrand = "brand"
	// the holder objected
	SidecarNameReasonObjected = "objected"
	// a person of ours paused it
	SidecarNameReasonPaused = "paused"

	// it can't be claimed with X:
	// the handle makes no name: too short, or a hyphen at its edge or in the wrong place
	SidecarNameReasonShort = "short"
	SidecarNameReasonShape = "shape"
	// nobody can have the name
	SidecarNameReasonReserved = "reserved"
	// a network let go of it lately, until RetryAtMillis
	SidecarNameReasonReleased = "released"
	// this network or this X account claimed a held name in the last 30 days
	SidecarNameReasonLimit = "limit"
	// this network has a claim already
	SidecarNameReasonClaimOpen = "claim_open"
	// somebody else's claim on it waits
	SidecarNameReasonOtherClaim = "other_claim"
	// this network is restricted or suspended
	SidecarNameReasonStanding = "standing"

	// why a claim ended without the name:
	// the X account has another handle now, or is gone or suspended
	SidecarNameReasonXRenamed = "x_renamed"
	SidecarNameReasonXGone    = "x_gone"
	// X couldn't be asked for days
	SidecarNameReasonXUnread = "x_unread"
	// a person refused it
	SidecarNameReasonRefused = "refused"

	// how the name moved:
	// the holder handed it over, or nobody objected
	SidecarNameReasonHandedOver = "handed_over"
	SidecarNameReasonTime       = "time"

	SidecarNameReasonOther = "other"
)

// A claim (SidecarNameClaim.StateId, SidecarNameNotice.StateId).
const (
	// its holder can still object, until MoveAtMillis
	SidecarNameClaimWaiting = "waiting"
	// a person decides, and until then nothing moves
	SidecarNameClaimPerson = "person"
	// the name is the claimant's
	SidecarNameClaimMoved = "moved"
	// it ended by itself, and why
	SidecarNameClaimLapsed    = "lapsed"
	SidecarNameClaimCancelled = "cancelled"
	SidecarNameClaimRefused   = "refused"
)

// The public address <name>.ur.network (SidecarNameAddress.StateId).
const (
	SidecarNameAddressOff = "off"
	// published, and its first certificate is on its way
	SidecarNameAddressOpening = "opening"
	SidecarNameAddressOn      = "on"
	// it goes on until UntilMillis, and then ends for good
	SidecarNameAddressRetiring = "retiring"
	// the name's last holder still has it, until UntilMillis
	SidecarNameAddressWaiting = "waiting"
	// this name can't have one
	SidecarNameAddressNever = "never"
)

// What a case is about and who the person is in it.
const (
	SidecarNameCaseX      = "x_claim"
	SidecarNameCaseRights = "rights"
	SidecarNameCaseReport = "report"

	SidecarNameCaseRoleHolder   = "holder"
	SidecarNameCaseRoleClaimant = "claimant"
)

// Where a case is (SidecarNameCaseSnapshot.StateId).
const (
	// the claim is checked at its source; the holder isn't told yet
	SidecarNameCaseChecking = "checking"
	// something is missing, asked for in the last message, until AnswerByMillis
	SidecarNameCaseIncomplete = "incomplete"
	// the holder may answer, until AnswerByMillis
	SidecarNameCaseAnswering = "answering"
	// a person decides, by DecideByMillis
	SidecarNameCaseDeciding = "deciding"
	SidecarNameCaseDecided  = "decided"
	// another person decides the appeal
	SidecarNameCaseAppealed = "appealed"
	SidecarNameCaseClosed   = "closed"
)

// Who wrote an entry of a case, and what it is.
const (
	SidecarNameCaseByYou = "you"
	// URnetwork's people and the agent that helps them
	SidecarNameCaseByTeam = "team"
	// the other side, of whose words only the public links are shown
	SidecarNameCaseByOther = "other_side"

	SidecarNameCaseEntryOpened    = "opened"
	SidecarNameCaseEntryMessage   = "message"
	SidecarNameCaseEntryAsk       = "ask"
	SidecarNameCaseEntryNotice    = "notice"
	SidecarNameCaseEntryAnswer    = "answer"
	SidecarNameCaseEntryObjection = "objection"
	SidecarNameCaseEntryExtended  = "extended"
	SidecarNameCaseEntryWithdrawn = "withdrawn"
	SidecarNameCaseEntryFrozen    = "frozen"
	SidecarNameCaseEntryHidden    = "hidden"
	SidecarNameCaseEntryShown     = "shown"
	SidecarNameCaseEntryMoved     = "moved"
)

// The rights a claim names (SidecarNameRightsSnapshot.GroundId).
const (
	SidecarNameGroundRegistered   = "registered"
	SidecarNameGroundUnregistered = "unregistered"
	// one's own name, or a name one is known by
	SidecarNameGroundLikeness = "likeness"
)

// A decision (SidecarNameDecision.OutcomeId).
const (
	// the name goes to the claimant
	SidecarNameDecisionUpheld = "upheld"
	// the name stays where it is
	SidecarNameDecisionRefused = "refused"
	// a report: nothing is done
	SidecarNameDecisionDismissed = "dismissed"
	// a report: the holder picks another name within 7 days, or gets one
	SidecarNameDecisionRename = "rename"
	// an appeal changed the decision, and the name goes back
	SidecarNameDecisionReversed = "reversed"
)

// What a report says (SidecarNameReportSnapshot.CategoryId).
const (
	SidecarNameReportImpersonation = "impersonation"
	SidecarNameReportPhishing      = "phishing"
	SidecarNameReportHate          = "hate"
	SidecarNameReportOther         = "other"
)

// Where the person saw the name (Api.OpenSidecarNameReportViewController).
const (
	SidecarNameReportPlaceLeaderboard = "leaderboard"
	SidecarNameReportPlaceInvite      = "invite"
	SidecarNameReportPlaceShare       = "share"
	SidecarNameReportPlaceConsent     = "consent"
	SidecarNameReportPlaceMail        = "mail"
	SidecarNameReportPlaceSite        = "site"
)

// Where a form is.
const (
	SidecarNameFormWriting = "writing"
	SidecarNameFormSending = "sending"
	SidecarNameFormSent    = "sent"
)

// Why something was not done (ErrorId). An unknown one is "failed".
const (
	SidecarNameErrorNone   = ""
	SidecarNameErrorFailed = "failed"
	// no connection: nothing was sent
	SidecarNameErrorOffline = "offline"
	// the answer was lost: what became of it is read again before anything is said
	SidecarNameErrorUnknown = "unknown"
	// what was shown moved meanwhile, and is shown anew
	SidecarNameErrorChanged = "changed"
	// only an Owner or Admin
	SidecarNameErrorNotAllowed = "not_allowed"
	// the server can't send people to X now
	SidecarNameErrorXOff = "x_off"
	// the person went back at X
	SidecarNameErrorXCancelled = "x_cancelled"
	SidecarNameErrorXFailed    = "x_failed"
	// the browser came back to a device that didn't ask, or too late
	SidecarNameErrorNotStartedHere = "not_started_here"
	SidecarNameErrorExpired        = "expired"
	// a new name: not a name, taken, or the one the network has
	SidecarNameErrorNameInvalid = "name_invalid"
	SidecarNameErrorNameTaken   = "name_taken"
	SidecarNameErrorNameSame    = "name_same"
	// the claim or notice is settled
	SidecarNameErrorSettled = "settled"
	// too many: RetryAtMillis says when
	SidecarNameErrorLimit = "limit"
	// a case that isn't there, or isn't this person's
	SidecarNameErrorNoCase = "no_case"
	// a field of a form that the server can't take
	SidecarNameErrorLink    = "link"
	SidecarNameErrorEmail   = "email"
	SidecarNameErrorMissing = "missing"
	SidecarNameErrorLong    = "long"
	SidecarNameErrorTooSoon = "too_soon"
	// the network's own claim on the name is still open
	SidecarNameErrorClaimOpen = "claim_open"
	// this server has no names routes
	SidecarNameErrorUnavailable = "unavailable"
)

// The disclosures' versions that the texts of this build show. The server takes
// no claim, answer, report or appeal under an older one.
const (
	// what X learns and what is kept (name_x_*)
	SidecarNameXDisclosureVersion = 1
	// names:urnetwork, who reads what is sent about a name (name_disclosure_*)
	SidecarNamesDisclosureVersion = 1
)
