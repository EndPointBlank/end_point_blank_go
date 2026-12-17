package endpointblank

import (
	"errors"
	"fmt"
)

// ErrInvalidURL is returned (wrapped) by AuthorizationHeader and the token
// calls when the URL passed is empty or is not an absolute http or https URL
// with a host. No request is made. The URL itself is never part of the error:
// it could not be parsed, so there is no telling which part of it is a secret.
var ErrInvalidURL = errors.New("endpointblank: an absolute http or https URL with a host is required, such as https://api.example.com/orders")

// ConfigurationError is returned when a setting the SDK cannot work without
// is missing: today, an unset or empty client ID or client secret when the
// SDK builds the Basic header for a call to its own intake. Nothing is sent
// when it is returned, and retrying cannot help.
//
// It is loud on purpose. Interpolating the missing values would send
// "Basic Og==" on every call, which intake answers with a 401: a
// misconfiguration dressed up as a revoked credential.
type ConfigurationError struct {
	Message string
}

func (e *ConfigurationError) Error() string { return e.Message }

// UnauthorizedError is the refusal of an inbound request by the Authorized
// or Authenticated middleware (or the Authorize and Authenticate functions).
//
// StatusCode carries intake's own verdict, so a handler can tell the two
// refusals apart: 401 means the credential was not accepted (re-check or
// re-issue it), 403 means the credential is fine but no grant covers this
// endpoint (ask for one). Any other non-201 answer is carried verbatim, and
// 503 means intake did not answer at all, so the check could not be made.
type UnauthorizedError struct {
	Message    string
	StatusCode int
}

func (e *UnauthorizedError) Error() string { return e.Message }

// NewUnauthorizedError returns an UnauthorizedError. A status of 0 defaults
// to 401, the safe reading of a refusal that arrives with no status attached.
func NewUnauthorizedError(message string, status int) *UnauthorizedError {
	if status == 0 {
		status = 401
	}
	return &UnauthorizedError{Message: message, StatusCode: status}
}

// TokenOutcome says why one attempt to mint an access token ended the way it
// did, at the granularity a caller can act on.
type TokenOutcome int

const (
	// TokenSuccess is a 2xx carrying a usable mint: a non-empty token and the
	// non-empty base_url to key it under. Nothing else is a success.
	TokenSuccess TokenOutcome = iota + 1
	// TokenCredentialRejected is a 401. Permanent until the credential is
	// re-issued; no amount of retrying changes the answer.
	TokenCredentialRejected
	// TokenRequestRejected is any other 4xx: the environment is not
	// registered, or the request was malformed. Also permanent.
	TokenRequestRejected
	// TokenServerError is a 5xx, or a 2xx that did not produce a usable mint
	// (a body that is not a JSON object, no token, or a token with no
	// base_url). The status stays the real one.
	TokenServerError
	// TokenTransportError means no HTTP status was obtained at all: the
	// network failed, the request timed out, or the retries ran out.
	TokenTransportError
)

func (o TokenOutcome) String() string {
	switch o {
	case TokenSuccess:
		return "success"
	case TokenCredentialRejected:
		return "credential_rejected"
	case TokenRequestRejected:
		return "request_rejected"
	case TokenServerError:
		return "server_error"
	case TokenTransportError:
		return "transport_error"
	}
	return "unknown"
}

// TokenResult is one mint attempt: the verdict, the HTTP status behind it (0
// when no response arrived, or when served from the cache) and the parsed
// body if there was one. On TokenSuccess, Payload carries "token",
// "base_url" (the canonical key it is cached under) and "expired_at".
type TokenResult struct {
	Outcome TokenOutcome
	Status  int
	Payload map[string]any
}

// Token is the minted token on a TokenSuccess result, or "".
func (r TokenResult) Token() string {
	if r.Outcome != TokenSuccess {
		return ""
	}
	s, _ := r.Payload["token"].(string)
	return s
}

// CredentialsNeverSent is the sentence every TokenUnavailableError carries.
// It is the rule, not a detail: an integrator who hits the error during an
// intake outage is looking for the fallback, and has to be told there is none
// by design.
const CredentialsNeverSent = "EndPointBlank never sends this service's client_id/client_secret to a " +
	"provider, so there is no Basic-auth fallback and the call must not be made " +
	"without a token."

// TokenUnavailableError is returned by AuthorizationHeader when no access
// token could be minted for the URL about to be called. Do not handle it by
// sending Basic credentials yourself: the provider is not EndPointBlank and
// must never see this service's credential.
type TokenUnavailableError struct {
	// BaseURL is the URL a token was requested for, stripped to scheme, host,
	// port and path (see StripURL), or "" when it could not be parsed.
	// Userinfo, query and fragment can carry a secret and are kept nowhere on
	// the error.
	BaseURL string
	// Failure is the outcome and HTTP status of the failed mint made for this
	// call, without its payload (a 2xx that could not be keyed carries a live
	// token, and intake's body text is not this error's to repeat). Nil only
	// when the error is constructed without one.
	Failure *TokenResult
	// Status is Failure.Status: the HTTP status intake answered the mint
	// with, or 0 when no response arrived.
	Status int
	// Unexpected is true when the mint failed in a way that is a bug rather
	// than an unreachable intake (a request that could not be built). It is
	// reported as TokenTransportError with the error as Cause; its text is
	// deliberately not copied into the message.
	Unexpected bool
	// Cause is the underlying error when Unexpected is true.
	Cause error
}

// NewTokenUnavailableError builds the error for a failed mint of baseURL.
// The URL is stripped (see StripURL) before it is stored or rendered.
func NewTokenUnavailableError(baseURL string, failure *TokenResult, cause error, unexpected bool) *TokenUnavailableError {
	stripped, _ := StripURL(baseURL)
	e := &TokenUnavailableError{BaseURL: stripped, Cause: cause, Unexpected: unexpected}
	if failure != nil {
		e.Failure = &TokenResult{Outcome: failure.Outcome, Status: failure.Status}
		e.Status = failure.Status
	}
	return e
}

// Outcome is the failed mint's TokenOutcome, or 0 when unknown. Branch on it
// to decide whether to retry: TokenTransportError and TokenServerError may
// clear on their own; TokenCredentialRejected and TokenRequestRejected will
// not.
func (e *TokenUnavailableError) Outcome() TokenOutcome {
	if e.Failure == nil {
		return 0
	}
	return e.Failure.Outcome
}

func (e *TokenUnavailableError) Error() string {
	where := e.BaseURL
	if where == "" {
		where = "the requested URL (not shown: it could not be parsed)"
	}
	return fmt.Sprintf("Could not mint an EndPointBlank access token for %s: %s. %s",
		where, tokenFailureReason(e.Failure, e.Unexpected), CredentialsNeverSent)
}

// Unwrap returns Cause.
func (e *TokenUnavailableError) Unwrap() error { return e.Cause }

// tokenFailureReason is the same fixed text in every EndPointBlank SDK:
// never intake's response body or an error's message.
func tokenFailureReason(failure *TokenResult, unexpected bool) string {
	if unexpected {
		return "the token request failed unexpectedly"
	}
	if failure == nil {
		return "the token request failed for an unknown reason"
	}
	http := ""
	if failure.Status != 0 {
		http = fmt.Sprintf(" (HTTP %d)", failure.Status)
	}
	switch failure.Outcome {
	case TokenCredentialRejected:
		return "intake rejected this application's client credential" + http +
			"; retrying cannot help -- re-issue the credential"
	case TokenRequestRejected:
		return "intake refused the token request" + http +
			"; check the URL and that a grant covers the target"
	case TokenServerError:
		return "intake failed to issue a token" + http + "; this may be transient"
	case TokenTransportError:
		return "intake could not be reached (timeout, connection refused or retries " +
			"exhausted); this may be transient"
	}
	return "the token request failed for an unknown reason"
}
