package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrorCode is an API error.code. Compare Error.Code with these constants
// or with a literal; a code this version does not know is kept as sent.
type ErrorCode string

// The documented error codes.
const (
	// Authentication and limits.
	CodeMissingKey               ErrorCode = "missing_key"
	CodeInvalidKey               ErrorCode = "invalid_key"
	CodeRuntimeCredentialRefused ErrorCode = "runtime_credential_refused"
	CodeInsufficientScope        ErrorCode = "insufficient_scope"
	CodeAuditUnavailable         ErrorCode = "audit_unavailable"
	CodeRateLimited              ErrorCode = "rate_limited"
	CodePlanLimit                ErrorCode = "plan_limit"
	// Requests.
	CodeValidationFailed             ErrorCode = "validation_failed"
	CodeNotFound                     ErrorCode = "not_found"
	CodeInvalidPagination            ErrorCode = "invalid_pagination"
	CodeInvalidFilter                ErrorCode = "invalid_filter"
	CodeInvalidIdempotencyKey        ErrorCode = "invalid_idempotency_key"
	CodeIdempotencyKeyReused         ErrorCode = "idempotency_key_reused"
	CodeIdempotencyRequestInProgress ErrorCode = "idempotency_request_in_progress"
	CodeIdempotencyReplayUnavailable ErrorCode = "idempotency_replay_unavailable"
	CodeBadRequest                   ErrorCode = "bad_request"
	CodeInternalServerError          ErrorCode = "internal_server_error"
	// Applications, environments and API packages.
	CodeHasDependents              ErrorCode = "has_dependents"
	CodeProtected                  ErrorCode = "protected"
	CodeInvalidEnvironmentBaseURLs ErrorCode = "invalid_environment_base_urls"
	CodeAPIPackageAssigned         ErrorCode = "api_package_assigned"
	CodeIntakeSyncFailed           ErrorCode = "intake_sync_failed"
	// Credentials.
	CodeDeleteRefused     ErrorCode = "delete_refused"
	CodeIntakeCredential  ErrorCode = "intake_credential"
	CodeIntakeRejected    ErrorCode = "intake_rejected"
	CodeIntakeUnavailable ErrorCode = "intake_unavailable"
	// Clients, packages and grants.
	CodeInvalidContacts               ErrorCode = "invalid_contacts"
	CodeInvalidPackages               ErrorCode = "invalid_packages"
	CodeInvalidGrants                 ErrorCode = "invalid_grants"
	CodeInvalidManaged                ErrorCode = "invalid_managed"
	CodeClientNotAccepted             ErrorCode = "client_not_accepted"
	CodeClientAccepted                ErrorCode = "client_accepted"
	CodeClientNotManaged              ErrorCode = "client_not_managed"
	CodeAlreadyAMember                ErrorCode = "already_a_member"
	CodeAlreadyInvited                ErrorCode = "already_invited"
	CodeInviteAccepted                ErrorCode = "invite_accepted"
	CodeInviteNotOpen                 ErrorCode = "invite_not_open"
	CodeInviteRateLimited             ErrorCode = "invite_rate_limited"
	CodeNotAnEmailInvite              ErrorCode = "not_an_email_invite"
	CodeClientBeingRemoved            ErrorCode = "client_being_removed"
	CodeClientNotRemovable            ErrorCode = "client_not_removable"
	CodeReturnToNotRegistered         ErrorCode = "return_to_not_registered"
	CodeReturnURLNotRegistered        ErrorCode = "return_url_not_registered"
	CodeOwnerEmailMissing             ErrorCode = "owner_email_missing"
	CodeManagedClientHasCredentials   ErrorCode = "managed_client_has_credentials"
	CodeAPIPackageNotFound            ErrorCode = "api_package_not_found"
	CodeEnvironmentNotFound           ErrorCode = "environment_not_found"
	CodeAlreadyAssigned               ErrorCode = "already_assigned"
	CodeNothingPublishedInEnvironment ErrorCode = "nothing_published_in_environment"
	CodeApplicationNotFound           ErrorCode = "application_not_found"
	CodeEndpointNotFound              ErrorCode = "endpoint_not_found"
	CodeEnvironmentNotInApplication   ErrorCode = "environment_not_in_application"
	CodeAlreadyGranted                ErrorCode = "already_granted"
	CodeGrantRevokedConcurrently      ErrorCode = "grant_revoked_concurrently"
	// Warnings (in a 2xx body's warnings, never an error).
	CodeAssignmentDerivesNothing ErrorCode = "assignment_derives_nothing"
	// This SDK's own: a request that never got an answer, one that could not
	// be sent, and an answer it could not read. The API never sends them.
	CodeConnectionError ErrorCode = "connection_error"
	CodeRequestError    ErrorCode = "request_error"
	CodeInvalidResponse ErrorCode = "invalid_response"
)

// DocumentedCodes lists every code the management API documents.
var DocumentedCodes = []ErrorCode{
	CodeMissingKey, CodeInvalidKey, CodeRuntimeCredentialRefused, CodeInsufficientScope, CodeAuditUnavailable,
	CodeRateLimited, CodePlanLimit, CodeValidationFailed, CodeNotFound, CodeInvalidPagination, CodeInvalidFilter,
	CodeInvalidIdempotencyKey, CodeIdempotencyKeyReused, CodeIdempotencyRequestInProgress,
	CodeIdempotencyReplayUnavailable, CodeBadRequest, CodeInternalServerError, CodeHasDependents, CodeProtected,
	CodeInvalidEnvironmentBaseURLs, CodeAPIPackageAssigned, CodeIntakeSyncFailed, CodeDeleteRefused,
	CodeIntakeCredential, CodeIntakeRejected, CodeIntakeUnavailable, CodeInvalidContacts, CodeInvalidPackages,
	CodeInvalidGrants, CodeInvalidManaged, CodeClientNotAccepted, CodeClientAccepted, CodeClientNotManaged,
	CodeAlreadyAMember, CodeAlreadyInvited, CodeInviteAccepted, CodeInviteNotOpen, CodeInviteRateLimited,
	CodeNotAnEmailInvite, CodeClientBeingRemoved, CodeClientNotRemovable, CodeReturnToNotRegistered,
	CodeReturnURLNotRegistered, CodeOwnerEmailMissing, CodeManagedClientHasCredentials, CodeAPIPackageNotFound,
	CodeEnvironmentNotFound, CodeAlreadyAssigned, CodeNothingPublishedInEnvironment, CodeApplicationNotFound,
	CodeEndpointNotFound, CodeEnvironmentNotInApplication, CodeAlreadyGranted, CodeGrantRevokedConcurrently,
	CodeAssignmentDerivesNothing,
}

// Error classes. Match an *Error against them with errors.Is:
//
//	if errors.Is(err, management.ErrNotFound) { ... }
//
// ErrIdempotencyReplayUnavailable also matches ErrConflict, and
// ErrServiceUnavailable also matches ErrServer.
var (
	// ErrBadRequest is a 400: invalid_pagination, invalid_idempotency_key,
	// bad_request and any other 400.
	ErrBadRequest = errors.New("management: bad request")
	// ErrAuthentication is a 401: missing_key, invalid_key,
	// runtime_credential_refused.
	ErrAuthentication = errors.New("management: authentication failed")
	// ErrPlanLimit is a 402 plan_limit: the plan's limit is reached.
	ErrPlanLimit = errors.New("management: plan limit reached")
	// ErrInsufficientScope is a 403 insufficient_scope: a read key tried to
	// write.
	ErrInsufficientScope = errors.New("management: insufficient scope")
	// ErrNotFound is a 404 not_found: no such resource in your organization.
	ErrNotFound = errors.New("management: not found")
	// ErrConflict is a 409: idempotency_request_in_progress,
	// intake_credential, grant_revoked_concurrently and any other 409.
	ErrConflict = errors.New("management: conflict")
	// ErrIdempotencyReplayUnavailable is a 409
	// idempotency_replay_unavailable: an earlier request with this
	// Idempotency-Key succeeded and its answer held a secret shown once (a
	// credential's create or rotate) or a single-use link (a portal session).
	// The first request did take effect: read the resource (Error.Location
	// names it) instead of retrying, and rotate the credential if its secret
	// was lost; for a portal session, create a new one with a new key.
	ErrIdempotencyReplayUnavailable = errors.New("management: idempotency replay unavailable")
	// ErrValidationFailed is a 422 validation_failed; Details lists the
	// invalid fields.
	ErrValidationFailed = errors.New("management: validation failed")
	// ErrRequestRefused is any other 422: the request was understood and
	// refused (has_dependents, already_assigned, ...).
	ErrRequestRefused = errors.New("management: request refused")
	// ErrRateLimited is a 429; RetryAfter says how long to wait.
	ErrRateLimited = errors.New("management: rate limited")
	// ErrServer is a 5xx.
	ErrServer = errors.New("management: server error")
	// ErrServiceUnavailable is a 503 (audit_unavailable,
	// intake_unavailable): nothing was changed, and it is safe to retry.
	ErrServiceUnavailable = errors.New("management: service unavailable")
	// ErrConnection means no response arrived (connection refused or
	// dropped, DNS, TLS, timeout).
	ErrConnection = errors.New("management: connection error")
	// ErrInvalidResponse is a 2xx this SDK could not read.
	ErrInvalidResponse = errors.New("management: invalid response")
	// ErrInvalidArgument is returned, before any request, for an empty or
	// dot-segment id, a limit outside 1..100 or a bad Idempotency-Key.
	ErrInvalidArgument = errors.New("management: invalid argument")
)

// Error is a management API request that did not succeed. The management
// key is never part of it.
type Error struct {
	// Code is the API's error.code, or "http_<status>" for an error body that
	// is not the API's JSON shape (say an HTML page from a proxy).
	Code ErrorCode
	// Message is the API's human-readable error.message.
	Message string
	// Details is the API's error.details when it is an object (field errors
	// for validation_failed, published_in for
	// nothing_published_in_environment), else nil.
	Details map[string]any
	// RawDetails is error.details as sent, whatever its shape.
	RawDetails json.RawMessage
	// Status is the HTTP status, or 0 when no response arrived.
	Status int
	// RetryAfter is the Retry-After header, when there was one.
	RetryAfter *time.Duration
	// Method and Path are the request's method and path under the base URL
	// (no query string).
	Method, Path string
	// Location is the Location header, when there was one.
	Location string

	class error
	cause error
}

func (e *Error) Error() string {
	where := ""
	if e.Method != "" && e.Path != "" {
		where = fmt.Sprintf(" (%s %s)", e.Method, e.Path)
	}
	status := ""
	if e.Status != 0 {
		status = fmt.Sprintf("%d ", e.Status)
	}
	return fmt.Sprintf("%s%s: %s%s", status, e.Code, e.Message, where)
}

// Is matches the error's class (ErrNotFound, ErrConflict, ...).
func (e *Error) Is(target error) bool {
	if target == nil || e.class == nil {
		return false
	}
	if target == e.class {
		return true
	}
	switch e.class {
	case ErrIdempotencyReplayUnavailable:
		return target == ErrConflict
	case ErrServiceUnavailable:
		return target == ErrServer
	}
	return false
}

// Unwrap returns the context error of a request cancelled by its context.
func (e *Error) Unwrap() error { return e.cause }

var classByCode = map[ErrorCode]error{
	CodeMissingKey:                   ErrAuthentication,
	CodeInvalidKey:                   ErrAuthentication,
	CodeRuntimeCredentialRefused:     ErrAuthentication,
	CodeInsufficientScope:            ErrInsufficientScope,
	CodePlanLimit:                    ErrPlanLimit,
	CodeNotFound:                     ErrNotFound,
	CodeValidationFailed:             ErrValidationFailed,
	CodeRateLimited:                  ErrRateLimited,
	CodeIdempotencyReplayUnavailable: ErrIdempotencyReplayUnavailable,
	CodeAuditUnavailable:             ErrServiceUnavailable,
	CodeIntakeUnavailable:            ErrServiceUnavailable,
	CodeInternalServerError:          ErrServer,
	CodeConnectionError:              ErrConnection,
	CodeInvalidResponse:              ErrInvalidResponse,
}

var classByStatus = map[int]error{
	400: ErrBadRequest,
	401: ErrAuthentication,
	402: ErrPlanLimit,
	403: ErrInsufficientScope,
	404: ErrNotFound,
	409: ErrConflict,
	422: ErrRequestRefused,
	429: ErrRateLimited,
	503: ErrServiceUnavailable,
}

// errorClass is the class an error is raised as: by code first, then by
// status; nil (the base Error) otherwise.
func errorClass(code ErrorCode, status int) error {
	if c, ok := classByCode[code]; ok {
		return c
	}
	if c, ok := classByStatus[status]; ok {
		return c
	}
	if status >= 500 {
		return ErrServer
	}
	return nil
}
