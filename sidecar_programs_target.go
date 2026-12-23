//go:build !ios_extension && (!js || sidecar_page)

// QD-2139 preserves every flat string map. Only an object of inputs
// alongside the exact enclave name requests an attended remote entry.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// A legacy reader refuses the nested object as a non-string input.
// Decode once into the reviewed shape before selecting any backend.
func sidecarProgramRunInputs(text string) (map[string]string, string, error) {
	if text == "" {
		return map[string]string{}, "", nil
	}
	raw, err := sidecar.CanonicalJson([]byte(text))
	if err != nil {
		return nil, "", errSidecarProgramsRequest
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, "", errSidecarProgramsRequest
	}
	target := ""
	if entries, nested := fields["inputs"].(map[string]any); nested {
		name, ok := fields["enclave"].(string)
		if !ok || len(fields) != 2 || !sidecar.ValidProgramEnclaveTarget(name) {
			return nil, "", errSidecarProgramsRequest
		}
		target = name
		fields = entries
	}
	inputs := make(map[string]string, len(fields))
	for name, raw := range fields {
		value, ok := raw.(string)
		if !ok {
			return nil, "", errSidecarProgramsRequest
		}
		inputs[name] = value
	}
	return inputs, target, nil
}
