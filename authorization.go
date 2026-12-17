package endpointblank

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// AuthorizationHeader returns the Authorization header value for an outbound
// call to a provider (another organization's API you are about to call):
// "Bearer <token>", minting a token for that target if none is held.
//
// Pass the URL you are about to call, not a hostname. Userinfo, query and
// fragment are removed before the token request; they are never sent to
// intake, logged, or kept on the error.
//
// This service's client ID and secret are never sent to a provider, so there
// is no Basic fallback. When no token can be obtained (intake unreachable or
// timing out, a 401 for a revoked credential, a 4xx for a URL that resolves
// to no registered environment, a 5xx) it returns a *TokenUnavailableError;
// do not make the call. It returns ErrInvalidURL (wrapped) for a URL that is
// not an absolute http or https URL with a host, and a *ConfigurationError
// when the client ID or secret is missing; no request is made for either.
func AuthorizationHeader(ctx context.Context, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("AuthorizationHeader requires the URL you are about to call: %w", ErrInvalidURL)
	}
	stripped, ok := StripURL(target)
	if !ok {
		return "", fmt.Errorf("AuthorizationHeader: %w", ErrInvalidURL)
	}
	result, err := Tokens().TokenResult(ctx, stripped)
	if err != nil {
		var ce *ConfigurationError
		if errors.As(err, &ce) {
			return "", err
		}
		return "", NewTokenUnavailableError(stripped, &TokenResult{Outcome: TokenTransportError}, err, true)
	}
	if result.Outcome == TokenSuccess {
		return "Bearer " + result.Token(), nil
	}
	return "", NewTokenUnavailableError(stripped, &result, nil, false)
}

// SetBearer sets the Authorization header of an outbound request to a
// provider to "Bearer <token>" for req.URL (see AuthorizationHeader). On an
// error the header is left untouched and the request must not be sent.
func SetBearer(req *http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("SetBearer: %w", ErrInvalidURL)
	}
	header, err := AuthorizationHeader(req.Context(), req.URL.String())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", header)
	return nil
}

// Transport is an http.RoundTripper that authorizes every outbound request
// with a Bearer token minted for its URL (see AuthorizationHeader). When no
// token can be minted the request is not sent and RoundTrip returns the
// error. A 401 from the provider discards the token it was refused, so the
// next request mints a new one; the 401 itself is returned as is.
type Transport struct {
	// Base sends the request; http.DefaultTransport when nil.
	Base http.RoundTripper
}

// NewTransport returns a Transport sending through base.
func NewTransport(base http.RoundTripper) *Transport { return &Transport{Base: base} }

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	header, err := AuthorizationHeader(req.Context(), req.URL.String())
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", header)
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(out)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		Tokens().Invalidate(header[len("Bearer "):])
	}
	return resp, err
}
