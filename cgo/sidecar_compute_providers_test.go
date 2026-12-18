// Provider controls must fail closed across the generated C boundary when
// the application has no active compute handle.
package main

import "testing"

// A missing handle can neither reveal a provider question nor confirm it.
func TestSidecarComputeOverrunRequiresHandle(t *testing.T) {
	if urnet_sidecar_compute_providers(0, nil) != nil {
		t.Fatal("returned providers without a compute handle")
	}
	if urnet_sidecar_compute_overruns(0, nil, nil) != nil {
		t.Fatal("returned an overrun without a compute handle")
	}
	if urnet_sidecar_compute_answer_overrun(0, nil, nil, nil) {
		t.Fatal("confirmed an answer without a compute handle")
	}
}
