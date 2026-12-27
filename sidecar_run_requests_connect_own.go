//go:build !ios_extension && !js

package sdk

// The person's answer to an agent that asked for a service: the core's own, or the daemon's.
func (self *Sidecar) answerConnectionRequest(requestId string, answerJson string) error {
	return self.Connections().Answer(requestId, answerJson)
}
