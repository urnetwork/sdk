//go:build sdk_mobile_bind

package sdk

// Gobind generates accessors for plain integers even on fields marked
// gomobile:noexport. A defined integer type keeps the ledger and runtime
// policy Go-only in the binding build, as time.Duration does for intervals.
type deviceMemoryByteCount int64
