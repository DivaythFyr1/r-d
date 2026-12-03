package tools

import "context"

var abortCtx, abortCancel = context.WithCancel(context.Background())

// AbortContext is cancelled once the user asked the program to stop.
// Requests made with Request are bound to it, so they are interrupted too.
func AbortContext() context.Context {
	return abortCtx
}

// TriggerAbort asks every running download to stop.
func TriggerAbort() {
	abortCancel()
}

// Aborted reports whether TriggerAbort was called.
func Aborted() bool {
	return abortCtx.Err() != nil
}
