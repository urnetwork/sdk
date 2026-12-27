// A month's charges are read only through a live compute handle.
package main

import "testing"

// A missing handle answers no statement across the generated C boundary.
func TestSidecarComputeStatementRequiresHandle(t *testing.T) {
	if urnet_sidecar_compute_statement(0, nil, nil) != nil {
		t.Fatal("returned a statement without a compute handle")
	}
}
