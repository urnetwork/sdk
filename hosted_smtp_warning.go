//go:build !sidecar_page

package sdk

// hosted_smtp_warning.go -- the warning a network holds after one of its hosted
// proxies tried to send email over SMTP's port 25 (owner 2026-12-20: "Warn
// first, ban on repeat").
//
// A hosted proxy never sends to port 25: its host blocks every such packet.
// The first time a hosted proxy of a network tries, the server records a
// warning, emails it to the network's admin, and reports it beside the
// network's proxies (GET /network/proxies `smtp_warning`) while it is live:
//   - warn_time, when the server recorded it;
//   - repeat_ban_start_time, a day later: another try before it belongs to the
//     first and does not suspend the network;
//   - repeat_ban_end_time, 30 days after warn_time: another try from
//     repeat_ban_start_time until then suspends the network, and a try after
//     it warns again.
//
// The server omits it when the network has no live warning, and a server
// before it never sends it.
//
// The notice (HostedSmtpWarning) is what an app shows where it lists the
// network's hosted proxies (ManageDevicesSnapshot.SmtpWarning), the same on
// every platform: shown while the server reports the warning with its three
// times and its repeat_ban_end_time is after now. The app formats the times
// with its own strings.

import (
	"time"
)

// NetworkProxiesSmtpWarning is the warning the server reports beside the
// network's proxies (GET /network/proxies `smtp_warning`).
type NetworkProxiesSmtpWarning struct {
	WarnTime           *Time `json:"warn_time,omitempty"`
	RepeatBanStartTime *Time `json:"repeat_ban_start_time,omitempty"`
	RepeatBanEndTime   *Time `json:"repeat_ban_end_time,omitempty"`
}

// HostedSmtpWarning is the notice an app shows where it lists the network's
// hosted proxies. Plain fields so gomobile and the cgo bindings carry it as
// is.
type HostedSmtpWarning struct {
	// the app shows the notice
	Show bool
	// when the server recorded the warning, in unix epoch milliseconds; 0
	// when not shown
	WarnTime int64
	// from when another try suspends the network, in unix epoch milliseconds;
	// 0 when not shown
	RepeatBanStartTime int64
	// until when another try suspends the network, in unix epoch
	// milliseconds; 0 when not shown
	RepeatBanEndTime int64
}

// hostedSmtpWarningFor reads the network's proxies list (GET /network/proxies)
// into the notice at now. A nil list, one without the warning, a warning that
// lacks one of its times, or one whose repeat_ban_end_time is not after now
// shows none. Never nil.
func hostedSmtpWarningFor(result *NetworkClientsResult, now time.Time) *HostedSmtpWarning {
	if result == nil || result.SmtpWarning == nil {
		return &HostedSmtpWarning{}
	}
	warning := result.SmtpWarning
	if warning.WarnTime == nil || warning.RepeatBanStartTime == nil || warning.RepeatBanEndTime == nil {
		return &HostedSmtpWarning{}
	}
	if !now.Before(warning.RepeatBanEndTime.toTime()) {
		return &HostedSmtpWarning{}
	}
	return &HostedSmtpWarning{
		Show:               true,
		WarnTime:           warning.WarnTime.UnixMilli(),
		RepeatBanStartTime: warning.RepeatBanStartTime.UnixMilli(),
		RepeatBanEndTime:   warning.RepeatBanEndTime.UnixMilli(),
	}
}

func cloneHostedSmtpWarning(warning *HostedSmtpWarning) *HostedSmtpWarning {
	if warning == nil {
		return &HostedSmtpWarning{}
	}
	copied := *warning
	return &copied
}
