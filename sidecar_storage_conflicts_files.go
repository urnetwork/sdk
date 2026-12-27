//go:build !ios_extension && !js

package sdk

// The versions that the page "Changes that aren't in your storage" saves go into a folder that the person picks.
func (self *Sidecar) storageConflictFiles() *sidecarPageViewFiles {
	return nil
}
