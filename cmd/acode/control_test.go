//go:build unix

package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func waitClosed(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Stopping an in-flight run goes through the run handle, which stores no
// context: it delegates to the controller, which holds the run's CancelFunc.
// Interrupting targets only the current operation and leaves the run alive.
func TestRunHandleStopsThroughItsController(t *testing.T) {
	runCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	control := newRunController(cancel)
	run := &hostRun{control: control}

	opCtx, endOp := control.BeginOperation(runCtx)
	run.Interrupt()
	waitClosed(t, opCtx.Done(), "the interrupted operation")
	if runCtx.Err() != nil {
		t.Fatalf("Interrupt canceled the run context: %v", runCtx.Err())
	}
	endOp()
	if control.Interrupt() {
		t.Fatal("Interrupt reported an operation after it ended")
	}

	run.Terminate()
	waitClosed(t, runCtx.Done(), "the terminated run")
	if !errors.Is(runCtx.Err(), context.Canceled) {
		t.Fatalf("run context error = %v, want context.Canceled", runCtx.Err())
	}
}

// A run handle without a controller is inert rather than a panic: every field
// is set at construction, and the event loop may act on a handle either way.
func TestRunHandleWithoutAControllerIsInert(t *testing.T) {
	run := &hostRun{}
	run.Interrupt()
	run.Terminate()
}
