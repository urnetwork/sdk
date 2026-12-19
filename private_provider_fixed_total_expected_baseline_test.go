// Literal arm expectations stay test-only; no production measurement API.
package sdk

// Literal expectations are independent of the production split function.
type privateProviderFixedTotalExpectedRow struct {
	target  ByteCount
	send    ByteCount
	receive ByteCount
	// the unparented desktop provider's resend budget, charged the bytes its
	// queues hold: the whole three sevenths of the pair
	wholeSend ByteCount
}

// Exact values include the original20MiB one-byte residue. Send is the
// resend budget's 0.22 (connect SendBufferSettings.ResendQueueBudgetFraction)
// of three sevenths of the pair (wholeSend), since a parented resend budget
// is charged what each retained Pack holds.
func privateProviderFixedTotalExpected() (string, []privateProviderFixedTotalExpectedRow) {
	return "baseline", []privateProviderFixedTotalExpectedRow{
		{target: 20 * 1024 * 1024, send: 197731, receive: 1198372, wholeSend: 898779},
		{target: 32 * 1024 * 1024, send: 316370, receive: 1917396, wholeSend: 1438047},
		{target: 64 * 1024 * 1024, send: 632740, receive: 3834792, wholeSend: 2876094},
	}
}

// The idle provider's resend floor, 256 KiB, of which a parented resend
// budget keeps 0.22.
const privateProviderFixedTotalIdleSendByteCount = ByteCount(57671)
