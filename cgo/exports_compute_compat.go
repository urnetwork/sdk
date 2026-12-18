package main

/*
#include <stdint.h>
#include <stdbool.h>
*/
import "C"

import (
	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/internal/computecompat"
)

// Native compatibility only (QD-1982). Keep the old symbols and handle
// validation without exposing retired operations through the Go SDK.

//export urnet_sidecar_compute_packs
func urnet_sidecar_compute_packs(self C.uint64_t, market *C.char, outError **C.char) *C.char {
	defer cgoGuard("urnet_sidecar_compute_packs")
	reader, ok := resolveHandle[*sdk.SidecarCompute](uint64(self), "urnet_sidecar_compute_packs")
	if !ok {
		return nil
	}
	body, err := computecompat.Packs(reader, goString(market))
	if err != nil {
		setErrorOut(outError, err)
		return nil
	}
	return cString(body)
}

//export urnet_sidecar_compute_auto_renew
func urnet_sidecar_compute_auto_renew(self C.uint64_t, changeJson *C.char, outError **C.char) C.bool {
	defer cgoGuard("urnet_sidecar_compute_auto_renew")
	reader, ok := resolveHandle[*sdk.SidecarCompute](uint64(self), "urnet_sidecar_compute_auto_renew")
	if !ok {
		return C.bool(false)
	}
	if err := computecompat.AlreadyOff(reader, goString(changeJson)); err != nil {
		setErrorOut(outError, err)
		return C.bool(false)
	}
	return C.bool(true)
}
