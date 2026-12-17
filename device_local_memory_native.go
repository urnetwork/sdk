//go:build !sdk_mobile_bind

package sdk

// Preserve the int64 field type for Go callers configuring a device's ledger
// and runtime memory policy.
type deviceMemoryByteCount = int64
