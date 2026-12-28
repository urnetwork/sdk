//go:build js && !ios_extension && !sidecar_page

// The cloud setup wizard on js without ur.io's page (§18.5's js row; owner decisions 817 and 1427): none. sdk.wasm links
// no sidecar root, so CloudSetup answers nil there, and the native host relays no cloud method (its allow-list names
// none). The page runs it (sidecar_cloud_host_page.go).

package sdk

// The cloud setup wizard's calls, which this leg has none of: CloudSetup answers nil.
type SidecarCloudSetup struct{}

// Nil: the cloud setup wizard runs in the apps and in ur.io's page.
func (self *Sidecar) CloudSetup() *SidecarCloudSetup {
	return nil
}
