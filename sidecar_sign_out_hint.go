//go:build !ios_extension

package sdk

// What a removal does to the device's app, beside its Sidecar: SidecarDeviceRevocation's, SidecarApprovalDetail's and
// SidecarRevokePlan's SignOutHintId, and that of the storage's questions whose yes removes a lost device. A page says
// nothing for a value that it doesn't know.
const (
	// nothing to say: the app stays signed in, is signed out already, or lives on no person's sign-in
	SidecarSignOutHintNone = ""
	// "It's also signed out of URnetwork. Its VPN and providing stop until you sign in there again."
	// (other_device_signs_out)
	SidecarSignOutHintEnds = "ends"
	// our servers didn't say whether the person set up Sidecar on it again: "It's also signed out of URnetwork, unless
	// you've set up Sidecar there again. Its VPN and providing then stop until you sign in there again."
	// (other_device_signs_out_unless)
	SidecarSignOutHintUnless = "unless"
)
