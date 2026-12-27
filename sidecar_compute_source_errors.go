//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_compute_source_errors.go -- what the core's and a daemon's errors about
// compute tell a screen (sidecar_compute_errors.go).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"github.com/urnetwork/sidecar"
)

var (
	// What Compute answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarComputeNoCore = errors.New("compute: this Sidecar has no core, local or remote")
	// What Models answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarModelsNoCore = errors.New("models: this Sidecar has no core, local or remote")
)

// The plan is not what was reviewed: its price, the network or the paid
// period moved. Nothing was sent.
var errSidecarComputeReviewMoved = fmt.Errorf("%w: the plan is not the one reviewed", errSidecarComputeRequest)

// A refusal api answered with a code, for the methods that answer no JSON: its text names the code alone.
type sidecarComputeRefusalError struct {
	code string
	// for a purchase past a limit, the most that can be bought now, and how long
	// until something can; 0 when it was not said
	maxNanoUsd  int64
	retryMillis int64
}

func sidecarComputeRefusalErrorOf(refusal *sidecarComputeRefusal) *sidecarComputeRefusalError {
	return &sidecarComputeRefusalError{code: refusal.Code, maxNanoUsd: refusal.MaxNanoUsd, retryMillis: int64(refusal.RetryAfterMs)}
}

func (self *sidecarComputeRefusalError) Error() string {
	return "compute refused: " + self.code
}

type sidecarComputeRefusal struct {
	Code         string `json:"code"`
	RetryAfterMs uint32 `json:"retry_after_ms,omitempty"`
	MaxNanoUsd   int64  `json:"max_nano_usd,omitempty"`
}

// The refusal reply's shape, the daemon's DaemonComputeRefusalReply.
type sidecarComputeRefusalReply struct {
	Refusal *sidecarComputeRefusal `json:"refusal"`
}

// The refusal a remote answer is, nil for any other answer.
func sidecarComputeRemoteRefusal(answer string) *sidecarComputeRefusal {
	reply := &sidecarComputeRefusalReply{}
	if json.Unmarshal([]byte(answer), reply) == nil && reply.Refusal != nil && reply.Refusal.Code != "" {
		return reply.Refusal
	}
	return nil
}

// An answer of Compute()'s as reply, or the refusal it is.
func sidecarComputeReadJson(word string, err error, reply any) error {
	if err != nil {
		return sidecarComputePlansReadError(err)
	}
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		return sidecarComputePlansReadError(&sidecarComputeRefusalError{code: refusal.Code})
	}
	return json.Unmarshal([]byte(word), reply)
}

// Whether the service refused for the pause of the network's compute, as the core
// says it here or its daemon does.
func sidecarComputeHeld(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrComputeHold) || errors.As(err, &refusal) && refusal.Reason == sidecar.DaemonReasonComputeHold
}

// What a read's error tells the sheet.
func sidecarComputePlansReadError(err error) error {
	var refusal *sidecarComputeRefusalError
	var apiErr *sidecar.SidecarApiError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarComputeNoCore), errors.Is(err, ErrSidecarComputeNotBuilt):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case sidecarComputeHeld(err):
		return &sidecarReadError{id: SidecarComputeErrorHold}
	case errors.As(err, &refusal):
		return &sidecarReadError{id: sidecarComputeErrorIdOf(refusal.code)}
	case errors.As(err, &apiErr) && apiErr.Code != "":
		return &sidecarReadError{id: sidecarComputeErrorIdOf(apiErr.Code)}
	case errors.Is(err, errSidecarRemoteOffline), errors.As(err, &netErr):
		return &sidecarReadError{offline: true}
	}
	return err
}

// What the error of an act tells. sent is whether the request may have left:
// one that did not, or that was refused, changed nothing.
func sidecarComputePlansActError(err error, sent bool) error {
	var refusal *sidecarComputeRefusalError
	var apiErr *sidecar.SidecarApiError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarComputeReviewMoved), errors.Is(err, sidecar.ErrComputeReviewMoved):
		return &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	case sidecarComputeHeld(err):
		return &sidecarComputeActError{id: SidecarComputeErrorHold, refused: true}
	case errors.As(err, &refusal):
		return &sidecarComputeActError{
			id: sidecarComputeErrorIdOf(refusal.code), refused: true, maxNanoUsd: refusal.maxNanoUsd, retryMillis: refusal.retryMillis,
		}
	case errors.As(err, &apiErr) && apiErr.Code != "":
		return &sidecarComputeActError{
			id: sidecarComputeErrorIdOf(apiErr.Code), refused: true, maxNanoUsd: apiErr.MaxNanoUsd, retryMillis: int64(apiErr.RetryAfterMs),
		}
	}
	id, _ := sidecarComputeActErrorOf(sidecarComputePlansReadError(err))
	return &sidecarComputeActError{id: id, refused: !sent}
}
