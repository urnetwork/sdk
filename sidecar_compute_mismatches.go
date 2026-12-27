//go:build !ios_extension && !js

// The charges this device's own count disagrees with (DESIGN-COMPUTE §6.7). The device files each dispute itself. The
// app only shows what was charged, what this device counted and whether the charge is held for review.
package sdk

// The charge mismatches this device kept, newest first, JSON: {"mismatches":[{"request_id", "name", "provider",
// "charged", "device", "charged_searches", "at", "disputed", "dispute_error"}]}, its counts input_tokens, cached_tokens
// and output_tokens. An empty list where every charge agreed.
func (self *SidecarCompute) ChargeMismatches() (string, error) {
	return traceWithReturnError(func() (string, error) {
		switch {
		case self.args.local != nil:
			// what the device itself kept, so it answers with no compute service client
			return sidecarComputeJson(self.args.local.InferChargeMismatchesView())
		case self.args.remote != nil:
			remote := self.args.remote
			return self.remoteJson(remote, sidecarControlMethodComputeMismatches, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
		}
		return "", errSidecarComputeNoCore
	})
}
