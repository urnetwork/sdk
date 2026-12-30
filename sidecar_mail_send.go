//go:build !ios_extension && (!js || sidecar_page)

// SidecarMail's send capability (§18.5's Send capability, D-SDK-31, owner decision 125, §14.5, FS-123; SDK-M9-01):
// CheckSend runs as the person composes, and GetSendResult and the mail_send event follow the send, from the outbox
// too. Each maps the core's per-recipient-domain answers one for one and adds only §18.5's copy:
//
//	check    CheckSend(draft): per recipient domain, the mode (bdat, data or unknown), the message's encoded bytes,
//	         the DATA cap, the expected delay and ok, too_large or unknown, which the core's SmtpSender.Check decides
//	         (§14.5's Check) over the message Send would make of the same draft: on a host that proves, its own cap
//	         and delay, and through a phone's outbox the largest cap its member's prover hosts record (p/) and the
//	         wait for one
//	result   GetSendResult(sendId): per recipient domain, sent, queued, deferred, too_large, refused, tls_refused or
//	         failed (§14.5's outcomes, the core's SmtpDomainOutcome), with too_large's bytes and cap, deferred's
//	         retry, refused's MX code, and for mail sent at TL4 I-11's label. The sending device writes each outcome
//	         to or/<h>/<effect_key> (§15.10), so a phone reads what the prover host that took its entry wrote
//	event    mail_send {send_id}: the core raises it for each changed outcome, the composing device from or/ as a
//	         prover host writes it (§15.10's step 4), and sidecar_events.go carries it to every listener with its
//	         send_id, from the local core and the daemon alike; an app then reads GetSendResult
//	send     Send (sidecar_mail.go) answers the send_id both name, its internet mail through §14's outbox unless
//	         this host proves
//	copy     §18.5's line for a domain where one applies, in Copy: of the results only too_large cites the DATA cap,
//	         naming that domain, the size and the cap, and no line names an indexer, a receiver or a coverage
//	         setting, which are inbound (GetReceiverCoverage)
//
// Wiring: the local backend calls the core's MailClient.CheckSend and SendResult (QD-1122): the check of the message
// Send would make of the draft, by the core's bound sender or through the member's p/ records, and a send's outcomes
// from or/ by the send_id its record names, so a phone's app follows a send its desktop sent, and the other way
// round. The core raises mail_send as each outcome changes in or/ (its send watch), which sidecar_events.go carries
// with its send_id. The remote backend calls ur daemon's mail.check_send and mail.send_result (§5.8, owner decision
// 288), plain reads sent unconfirmed, whose JSON carries the root's SmtpSendCheck and SmtpSendResult with each enum by
// its number, the delays in milliseconds and the times in unix milliseconds, which the daemon answers by the same
// MailClient calls; a daemon from before the methods answers that it has none, which reads MAIL_UNAVAILABLE. A reply's
// numbers map as the core's do, so a mode, prediction or outcome this sdk does not know reads unknown.
//
// In the copy, sizes read in bytes, KB and MB of 1,000 and 1,000,000 bytes, the cap rounded down and the size up at
// the precision shown, so a message over the cap never reads as equal to it or under it; a delay reads in minutes,
// rounded up; and a retry reads as a time in the location of the clock the copy is made at. Addresses and domains are
// the person's own and go only between the app and its core or daemon: nothing here logs one (I-13). Safe for
// concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// How a recipient domain's MX takes mail (§14.4). A format value: apps read them.
const (
	// Its post-TLS EHLO reply offers CHUNKING.
	SidecarSendModeBdat = "bdat"
	// It does not, so a message passing the DATA cap stops before MAIL (D-SMTP-20).
	SidecarSendModeData = "data"
	// No session with its MX has reached that reply, and no outcome records one.
	SidecarSendModeUnknown = "unknown"
)

// CheckSend's predictions (§14.5's Check). A format value: apps read them.
const (
	// Nothing known stops the send.
	SidecarSendPredictionOk = "ok"
	// The domain's MX takes DATA and the message passes the cap.
	SidecarSendPredictionTooLarge = "too_large"
	// The domain's mode is unknown and the message passes the cap, so it depends on that MX.
	SidecarSendPredictionUnknown = "unknown"
)

// GetSendResult's outcomes (§14.5's outcomes). A format value: apps read them.
const (
	// The MX took the message.
	SidecarSendOutcomeSent = "sent"
	// In the outbox for one of the member's prover hosts (D-SMTP-18).
	SidecarSendOutcomeQueued = "queued"
	// Held for HALTED, QUOTA or TRY_LATER, or left by a host whose cap is under the message's bytes, until its retry.
	SidecarSendOutcomeDeferred = "deferred"
	// DATA mode, and past the cap of every host that could prove it: decided before MAIL.
	SidecarSendOutcomeTooLarge = "too_large"
	// The MX refused it, with its reply code.
	SidecarSendOutcomeRefused = "refused"
	// TL4 without the person's allowance for the domain, or below the MX host's pin (§14.4).
	SidecarSendOutcomeTlsRefused = "tls_refused"
	SidecarSendOutcomeFailed     = "failed"
	// A person took it back while it waited: never sent.
	SidecarSendOutcomeCancelled = "cancelled"
	// The MX got the whole message and its answer never came: it may have arrived or not. An end, since sending it again
	// could deliver it twice, which only the person can decide.
	SidecarSendOutcomeUnconfirmed = "unconfirmed"
	// A kind this sdk does not know, which claims nothing: neither delivery nor failure.
	SidecarSendOutcomeUnknown = "unknown"
)

// One recipient domain of a CheckSend or a GetSendResult (§14.5, §18.5). json in the C ABI and js. A field is set only
// for the call and the answer its comment names; the rest are zero.
type SidecarSendDomain struct {
	// The recipient domain, as the recipients' addresses name it.
	Domain string `json:"domain"`
	// bdat, data or unknown: from this device's last session with the domain's MX, kept as its TLS pin is, or from a
	// send's outcome.
	Mode string `json:"mode"`
	// The message's encoded bytes, its headers, DKIM signatures and dot-stuffing included: CheckSend, and a result's
	// too_large.
	ByteCount int64 `json:"byte_count,omitempty"`
	// The DATA cap, the smtp_data_proof_bytes of the host that will prove the message or, through an outbox, the
	// largest the member's prover hosts record; 0 where no host has recorded one: CheckSend, and a result's too_large.
	CapByteCount int64 `json:"cap_byte_count,omitempty"`
	// CheckSend: ok, too_large or unknown.
	Prediction string `json:"prediction,omitempty"`
	// CheckSend: BDAT's proofs, or a DATA send's parts at the proving host's measured rate, plus through an outbox the
	// wait for a prover host, in milliseconds.
	ExpectedDelayMillis int64 `json:"expected_delay_millis,omitempty"`
	// About what this device uploads to send the message, in whole MB; 0 for not known, or where another device sends
	// it: CheckSend, and a result's queued.
	UploadByteCount int64 `json:"upload_byte_count,omitempty"`
	// GetSendResult: sent, queued, deferred, too_large, refused, tls_refused or failed.
	Outcome string `json:"outcome,omitempty"`
	// GetSendResult, deferred: how long the queue holds the message from the result's write, in milliseconds.
	RetryAfterMillis int64 `json:"retry_after_millis,omitempty"`
	// GetSendResult, deferred: when it is tried again, in unix milliseconds.
	RetryAtMillis int64 `json:"retry_at_millis,omitempty"`
	// GetSendResult, deferred at a limit of the plan, a daily one that is used up among them: which, and what helps; nil
	// for any other wait. Copy names a daily one in English.
	Limit *SidecarLimitText `json:"limit,omitempty"`
	// GetSendResult, refused: the MX's reply code, such as 550; 0 where it gave none.
	ReplyCode int32 `json:"reply_code,omitempty"`
	// GetSendResult: the TLS level the send reached, 1 to 4 for §14.4's TL1 to TL4; 0 for none.
	TlsLevel int32 `json:"tls_level,omitempty"`
	// GetSendResult, sent: I-11's label, "readable by an active URnetwork edge" for mail sent at TL4 (§2.8 EX4), and
	// empty at TL1 to TL3. An app shows it with the message.
	TlsLabel string `json:"tls_label,omitempty"`
	// GetSendResult: when the sending device last wrote this domain's result, in unix milliseconds; 0 for unknown.
	UpdateMillis int64 `json:"update_millis,omitempty"`
	// §18.5's copy for this domain, for a person; empty where none applies.
	Copy string `json:"copy,omitempty"`
}

// A send's recipient domains, each as it first appears among the recipients.
type SidecarSendDomainList struct {
	exportedList[*SidecarSendDomain]
}

// An empty list.
func NewSidecarSendDomainList() *SidecarSendDomainList {
	return &SidecarSendDomainList{
		exportedList: *newExportedList[*SidecarSendDomain](),
	}
}

// One CheckSend's terminal answer. json in the C ABI and js.
type SidecarSendCheck struct {
	// The check ran.
	Ok bool `json:"ok"`
	// One a recipient domain: its mode, bytes, cap, expected delay, prediction and copy.
	Domains *SidecarSendDomainList `json:"domains,omitempty"`
	// A MAIL_ code, for a refusal.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Answers a CheckSend once.
type SidecarSendCheckCallback connect.ApiCallback[*SidecarSendCheck]

// One GetSendResult's terminal answer. json in the C ABI and js.
type SidecarSendResult struct {
	// The send's outcomes were read.
	Ok bool `json:"ok"`
	// The send, as Send answered it.
	SendId *Id `json:"send_id,omitempty"`
	// One a recipient domain: its outcome, what that outcome carries, and its copy.
	Domains *SidecarSendDomainList `json:"domains,omitempty"`
	// A MAIL_ code, for a refusal.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Answers a GetSendResult once.
type SidecarSendResultCallback connect.ApiCallback[*SidecarSendResult]

// The core answered no check or no result, and no error either.
var errSidecarMailSendEmpty = errors.New("the sidecar answered nothing for this send")

// Checks draft as the person composes it (§14.5's Check): per recipient domain, the mode, the message's encoded
// bytes, the DATA cap, the expected delay and ok, too_large or unknown, each with its copy. It sends nothing, and an
// app may call it on each change.
func (self *SidecarMail) CheckSend(draft *SidecarDraft, callback SidecarSendCheckCallback) {
	trace(func() {
		// the draft's lists are the caller's to reuse once CheckSend returns
		draftCopy := sidecarMailCopyDraft(draft)
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarSendCheck {
			refuse := func(result *SidecarResult) *SidecarSendCheck {
				return &SidecarSendCheck{Code: result.Code, Message: result.Message}
			}
			if err := self.callErr(); err != nil {
				return refuse(sidecarMailResultOf("", err))
			}
			if draftCopy == nil || len(draftCopy.recipients()) == 0 || draftCopy.From == "" {
				return refuse(sidecarMailInvalid("a message needs a From address and at least one recipient"))
			}
			check, err := self.backend.checkSend(ctx, draftCopy)
			if err == nil && check == nil {
				err = errSidecarMailSendEmpty
			}
			if err != nil {
				return refuse(sidecarMailResultOf("", err))
			}
			return &SidecarSendCheck{Ok: true, Domains: sidecarSendCheckDomainsOf(check)}
		}, connect.ApiCallback[*SidecarSendCheck](callback))
	})
}

// The outcomes of the send sendId names, per recipient domain (§14.5's outcomes), each with its copy: what Send
// answered, read again on each mail_send that names it.
func (self *SidecarMail) GetSendResult(sendId *Id, callback SidecarSendResultCallback) {
	trace(func() {
		var sendIdValue *[16]byte
		if sendId != nil {
			value := sendId.id
			sendIdValue = &value
		}
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarSendResult {
			refuse := func(result *SidecarResult) *SidecarSendResult {
				return &SidecarSendResult{Code: result.Code, Message: result.Message}
			}
			if err := self.callErr(); err != nil {
				return refuse(sidecarMailResultOf("", err))
			}
			if sendIdValue == nil {
				return refuse(sidecarMailInvalid("a send's result names its send_id"))
			}
			result, err := self.backend.sendResult(ctx, sidecar.Id(*sendIdValue))
			if err == nil && result == nil {
				err = errSidecarMailSendEmpty
			}
			if err != nil {
				return refuse(sidecarMailResultOf("", err))
			}
			return &SidecarSendResult{
				Ok:      true,
				SendId:  newId(*sendIdValue),
				Domains: sidecarSendResultDomainsOf(result, time.Now()),
			}
		}, connect.ApiCallback[*SidecarSendResult](callback))
	})
}

// A copy of draft whose lists are its own, nil for nil.
func sidecarMailCopyDraft(draft *SidecarDraft) *SidecarDraft {
	if draft == nil {
		return nil
	}
	copied := *draft
	copied.To, copied.Cc, copied.Bcc = sidecarMailCopyList(draft.To), sidecarMailCopyList(draft.Cc), sidecarMailCopyList(draft.Bcc)
	return &copied
}

// The bound domains of the core's check, in its order, each with its compose copy.
func sidecarSendCheckDomainsOf(check *sidecar.SmtpSendCheck) *SidecarSendDomainList {
	list := NewSidecarSendDomainList()
	for _, domainCheck := range check.Domains {
		if domainCheck == nil {
			continue
		}
		domain := &SidecarSendDomain{
			Domain:              domainCheck.Domain,
			Mode:                sidecarSendModeOf(domainCheck.Mode),
			ByteCount:           sidecarSendByteCountOf(domainCheck.ByteCount),
			CapByteCount:        sidecarSendByteCountOf(domainCheck.CapByteCount),
			Prediction:          sidecarSendPredictionOf(domainCheck.Prediction),
			ExpectedDelayMillis: max(domainCheck.ExpectedDelay.Milliseconds(), 0),
			UploadByteCount:     sidecarSendByteCountOf(domainCheck.UploadByteCount),
		}
		domain.Copy = sidecarSendCheckCopy(domain)
		list.Add(domain)
	}
	return list
}

// The bound domains of the core's result, in its order, each with its result copy, a retry's time read at now.
func sidecarSendResultDomainsOf(result *sidecar.SmtpSendResult, now time.Time) *SidecarSendDomainList {
	list := NewSidecarSendDomainList()
	for _, outcome := range result.Domains {
		if outcome == nil {
			continue
		}
		domain := &SidecarSendDomain{
			Domain:       outcome.Domain,
			Mode:         sidecarSendModeOf(outcome.Mode),
			Outcome:      sidecarSendOutcomeOf(outcome.Outcome),
			TlsLevel:     int32(min(uint32(outcome.TlsLevel), math.MaxInt32)),
			UpdateMillis: sidecarMillisOf(outcome.UpdateTime),
		}
		switch domain.Outcome {
		case SidecarSendOutcomeTooLarge:
			domain.ByteCount = sidecarSendByteCountOf(outcome.ByteCount)
			domain.CapByteCount = sidecarSendByteCountOf(outcome.CapByteCount)
		case SidecarSendOutcomeQueued:
			domain.UploadByteCount = sidecarSendByteCountOf(outcome.UploadByteCount)
		case SidecarSendOutcomeDeferred:
			// retry_after_ms counts from the result's write; with no write time, from this read, the nearest known
			retryAfter := max(outcome.RetryAfter, 0)
			from := now
			if !outcome.UpdateTime.IsZero() {
				from = outcome.UpdateTime
			}
			domain.RetryAfterMillis = retryAfter.Milliseconds()
			domain.RetryAtMillis = from.Add(retryAfter).UnixMilli()
			limit := outcome.Limit
			if limit == nil {
				limit = sidecarSendDayLimitOf(outcome.DayLimit)
			}
			if limit != nil {
				waiting := *limit
				waiting.RetryAfterMs = uint32(min(max(domain.RetryAtMillis-now.UnixMilli(), 0), math.MaxUint32))
				domain.Limit = sidecarLimitTextOf(&waiting, now)
			}
		case SidecarSendOutcomeRefused:
			domain.ReplyCode = int32(min(outcome.ReplyCode, math.MaxInt32))
		case SidecarSendOutcomeSent:
			domain.TlsLabel = sidecarSendTlsLabelOf(outcome.TlsLevel)
		}
		domain.Copy = sidecarSendResultCopy(domain, now)
		if domain.Outcome == SidecarSendOutcomeDeferred {
			if limitCopy := sidecarSendDayLimitCopy(outcome.DayLimit); limitCopy != "" {
				domain.Copy = limitCopy + " " + domain.Copy
			}
		}
		list.Add(domain)
	}
	return list
}

// A mode's word, unknown for one this sdk does not know.
func sidecarSendModeOf(mode sidecar.SmtpMode) string {
	switch mode {
	case sidecar.SmtpModeBdat:
		return SidecarSendModeBdat
	case sidecar.SmtpModeData:
		return SidecarSendModeData
	}
	return SidecarSendModeUnknown
}

// A prediction's word. One this sdk does not know, or the never-reported unspecified, reads unknown, which promises
// nothing, rather than ok.
func sidecarSendPredictionOf(prediction sidecar.SmtpCheckPrediction) string {
	switch prediction {
	case sidecar.SmtpCheckOk:
		return SidecarSendPredictionOk
	case sidecar.SmtpCheckTooLarge:
		return SidecarSendPredictionTooLarge
	}
	return SidecarSendPredictionUnknown
}

// An outcome's word, unknown for a kind this sdk does not know or the never-written unspecified.
func sidecarSendOutcomeOf(kind sidecar.SmtpOutcomeKind) string {
	switch kind {
	case sidecar.SmtpOutcomeSent:
		return SidecarSendOutcomeSent
	case sidecar.SmtpOutcomeQueued:
		return SidecarSendOutcomeQueued
	case sidecar.SmtpOutcomeDeferred:
		return SidecarSendOutcomeDeferred
	case sidecar.SmtpOutcomeTooLarge:
		return SidecarSendOutcomeTooLarge
	case sidecar.SmtpOutcomeRefused:
		return SidecarSendOutcomeRefused
	case sidecar.SmtpOutcomeTlsRefused:
		return SidecarSendOutcomeTlsRefused
	case sidecar.SmtpOutcomeFailed:
		return SidecarSendOutcomeFailed
	case sidecar.SmtpOutcomeCancelled:
		return SidecarSendOutcomeCancelled
	case sidecar.SmtpOutcomeUnconfirmed:
		return SidecarSendOutcomeUnconfirmed
	}
	return SidecarSendOutcomeUnknown
}

// The label mail sent at level carries (I-11): EX4's at TL4, none at TL1 to TL3, which exclude even an active edge,
// and EX4's for no level or one this sdk does not know, which show no authentication.
func sidecarSendTlsLabelOf(level sidecar.SmtpTlsLevel) string {
	switch level {
	case sidecar.SmtpTlsLevelDane, sidecar.SmtpTlsLevelMtaSts, sidecar.SmtpTlsLevelIndependentMx:
		return ""
	}
	return sidecar.SmtpTlsLabelUnauthenticated
}

// A byte count as an int64, the largest for one past it.
func sidecarSendByteCountOf(byteCount uint64) int64 {
	return int64(min(byteCount, uint64(math.MaxInt64)))
}

// §18.5's compose line for domain: too_large's, the unknown mode's over the cap, and the data mode's delay under it;
// none for anything else, or where a number its line needs is missing.
func sidecarSendCheckCopy(domain *SidecarSendDomain) string {
	switch domain.Prediction {
	case SidecarSendPredictionTooLarge:
		return sidecarSendTooLargeCopy(domain)
	case SidecarSendPredictionUnknown:
		if 0 < domain.CapByteCount && domain.CapByteCount < domain.ByteCount {
			size, cap := sidecarSendSizesCopy(domain.ByteCount, domain.CapByteCount)
			return fmt.Sprintf("If %s's mail server is an older kind, it accepts only up to %s, and this message is %s.", domain.Domain, cap, size)
		}
	case SidecarSendPredictionOk:
		if domain.Mode == SidecarSendModeData && 0 < domain.ExpectedDelayMillis {
			delay := time.Duration(domain.ExpectedDelayMillis) * time.Millisecond
			return fmt.Sprintf("Sending to %s takes about %s.", domain.Domain, sidecarSendDelayCopy(delay))
		}
	}
	return ""
}

// too_large's line, which compose and the results share: the domain, the cap and the size, and that the other
// recipients keep their own outcomes. None without a cap the size passes.
func sidecarSendTooLargeCopy(domain *SidecarSendDomain) string {
	if domain.CapByteCount <= 0 || domain.ByteCount <= domain.CapByteCount {
		return ""
	}
	size, cap := sidecarSendSizesCopy(domain.ByteCount, domain.CapByteCount)
	return fmt.Sprintf("%s accepts messages only up to %s from your devices, and this one is %s. Send %s a smaller message; your other recipients aren't affected.", domain.Domain, cap, size, domain.Domain)
}

// §18.5's results line for domain, a retry's time read in now's location; none for sent or an unknown outcome.
func sidecarSendResultCopy(domain *SidecarSendDomain, now time.Time) string {
	switch domain.Outcome {
	case SidecarSendOutcomeQueued:
		return "Waiting for another of your devices to send it."
	case SidecarSendOutcomeDeferred:
		return fmt.Sprintf("Sending again at %s.", sidecarSendTimeCopy(time.UnixMilli(domain.RetryAtMillis), now))
	case SidecarSendOutcomeTooLarge:
		return sidecarSendTooLargeCopy(domain)
	case SidecarSendOutcomeRefused:
		if domain.ReplyCode <= 0 {
			return fmt.Sprintf("%s refused it.", domain.Domain)
		}
		return fmt.Sprintf("%s refused it (%d).", domain.Domain, domain.ReplyCode)
	case SidecarSendOutcomeTlsRefused:
		// §14.4's TL4 refusal, in the words QD-729 gives the allowance's approver
		return fmt.Sprintf("Didn't send to %s: its mail server can't be authenticated, so an active URnetwork edge could read the message.", domain.Domain)
	case SidecarSendOutcomeFailed:
		return fmt.Sprintf("Couldn't send to %s.", domain.Domain)
	case SidecarSendOutcomeCancelled:
		return "Canceled. It wasn't sent."
	case SidecarSendOutcomeUnconfirmed:
		return fmt.Sprintf("We can't tell whether %s took this mail. Check with the recipient before you send it again: it could arrive twice.", domain.Domain)
	}
	return ""
}

// The daily limit the network has used up, as every limit is told. Nil for none, or one this sdk does not know.
func sidecarSendDayLimitOf(limit *sidecar.SmtpDayLimit) *sidecar.QuotaRefusal {
	if limit == nil || limit.Count <= 0 || !sidecar.LimitKeyKnown(limit.Key) {
		return nil
	}
	return &sidecar.QuotaRefusal{LimitKey: limit.Key, Limit: limit.Count, Used: limit.Count}
}

// Why a message waits for the next day, ahead of deferred's line, in the words every limit is told in
// (sidecar.LimitSentence). None for no limit, or one this sdk does not know.
func sidecarSendDayLimitCopy(limit *sidecar.SmtpDayLimit) string {
	if refusal := sidecarSendDayLimitOf(limit); refusal != nil {
		return sidecar.LimitSentence(refusal)
	}
	return ""
}

// The size and the cap as a person reads them (the file's comment): the cap rounded down and the size up.
func sidecarSendSizesCopy(byteCount int64, capByteCount int64) (string, string) {
	return sidecarSendByteCopy(byteCount, true), sidecarSendByteCopy(capByteCount, false)
}

// A byte count as every size a person reads is written (sidecar.ByteCountWords).
func sidecarSendByteCopy(byteCount int64, roundUp bool) string {
	return sidecar.ByteCountWords(byteCount, roundUp)
}

// A delay as a person reads it after "about": a minute, minutes, or hours and tens of minutes, rounded up.
func sidecarSendDelayCopy(delay time.Duration) string {
	minutes := int64(delay / time.Minute)
	if delay%time.Minute != 0 {
		minutes += 1
	}
	minutes = max(minutes, 1)
	if minutes == 1 {
		return "a minute"
	}
	if minutes < 60 {
		return fmt.Sprintf("%d minutes", minutes)
	}
	hours := minutes / 60
	// the minutes past the hours, up to the next ten
	tens := (minutes%60 + 9) / 10
	if tens == 6 {
		hours, tens = hours+1, 0
	}
	parts := []string{}
	switch {
	case hours == 1 && tens == 0:
		parts = append(parts, "an hour")
	case hours == 1:
		parts = append(parts, "1 hour")
	default:
		parts = append(parts, fmt.Sprintf("%d hours", hours))
	}
	if 0 < tens {
		parts = append(parts, fmt.Sprintf("%d minutes", 10*tens))
	}
	return strings.Join(parts, " ")
}

// A time as a person reads it in now's location, with its zone: the clock alone on now's day, else with the date.
func sidecarSendTimeCopy(at time.Time, now time.Time) string {
	local := at.In(now.Location())
	year, month, day := local.Date()
	nowYear, nowMonth, nowDay := now.Date()
	if year == nowYear && month == nowMonth && day == nowDay {
		return local.Format("15:04 MST")
	}
	if year == nowYear {
		return local.Format("Jan 2 15:04 MST")
	}
	return local.Format("Jan 2 2006 15:04 MST")
}

// See sidecarMailBackend: the core's check of the message Send would make of draft (MailClient.CheckSend), the core's
// bound sender's at this host's cap or, on a phone, priced on the member's prover hosts' p/ records. A backend with no
// core mail has nothing to check with.
func (self *sidecarMailCoreBackend) checkSend(ctx context.Context, draft *SidecarDraft) (*sidecar.SmtpSendCheck, error) {
	if self.client == nil {
		return nil, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.CheckSend(ctx, sidecarMailSendArgsOf(draft))
}

// See sidecarMailBackend: a send's outcomes by its send_id (MailClient.SendResult), from the member's or/, each the
// core's SmtpDomainOutcome. A backend with no core mail has nothing to read.
func (self *sidecarMailCoreBackend) sendResult(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error) {
	if self.client == nil {
		return nil, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.SendResult(ctx, sendId)
}

// draft as the core's MailSendArgs: its body as the text, its lists the draft's own copies. A person's own act in the
// app, so no run and no agent (§16.6's spend step 1).
func sidecarMailSendArgsOf(draft *SidecarDraft) *sidecar.MailSendArgs {
	args := &sidecar.MailSendArgs{
		From: draft.From, Category: draft.category, Subject: draft.Subject, Text: draft.Body, InReplyTo: draft.InReplyTo, ReplySubject: draft.ReplySubject, DraftId: draft.filesId(), Files: draft.files, AgainMillis: draft.AgainMillis,
	}
	if draft.To != nil {
		args.To = draft.To.getAll()
	}
	if draft.Cc != nil {
		args.Cc = draft.Cc.getAll()
	}
	if draft.Bcc != nil {
		args.Bcc = draft.Bcc.getAll()
	}
	if draft.References != nil {
		args.References = draft.References.getAll()
	}
	return args
}

// The control methods the remote backend's send calls, as the root names them (sidecar.DaemonMethodMailCheckSend,
// DaemonMethodMailSendResult and DaemonMethodMailSend), which phones' builds, linking no daemon, cannot read.
const (
	sidecarControlMethodMailCheckSend  = "mail.check_send"
	sidecarControlMethodMailSendResult = "mail.send_result"
	sidecarControlMethodMailSend       = "mail.send"
)

// mail.check_send's and mail.send's params, as the daemon reads them strictly (sidecar.DaemonMailDraftParams): the
// draft's fields, its body as the text, and the pairing's network.
type sidecarControlMailDraftParams struct {
	Network      string   `json:"network,omitempty"`
	From         string   `json:"from"`
	Category     bool     `json:"category,omitempty"`
	To           []string `json:"to,omitempty"`
	Cc           []string `json:"cc,omitempty"`
	Bcc          []string `json:"bcc,omitempty"`
	Subject      string   `json:"subject,omitempty"`
	Text         string   `json:"text,omitempty"`
	InReplyTo    string   `json:"in_reply_to,omitempty"`
	References   []string `json:"references,omitempty"`
	ReplySubject string   `json:"reply_subject,omitempty"`

	DraftId *sidecar.Id              `json:"draft_id,omitempty"`
	Files   []*sidecar.MailDraftFile `json:"files,omitempty"`

	AgainMillis int64 `json:"again_ms,omitempty"`
}

// The params of draft on network.
func sidecarControlMailDraftOf(network string, draft *SidecarDraft) *sidecarControlMailDraftParams {
	params := &sidecarControlMailDraftParams{Network: network, From: draft.From, Category: draft.category, Subject: draft.Subject, Text: draft.Body, InReplyTo: draft.InReplyTo, ReplySubject: draft.ReplySubject, AgainMillis: draft.AgainMillis}
	if draftId := draft.filesId(); 0 < len(draft.files) {
		params.DraftId, params.Files = &draftId, draft.files
	}
	if draft.To != nil {
		params.To = draft.To.getAll()
	}
	if draft.Cc != nil {
		params.Cc = draft.Cc.getAll()
	}
	if draft.Bcc != nil {
		params.Bcc = draft.Bcc.getAll()
	}
	if draft.References != nil {
		params.References = draft.References.getAll()
	}
	return params
}

// mail.send_result's params (sidecar.DaemonMailSendResultParams).
type sidecarControlMailSendResultParams struct {
	Network string      `json:"network,omitempty"`
	SendId  *sidecar.Id `json:"send_id"`
}

// mail.check_send's reply (sidecar.DaemonMailSendCheckReply).
type sidecarControlMailSendCheckReply struct {
	Domains []*sidecarControlMailDomainCheck `json:"domains"`
}

// One domain of it (sidecar.DaemonMailDomainCheck): SmtpDomainCheck with its enums by number and its delay in ms.
type sidecarControlMailDomainCheck struct {
	Domain              string `json:"domain"`
	Mode                uint32 `json:"mode"`
	ByteCount           uint64 `json:"byte_count"`
	CapByteCount        uint64 `json:"cap_byte_count"`
	ExpectedDelayMillis int64  `json:"expected_delay_ms"`
	UploadByteCount     uint64 `json:"upload_byte_count,omitempty"`
	Prediction          uint32 `json:"prediction"`
}

// The core's check the reply carries, its domains in order.
func (self *sidecarControlMailSendCheckReply) smtpSendCheck() *sidecar.SmtpSendCheck {
	check := &sidecar.SmtpSendCheck{Domains: []*sidecar.SmtpDomainCheck{}}
	for _, domain := range self.Domains {
		if domain == nil {
			continue
		}
		check.Domains = append(check.Domains, &sidecar.SmtpDomainCheck{
			Domain:          domain.Domain,
			Mode:            sidecar.SmtpMode(domain.Mode),
			ByteCount:       domain.ByteCount,
			CapByteCount:    domain.CapByteCount,
			ExpectedDelay:   sidecarControlMillisDuration(domain.ExpectedDelayMillis),
			UploadByteCount: domain.UploadByteCount,
			Prediction:      sidecar.SmtpCheckPrediction(domain.Prediction),
		})
	}
	return check
}

// mail.send_result's reply (sidecar.DaemonMailSendResultReply).
type sidecarControlMailSendResultReply struct {
	Domains []*sidecarControlMailDomainOutcome `json:"domains"`
}

// One domain of it (sidecar.DaemonMailDomainOutcome): SmtpDomainOutcome in or/'s MailOutcome names and numbers.
type sidecarControlMailDomainOutcome struct {
	Domain           string `json:"domain"`
	Mode             uint32 `json:"mode"`
	ByteCount        uint64 `json:"byte_count"`
	CapByteCount     uint64 `json:"cap_byte_count"`
	Outcome          uint32 `json:"outcome"`
	ReplyCode        uint32 `json:"reply_code"`
	RetryAfterMillis int64  `json:"retry_after_ms"`
	UpdateTimeMillis int64  `json:"update_time_ms"`
	TlsLevel         uint32 `json:"tls_level"`
	UploadByteCount  uint64 `json:"upload_byte_count,omitempty"`
	// the limit of the plan the send met, and a daily one that is used up, both absent where none holds the message
	Limit    *sidecar.QuotaRefusal `json:"limit,omitempty"`
	DayLimit *sidecar.SmtpDayLimit `json:"day_limit"`
}

// The core's result the reply carries, its domains in order, an update time of 0 or less unknown.
func (self *sidecarControlMailSendResultReply) smtpSendResult() *sidecar.SmtpSendResult {
	result := &sidecar.SmtpSendResult{Domains: []*sidecar.SmtpDomainOutcome{}}
	for _, domain := range self.Domains {
		if domain == nil {
			continue
		}
		outcome := &sidecar.SmtpDomainOutcome{
			Domain:          domain.Domain,
			Mode:            sidecar.SmtpMode(domain.Mode),
			ByteCount:       domain.ByteCount,
			CapByteCount:    domain.CapByteCount,
			Outcome:         sidecar.SmtpOutcomeKind(domain.Outcome),
			ReplyCode:       domain.ReplyCode,
			RetryAfter:      sidecarControlMillisDuration(domain.RetryAfterMillis),
			TlsLevel:        sidecar.SmtpTlsLevel(domain.TlsLevel),
			UploadByteCount: domain.UploadByteCount,
			Limit:           domain.Limit,
			DayLimit:        domain.DayLimit,
		}
		if 0 < domain.UpdateTimeMillis {
			outcome.UpdateTime = time.UnixMilli(domain.UpdateTimeMillis)
		}
		result.Domains = append(result.Domains, outcome)
	}
	return result
}

// mail.send's reply (sidecar.DaemonMailSendReply): the send, or the approval the daemon's gate holds it for, with each
// recipient's outcome, which SidecarResult has no field for.
type sidecarControlMailSendReply struct {
	SendId     *sidecar.Id                        `json:"send_id,omitempty"`
	ApprovalId *sidecar.Id                        `json:"approval_id,omitempty"`
	Recipients []*sidecarControlMailSendRecipient `json:"recipients,omitempty"`
	SentCopy   bool                               `json:"sent_copy,omitempty"`
	// nothing was sent now: when this same message was
	SentBeforeMillis int64 `json:"sent_before_ms,omitempty"`
}

// sent_before_ms as a time, the zero one for none.
func sidecarControlSentBefore(millis int64) time.Time {
	if millis <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis)
}

// One recipient's outcome of a send (sidecar.DaemonMailSendRecipient).
type sidecarControlMailSendRecipient struct {
	Address string                `json:"address"`
	Outcome string                `json:"outcome"`
	Limit   *sidecar.QuotaRefusal `json:"limit,omitempty"`
}

// millis as a duration: none below 1 ms, and the longest a duration holds past it.
func sidecarControlMillisDuration(millis int64) time.Duration {
	if millis <= 0 {
		return 0
	}
	if math.MaxInt64/int64(time.Millisecond) < millis {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(millis) * time.Millisecond
}

// err of a remote call that waits on what call names: a daemon from before the method answers that it has none, which
// is a call that has not landed there (MAIL_UNAVAILABLE); any other refusal stands, its code read from its text.
func sidecarMailRemoteErr(err error, call string) error {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
		return errSidecarMailNotLanded(call + " (its ur daemon predates the method)")
	}
	return err
}

// See sidecarMailBackend: ur daemon's mail.check_send on the pairing's network, a plain read sent unconfirmed
// (D-CORE-13). A null answer is none, which CheckSend refuses.
func (self *sidecarMailRemoteBackend) checkSend(ctx context.Context, draft *SidecarDraft) (*sidecar.SmtpSendCheck, error) {
	var reply *sidecarControlMailSendCheckReply
	if err := self.remote.call(ctx, sidecarControlMethodMailCheckSend, sidecarControlMailDraftOf(self.network(), draft), false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "check a send through its daemon")
	}
	if reply == nil {
		return nil, nil
	}
	return reply.smtpSendCheck(), nil
}

// See sidecarMailBackend: ur daemon's mail.send_result on the pairing's network, a plain read sent unconfirmed. The
// daemon's mail_send events reach the app with their send_id (sidecar_backend.go), each a cue to read again. A null
// answer is none, which GetSendResult refuses.
func (self *sidecarMailRemoteBackend) sendResult(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error) {
	var reply *sidecarControlMailSendResultReply
	params := &sidecarControlMailSendResultParams{Network: self.network(), SendId: &sendId}
	if err := self.remote.call(ctx, sidecarControlMethodMailSendResult, params, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read a send's result through its daemon")
	}
	if reply == nil {
		return nil, nil
	}
	return reply.smtpSendResult(), nil
}
