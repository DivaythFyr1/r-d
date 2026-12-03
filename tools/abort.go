package tools

import (
	"context"
	"sync"
)

var (
	abortMu               sync.RWMutex
	abortCtx, abortCancel = context.WithCancel(context.Background())
)

// AbortContext is cancelled once the user asked the program to stop.
// Requests made with Request are bound to it, so they are interrupted too.
func AbortContext() context.Context {
	abortMu.RLock()
	defer abortMu.RUnlock()
	return abortCtx
}

// TriggerAbort asks every running download to stop.
func TriggerAbort() {
	abortMu.RLock()
	defer abortMu.RUnlock()
	abortCancel()
}

// Aborted reports whether TriggerAbort was called (and not reset since).
func Aborted() bool {
	return AbortContext().Err() != nil
}

// ResetAbort makes new downloads possible again after an abort, e.g. when the
// GUI starts the next run. Call it only while nothing is downloading.
func ResetAbort() {
	abortMu.Lock()
	defer abortMu.Unlock()
	if abortCtx.Err() != nil {
		abortCtx, abortCancel = context.WithCancel(context.Background())
	}
}
