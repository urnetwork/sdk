//go:build !sidecar_page

package sdk

// device_log_text_rpc.go -- the logs of a device's own process for the app beside it (device_log_text.go): the service of
// Windows and Linux writes them where the app can't read.

// The most that one text holds, whatever is asked for. It goes over the device rpc in one frame.
const deviceLogTextMaxByteCount = int64(1024 * 1024)

// A device whose process can give its logs as text.
type deviceLogTexter interface {
	deviceLogText(maxByteCount int64) (string, error)
}

// Answers the masked logs of the process that has the device. The iPhone's VPN extension answers none: its app reads the
// files itself, and the extension has no memory for them.
func (self *DeviceLocalRpc) DeviceLogText(maxByteCount int64, text *string) error {
	if self.hostedIncompatibleRpcGuarded("DeviceLogText") {
		return nil
	}
	texter, ok := any(self.deviceLocal).(deviceLogTexter)
	if !ok {
		return nil
	}
	answered, err := texter.deviceLogText(min(max(maxByteCount, 0), deviceLogTextMaxByteCount))
	if err != nil {
		return err
	}
	*text = answered
	return nil
}
