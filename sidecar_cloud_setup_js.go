//go:build js && !ios_extension

// The cloud setup wizard on js (§18.5's js row; owner decision 817): none. The wizard is the apps', and sdk.wasm links
// no sidecar root, so CloudSetup answers nil on the extension's and ur.io's legs, and the native host relays no cloud
// method (its allow-list names none).

package sdk

// The cloud setup wizard's calls, which this leg has none of: CloudSetup answers nil.
type SidecarCloudSetup struct{}

// Nil: the cloud setup wizard runs in the apps alone.
func (self *Sidecar) CloudSetup() *SidecarCloudSetup {
	return nil
}
