//go:build !ios_extension && !sidecar_http && !js

// Native and paired applications submit the command to the enclave-only
// runner. This interface never transports a dialog response or a secret.
package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// One command with stand-ins intact. Its JSON result contains the exit
// code and the two channels after the enclave's echo check.
func (self *Sidecar) EnclaveBash(enclave string, command string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		args := self.computeArgs()
		ctx := args.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		params := &sidecar.HumanBashParams{Enclave: enclave, Command: command}
		result := &sidecar.HumanBashResult{}
		switch {
		case args.local != nil:
			value, err := args.local.HumanBash(ctx, params, sidecar.Id{}, sidecar.Id{})
			if err != nil {
				return "", err
			}
			result = value
		case args.remote != nil:
			scope := sidecarAutoApprovalsRemoteScopeOf(args.remote)
			if scope.network == "" {
				return "", sidecar.ErrHumanInputEnclave
			}
			params.Network = scope.network
			reply := &sidecar.DaemonHumanBashReply{}
			// the command runs to its end or to its own time limit, and is stopped half way where this session ends sooner
			if err := sidecarCallApart(ctx, args.remote, sidecar.HumanBashMethod, params, false, reply); err != nil {
				return "", err
			}
			if scope != sidecarAutoApprovalsRemoteScopeOf(args.remote) {
				return "", sidecar.ErrSidecarClosed
			}
			if reply.NeedsTerminal {
				return "", sidecar.ErrHumanBashConfirm
			}
			*result = reply.HumanBashResult
		default:
			return "", ErrSidecarComputeNotBuilt
		}
		if ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		data, err := json.Marshal(result)
		return string(data), err
	})
}
