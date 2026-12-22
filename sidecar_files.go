//go:build !ios_extension && !js

// File operations stay on the local sidecar or its paired daemon. The app
// displays the authorized paths and explanations as one result.
package sdk

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// A network-scoped handle. Safe for concurrent calls.
type SidecarFiles struct {
	owner *Sidecar
}

// Only a running backend can serve a file call.
func (self *Sidecar) Files() *SidecarFiles {
	local, remote := self.backends()
	if self.ctx == nil || self.ctx.Err() != nil || local == nil && remote == nil {
		return nil
	}
	return &SidecarFiles{owner: self}
}

// Return authorized paths, the reasons they matched and any coverage
// gaps as one page. A query cannot enable inclusion on the caller's behalf.
func (self *SidecarFiles) Find(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var request struct {
			sidecar.FileFindArgs
			More bool `json:"more,omitempty"`
		}
		err := sidecarComputeDecode(requestJson, &request)
		args := request.FileFindArgs
		args.More = request.More
		if err != nil || args.Untrusted != "" && args.Untrusted != "withhold" || args.Pattern == "" && args.Query == "" {
			return "", errors.New("invalid file query")
		}
		owner := self.owner
		local, remote := owner.backends()
		var answer *sidecar.FileFindResult
		switch {
		case local != nil:
			answer, err = local.FindFiles(owner.ctx, args, nil)
		case remote != nil:
			answer = &sidecar.FileFindResult{}
			params := struct {
				sidecar.FileFindArgs
				Network string `json:"network,omitempty"`
			}{FileFindArgs: args, Network: (&sidecarSearchRemoteBackend{remote: remote}).network()}
			err = remote.call(owner.ctx, "files.find", &params, false, answer)
		}
		if err != nil || answer == nil || owner.ctx.Err() != nil {
			return "", errors.New("file search is unavailable")
		}
		data, err := json.Marshal(answer)
		return string(data), err
	})
}
