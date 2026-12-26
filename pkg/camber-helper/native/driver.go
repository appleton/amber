// Package native runs local provider CLIs directly. Only Amber's internal
// conversation transport uses ACP frames.
package native

import (
	"context"
	"encoding/json"
)

// Host delivers ordered updates and interactive requests to Amber.
type Host interface {
	Notify(method string, params any) error
	Call(ctx context.Context, method string, params any, result any) error
}

// Driver handles concurrent Amber requests. Close releases all child processes.
type Driver interface {
	Handle(ctx context.Context, method string, params json.RawMessage) (any, error)
	Close()
}
