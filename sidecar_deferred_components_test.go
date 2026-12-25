//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A panic in the work that follows the identity ends that work alone: the app runs on, its sidecar keeps the identity,
// and it closes in time.
func TestEnrolledSidecarOutlivesAPanicInItsDeferredWork(t *testing.T) {
	panicked := make(chan struct{})
	local := newTestEnrolledSidecarWith(t, func() {
		defer close(panicked)
		panic(errors.New("a synthetic panic"))
	})
	select {
	case <-panicked:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the work that follows the identity never ran")
	}
	if local.Core().Identity() == nil {
		t.Error("the sidecar lost its identity")
	}
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	if err := local.CloseAndWait(ctx); err != nil {
		t.Errorf("close: %v", err)
	}
}
