//go:build !ios_extension

package sdk

// What a store purchase's answer tells the app to do with the store once it is terminal.
const (
	// Keep the proof, leave the store's transaction open, and report again after retry_after_ms: the status is not
	// terminal, or the purchase is another network's and the server does not hold it yet.
	SidecarComputeFinalizeKeep = "keep"
	// Call finish() on the App Store's transaction.
	SidecarComputeFinalizeFinish = "finish"
	// Acknowledge the Play subscription.
	SidecarComputeFinalizeAcknowledge = "acknowledge"
	// Nothing: the server consumed the Play consumable (§9.5), or the purchase never verified.
	SidecarComputeFinalizeNone = "none"
)
