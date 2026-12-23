//go:build !sdk_mobile_bind && !sidecar_page

package sdk

// Preserve the int64 field type for Go callers configuring a device's ledger
// and runtime memory policy.
type deviceMemoryByteCount = int64
