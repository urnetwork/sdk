//go:build !sidecar_page

package sdk

// UsedBalanceByteCount is a balance's used data as every app's usage bar shows
// it: the start balance less what is available and what open transfers hold,
// never below 0. The server samples the three on their own, so the raw
// difference can go negative for a moment, and an app that printed it showed
// "-N B" (Windows Account). A nil balance has used nothing (owner 2026-12-08:
// "Fix now, through the SDK").
func UsedBalanceByteCount(result *SubscriptionBalanceResult) ByteCount {
	if result == nil {
		return 0
	}
	return usedBalanceByteCount(result.StartBalanceByteCount, result.BalanceByteCount, result.OpenTransferByteCount)
}

// The used data of a start balance, its available part and its pending part,
// never below 0.
func usedBalanceByteCount(start ByteCount, available ByteCount, pending ByteCount) ByteCount {
	used := start - available - pending
	if used < 0 {
		return 0
	}
	return used
}
