//go:build !ios_extension && (!js || sidecar_page)

// Burner's local password generator for the B7 preview and redraw (AN-9).

package sdk

import (
	"context"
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

// Draws a password from the request's policy.length and policy.classes on a consented device's local Book.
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

		backend, local := self.mail.backend.(*sidecarMailCoreBackend)
		if !local || backend == nil || backend.client == nil {
			return sidecarMailBookPasswordJson(ctx, &sidecarMailBookAnswer{
				Code:    sidecarMailCodeUnavailable,
				Message: "password generation requires a local mail book",
			})
		}
		password, drawErr := backend.client.GenerateBookPassword(ctx, *request.Policy.Length, request.Policy.Classes)
		var answer any
		switch {
		case drawErr == nil:
			answer = sidecarMailBookPasswordAnswer{Password: password}
		case errors.Is(drawErr, sidecar.ErrMailClientInvalid):
			answer = sidecarMailBookAnswerOf(drawErr)
		default:
			answer = &sidecarMailBookAnswer{
				Code:    sidecarMailCodeUnavailable,
				Message: "password generation is unavailable",
			}
		}
		return sidecarMailBookPasswordJson(ctx, answer)
	})
}

// Uses the call's current context error in place of any reply when the call expires or closes.
func sidecarMailBookPasswordJson(ctx context.Context, answer any) (string, error) {
	if err := ctx.Err(); err != nil {
		return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
	}
	answerJson, err := sidecarMailBookJson(answer)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return sidecarMailBookJson(sidecarMailBookAnswerOf(ctxErr))
	}
	return answerJson, err
}
