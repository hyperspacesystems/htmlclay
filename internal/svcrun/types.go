// Package svcrun supervises headless service workers: the locked-down Node
// processes that run an HTML file's service code. It owns their cold start,
// their idle stop, their crash backoff, and the NDJSON conversation with the
// svc.cjs runner, including the calls it makes back into Hyperclay Desktop's powers.
package svcrun

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Status is what a service worker is doing.
type Status string

const (
	StatusStopped    Status = "stopped"
	StatusStarting   Status = "starting"
	StatusRunning    Status = "running"
	StatusRestarting Status = "restarting"
	StatusFailed     Status = "failed"
)

// The codes a failed call answers with.
const (
	CodeNotInstalled = "service_not_installed"
	CodeUnknownOp    = "unknown_op"
	CodeInvalidArgs  = "invalid_args"
	CodeChanged      = "code_changed"
	CodeCrashed      = "service_crashed"
	CodeFailed       = "service_failed"
	CodeTimeout      = "timeout"
	CodeCancelled    = "cancelled"
	CodeTooLarge     = "too_large"
	CodeBusy         = "busy"
	CodeHostStopped  = "host_stopped"
)

// ServiceError is a call that failed, with the code the caller and the service
// code see.
type ServiceError struct {
	Code    string
	Message string
}

func (e *ServiceError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// Spec is what the manager needs to run one service: its code, the ops it
// offers and how long it may sit idle.
type Spec struct {
	ID          string
	Name        string
	CodeHash    string
	Code        string
	Ops         map[string]htmlfileapps.OpSpec
	Powers      []string
	KeepRunning bool
	IdleTimeout time.Duration
}

// CallerInfo is who asked for an op, for the activity log and the questions.
type CallerInfo struct {
	Kind   string `json:"kind,omitempty"`
	Label  string `json:"label,omitempty"`
	Origin string `json:"origin,omitempty"`
}

// CallRequest is one op call.
type CallRequest struct {
	Op         string
	Args       json.RawMessage
	Caller     CallerInfo
	Timeout    time.Duration
	OnProgress func(json.RawMessage)
}

// PowerCall is one call of a power the service made, brokered back to Go.
type PowerCall struct {
	ID     string
	Power  string
	Method string
	Args   json.RawMessage
	// OnEvent streams a command's output back while the call runs.
	OnEvent func(stream string, data json.RawMessage)
}

// PowerReply is what a power call answers.
type PowerReply struct {
	OK      bool
	Value   json.RawMessage
	Code    string
	Message string
}

// State is one service's state, for Settings and the panel.
type State struct {
	ServiceID   string
	ServiceName string
	Status      Status
	PID         int
	StartedAt   time.Time
	LastError   string
	ActiveCalls int
	KeepRunning bool
	CodeHash    string
}

// Failed answers a call with a service error.
func Failed(code, format string, args ...any) *ServiceError {
	return &ServiceError{Code: code, Message: fmt.Sprintf(format, args...)}
}
