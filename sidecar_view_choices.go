//go:build !ios_extension

package sdk

// sidecar_view_choices.go -- the numbers that a page offers to choose from, the same in every app. The present one is always
// among them, so that no page shows another than what holds.

import (
	"slices"
	"time"
)

const sidecarTeamDaySeconds = int64(24 * time.Hour / time.Second)

// choices in order, with now where it isn't one of them.
func sidecarChoicesWith(now int64, choices ...int64) []int64 {
	if now != 0 && !slices.Contains(choices, now) {
		choices = append(choices, now)
	}
	slices.Sort(choices)
	return choices
}

// For how many days an invitation stands, up to maxDays.
func sidecarTeamInviteDayChoices(now int64, maxDays int64) []int64 {
	return slices.DeleteFunc(sidecarChoicesWith(now, 1, 7, 30), func(days int64) bool { return maxDays < days })
}

// How long a permission under a request rule can last.
func sidecarTeamDurationChoices(now int64) []int64 {
	choices := []int64{SidecarTeamRuleNoEnd}
	for _, duration := range []time.Duration{time.Hour, 4 * time.Hour, 8 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour} {
		choices = append(choices, duration.Milliseconds())
	}
	return sidecarChoicesWith(now, choices...)
}

// An amount that somebody has to add, in whole cents and rounded up.
func sidecarNanoUsdInCents(nanoUsd int64) int64 {
	const centNanoUsd = 10_000_000
	if nanoUsd <= 0 {
		return nanoUsd
	}
	return (nanoUsd + centNanoUsd - 1) / centNanoUsd * centNanoUsd
}
