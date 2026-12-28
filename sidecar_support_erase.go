//go:build !ios_extension && (!js || sidecar_page)

// The person's erasure of their own record of a support item they deleted (QD-1761; AN-48; DESIGN-COMPUTE §28.12;
// RECORD.md section 8): Support()'s second act after Delete, over the local core's eraser (the root's
// support_erase.go) or, on the remote backend, ur daemon's methods of it (cli/cmd_support_erase.go). Every structure
// is JSON text, as gomobile binds strings, int64, bool and errors alone.
//
//	EraseRecord(entry)              the vault's kind-30 entries of a deleted item erased by the record's own erasure,
//	                                a person's: call it only after Delete, once the person chose "Erase my record of
//	                                it too" and confirmed it again in the app's UI; an item not deleted is refused.
//	                                Answers the core's SupportRecordErasure: erasure_id, state (waiting, erasing,
//	                                done or failed), step, entry_count, erased_count, unread_count, log_id,
//	                                team_keeps_row (in a Team the team record keeps its row of the item, which only an
//	                                admin erases: the screen says so), next_try_ms and error; remote: the Confirm
//	                                method support.erase, sent confirmed
//	EraseRecordProgress(erasureId)  how far that erasure has gone, the same JSON; remote: support.erase_progress
//
// A refusal of the daemon's reaches the app as its error.

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The control methods the remote backend calls, as ur's cmd_support_erase.go names them; TestSupportEraseWireMatchesUr
// holds them to that source.
const (
	sidecarControlMethodSupportErase         = "support.erase"
	sidecarControlMethodSupportEraseProgress = "support.erase_progress"
)

// The erasure methods' params, as ur's urSupportEraseParams names them; the daemon reads params strictly.
type sidecarControlSupportEraseParams struct {
	Network   string `json:"network,omitempty"`
	Entry     string `json:"entry,omitempty"`
	ErasureId string `json:"erasure_id,omitempty"`
}

// Erases the person's record of a deleted support item, after the person confirmed it apart from Delete.
func (self *SidecarSupport) EraseRecord(entry string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		args := self.sidecar.computeArgs()
		erasure := &sidecar.SupportRecordErasure{}
		switch {
		case args.local != nil:
			var err error
			// the person confirmed it in the app's UI, which is no harness's process
			erasure, err = args.local.SupportEraseRecord(self.ctx(), &sidecar.SupportEraseRecordArgs{Entry: entry, Confirmed: true})
			if err != nil {
				return "", err
			}
		case args.remote != nil:
			params := &sidecarControlSupportEraseParams{Network: sidecarSupportNetwork(args.remote), Entry: entry}
			// the person confirmed it in the app's UI, as support.erase asks (D-CORE-13)
			if err := args.remote.call(self.ctx(), sidecarControlMethodSupportErase, params, true, erasure); err != nil {
				return "", err
			}
		default:
			return "", errSidecarSupportNoCore
		}
		encoded, err := json.Marshal(erasure)
		return string(encoded), err
	})
}

// How far an erasure EraseRecord began has gone.
func (self *SidecarSupport) EraseRecordProgress(erasureId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		args := self.sidecar.computeArgs()
		erasure := &sidecar.SupportRecordErasure{}
		switch {
		case args.local != nil:
			id, err := sidecar.ParseId(erasureId)
			if err != nil {
				return "", sidecar.ErrSupportEraseUnknown
			}
			if erasure, err = args.local.SupportEraseRecordProgress(self.ctx(), id); err != nil {
				return "", err
			}
		case args.remote != nil:
			params := &sidecarControlSupportEraseParams{Network: sidecarSupportNetwork(args.remote), ErasureId: erasureId}
			if err := args.remote.call(self.ctx(), sidecarControlMethodSupportEraseProgress, params, false, erasure); err != nil {
				return "", err
			}
		default:
			return "", errSidecarSupportNoCore
		}
		encoded, err := json.Marshal(erasure)
		return string(encoded), err
	})
}
