//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bytes.go -- the answer of a call that reads bytes.

import (
	"github.com/urnetwork/connect"
)

// One read's terminal answer: the file's bytes and the version they are, or why not. json in the C ABI and js.
type SidecarBytes struct {
	// The read answered the file.
	Ok bool `json:"ok"`
	// Its content.
	Data []byte `json:"data,omitempty"`
	// The path's version, and the ref version its push committed at.
	Version       int64 `json:"version,omitempty"`
	CommitVersion int64 `json:"commit_version,omitempty"`
	// When its push was signed, in unix milliseconds, and by which sidecar.
	TimeMillis      int64 `json:"time_millis,omitempty"`
	SignerSidecarId *Id   `json:"signer_sidecar_id,omitempty"`
	// The content is this device's own change, which waits for the store's holder: it has no version, time or signer yet.
	Queued bool `json:"queued,omitempty"`
	// An EVS_ code, for a refusal that has one.
	Code string `json:"code,omitempty"`
	// What went wrong, for a person. Never a token or a key (I-7).
	Message string `json:"message,omitempty"`
}

// Answers a read once.
type SidecarBytesCallback connect.ApiCallback[*SidecarBytes]
