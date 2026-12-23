//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_account_position.go -- the network's place on the Protocol board, for
// Account's rows.

import (
	"context"
	"errors"

	"github.com/urnetwork/connect"
)

// The place that GET /sn/top/me has for the network of api, 0 for one it does not
// rank.
func sidecarAccountPosition(ctx context.Context, api *Api) (int64, error) {
	if api == nil || api.GetByJwt() == "" {
		return 0, errors.New("no sign-in")
	}
	answer, err := connect.HttpGetWithRawFunction(
		ctx,
		api.getHttpGetRaw(),
		api.apiUrl+"/sn/top/me",
		api.GetByJwt(),
		&SnTopMeResult{},
		connect.NewNoopApiCallback[*SnTopMeResult](),
	)
	switch {
	case err != nil:
		return 0, err
	case answer == nil:
		return 0, errors.New("no answer")
	case answer.Error != nil:
		return 0, errors.New(answer.Error.Message)
	case answer.Me == nil || answer.Me.Row == nil:
		return 0, nil
	}
	return int64(answer.Me.Row.Position), nil
}
