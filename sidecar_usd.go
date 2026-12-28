//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"math"
	"strconv"
	"strings"
)

// sidecar_usd.go -- an amount of USD as a person types it, exact to the
// nano-dollar the sidecar counts in.

// How many digits an amount may have before and after its point.
const (
	sidecarUsdWholeDigits    = 10
	sidecarUsdFractionDigits = 9
)

// The amount in nano-USD; false for one that is not above 0, or is written with
// anything but digits and one point. A comma is refused, not guessed at: it is a
// point in one country and nothing in another.
func parseSidecarUsd(text string) (int64, bool) {
	whole, fraction, hasPoint := strings.Cut(strings.TrimSpace(text), ".")
	digits := func(part string, maxCount int) bool {
		return 0 < len(part) && len(part) <= maxCount && !strings.ContainsFunc(part, func(r rune) bool { return r < '0' || '9' < r })
	}
	if !digits(whole, sidecarUsdWholeDigits) || hasPoint && !digits(fraction, sidecarUsdFractionDigits) {
		return 0, false
	}
	amount, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", sidecarUsdFractionDigits-len(fraction)), 10, 64)
	return amount, err == nil && 0 < amount && amount < math.MaxInt64
}

// An amount as a person would type it, with no zeros they would not.
func sidecarUsdText(nanoUsd int64) string {
	digits := strconv.FormatInt(nanoUsd, 10)
	if len(digits) <= sidecarUsdFractionDigits {
		digits = strings.Repeat("0", sidecarUsdFractionDigits+1-len(digits)) + digits
	}
	point := len(digits) - sidecarUsdFractionDigits
	fraction := strings.TrimRight(digits[point:], "0")
	if fraction == "" {
		return digits[:point]
	}
	return digits[:point] + "." + fraction
}
