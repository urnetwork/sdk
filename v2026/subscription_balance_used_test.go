package sdk

import (
	"testing"
)

// The used data is never negative: the server samples the start, available
// and pending counts on their own, and an app that printed the raw difference
// showed "-N B" (Windows Account; Apple and Linux did the same subtraction).
func TestUsedBalanceByteCountIsNeverNegative(t *testing.T) {
	cases := []struct {
		start     ByteCount
		available ByteCount
		pending   ByteCount
		want      ByteCount
	}{
		{100, 60, 10, 30},
		{100, 100, 0, 0},
		// available and pending read after a credit the start does not have yet
		{100, 95, 10, 0},
		{0, 0, 5, 0},
	}
	for _, c := range cases {
		result := &SubscriptionBalanceResult{
			StartBalanceByteCount: c.start,
			BalanceByteCount:      c.available,
			OpenTransferByteCount: c.pending,
		}
		if got := UsedBalanceByteCount(result); got != c.want {
			t.Errorf("UsedBalanceByteCount(start %d, available %d, pending %d) = %d, want %d", c.start, c.available, c.pending, got, c.want)
		}
	}
	if got := UsedBalanceByteCount(nil); got != 0 {
		t.Errorf("UsedBalanceByteCount(nil) = %d, want 0", got)
	}
}
