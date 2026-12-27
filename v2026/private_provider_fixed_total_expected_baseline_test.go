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
// resend budget's whole three sevenths of the pair, parented or not (connect
// SendBufferSettings.ResendQueueBudgetFraction, none by default); a parented
// one follows the root's live limit from it.
func privateProviderFixedTotalExpected() (string, []privateProviderFixedTotalExpectedRow) {
	return "baseline", []privateProviderFixedTotalExpectedRow{
		{target: 20 * 1024 * 1024, send: 898779, receive: 1198372, wholeSend: 898779},
		{target: 32 * 1024 * 1024, send: 1438047, receive: 1917396, wholeSend: 1438047},
		{target: 64 * 1024 * 1024, send: 2876094, receive: 3834792, wholeSend: 2876094},
	}
}

// The idle provider's resend floor, 256 KiB, which a parented resend budget
// keeps whole.
const privateProviderFixedTotalIdleSendByteCount = ByteCount(256 * 1024)
