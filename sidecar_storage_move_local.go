//go:build !ios_extension && !js

package sdk

// sidecar_storage_move_local.go -- what an app tells the core's runner of a move
// (sidecar_storage_move_runner.go).

// Tells the core whether the connection costs by the byte, which a move waits for.
func (self *Sidecar) setMetered(metered bool) {
	if local, _ := self.backends(); local != nil {
		local.SetMetered(metered)
	}
}
