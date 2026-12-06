//go:build !ios_extension && !js

// Burner's local password generator for the B7 preview and redraw (AN-9).

package sdk

import (
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The required length and classes in one generation request.
type sidecarMailBookPasswordRequest struct {
	Policy *struct {
		Length  *int     `json:"length"`
		Classes []string `json:"classes"`
	} `json:"policy"`
}

// The password returned directly to the caller.
type sidecarMailBookPasswordAnswer struct {
	Password string `json:"password"`
}

// Draws a password from the request's policy.length and policy.classes on a live local Book.
// Classes are lowercase, uppercase, digits and symbols. Success returns a JSON password field.
func (self *SidecarMailBook) GeneratePassword(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var request sidecarMailBookPasswordRequest
		if jsonv2.Unmarshal([]byte(requestJson), &request, jsonv2.RejectUnknownMembers(true)) != nil ||
			request.Policy == nil || request.Policy.Length == nil || request.Policy.Classes == nil {
			return "", errSidecarMailBookRequest
		}
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		defer cancel()

		if backend, local := self.mail.backend.(*sidecarMailCoreBackend); !local || backend == nil {
			return sidecarMailBookJson(&sidecarMailBookAnswer{
				Code:    sidecarMailCodeUnavailable,
				Message: "password generation requires a local mail book",
			})
		}
		password, err := sidecar.GenerateMailPassword(ctx, *request.Policy.Length, request.Policy.Classes)
		if err != nil {
			if errors.Is(err, sidecar.ErrMailClientInvalid) || ctx.Err() != nil {
				return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
			}
			return sidecarMailBookJson(&sidecarMailBookAnswer{
				Code:    sidecarMailCodeUnavailable,
				Message: "password generation is unavailable",
			})
		}
		return sidecarMailBookJson(sidecarMailBookPasswordAnswer{Password: password})
	})
}
