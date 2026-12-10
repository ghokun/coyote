package api

import (
	"errors"
	"fmt"
	"net/http"
)

// Stable machine-readable error codes. Clients key off these, never off
// message text. New codes may be added in /v1; existing ones never change.
const (
	CodeTaskNotFound      = "task_not_found"
	CodeIllegalTransition = "illegal_transition"
	CodeInvalidArgument   = "invalid_argument"
	CodeNoStore           = "no_store"
	CodeMessageNotFound   = "message_not_found"
	CodeUnauthorized      = "unauthorized"
	CodeForbidden         = "forbidden"
	CodeScenarioNotFound  = "scenario_not_found"
	CodePublishDisabled   = "publish_disabled"
	CodeInternal          = "internal"
)

// NotFoundError maps to HTTP 404.
type NotFoundError struct{ ID string }

func (e *NotFoundError) Error() string { return "task not found: " + e.ID }

// ErrNotFound builds a missing-task error.
func ErrNotFound(id string) error { return &NotFoundError{ID: id} }

// IsNotFound reports whether err is a missing-task error.
func IsNotFound(err error) bool {
	var e *NotFoundError
	return errors.As(err, &e)
}

// ConflictError maps to HTTP 409 (illegal lifecycle transition or a
// request that cannot be satisfied, e.g. missing credentials).
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// ErrConflict builds an illegal-transition error.
func ErrConflict(msg string) error { return &ConflictError{Msg: msg} }

// IsConflict reports whether err is an illegal-transition error.
func IsConflict(err error) bool {
	var e *ConflictError
	return errors.As(err, &e)
}

// BadRequestError maps to HTTP 400.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

// ErrBadRequest builds a malformed-request error.
func ErrBadRequest(msg string) error { return &BadRequestError{Msg: msg} }

// IsBadRequest reports whether err is a malformed-request error.
func IsBadRequest(err error) bool {
	var e *BadRequestError
	return errors.As(err, &e)
}

// NoStoreError maps to HTTP 400 with code no_store: the task has no
// --store, so there are no messages to read.
type NoStoreError struct{ ID string }

func (e *NoStoreError) Error() string { return "task has no store configured" }

// ErrNoStore builds a no-store error.
func ErrNoStore(id string) error { return &NoStoreError{ID: id} }

// MessageNotFoundError maps to HTTP 404 with code message_not_found.
type MessageNotFoundError struct{ ID int64 }

func (e *MessageNotFoundError) Error() string { return fmt.Sprintf("message not found: %d", e.ID) }

// ErrMessageNotFound builds a missing-message error.
func ErrMessageNotFound(id int64) error { return &MessageNotFoundError{ID: id} }

// ScenarioNotFoundError maps to HTTP 404 with code scenario_not_found.
type ScenarioNotFoundError struct{ ID string }

func (e *ScenarioNotFoundError) Error() string { return "scenario run not found: " + e.ID }

// ErrPublishDisabled is returned for a scenario with rules when the daemon
// was not started with --allow-publish.
var ErrPublishDisabled = errors.New("this scenario publishes messages; start the daemon with --allow-publish to permit that")

// Classify maps err to its stable code and HTTP status. Unknown errors are
// internal/500.
func Classify(err error) (code string, status int) {
	var ns *NoStoreError
	var mn *MessageNotFoundError
	var sn *ScenarioNotFoundError
	switch {
	case errors.As(err, &sn):
		return CodeScenarioNotFound, http.StatusNotFound
	case errors.Is(err, ErrPublishDisabled):
		return CodePublishDisabled, http.StatusForbidden
	case errors.As(err, &mn):
		return CodeMessageNotFound, http.StatusNotFound
	case IsNotFound(err):
		return CodeTaskNotFound, http.StatusNotFound
	case IsConflict(err):
		return CodeIllegalTransition, http.StatusConflict
	case errors.As(err, &ns):
		return CodeNoStore, http.StatusBadRequest
	case IsBadRequest(err):
		return CodeInvalidArgument, http.StatusBadRequest
	default:
		return CodeInternal, http.StatusInternalServerError
	}
}

// Error is the client-side form of a daemon error response.
type Error struct {
	Status  int
	Code    string
	Message string
	Cause   string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("daemon error: HTTP %d", e.Status)
	}
	return fmt.Sprintf("daemon error (HTTP %d, %s): %s", e.Status, e.Code, e.Message)
}

// HasCode reports whether err is a daemon error with the given code.
func HasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
