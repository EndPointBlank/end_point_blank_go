# Changelog

## 0.1.1

### Security

- **A JSON request body over 1 MiB is no longer sent unmasked (sc-1795).** Only the first 1 MiB of a
  body is copied into the request record. Part of a JSON document does not parse, so a rule with a
  `Path` (such as `$.password`) masked nothing in it and the copy was sent as it was. When a rule
  targets the request body, such a body is now reported as
  `[redacted: over 1048576 bytes, too large to mask]`. Bodies up to 1 MiB were already masked whole.

### Fixed

- **Documentation.** The endpoint registration examples declared versions as `"v1"`, which never
  matches the `"1"` that `FindVersion` reads from a request. They now use `"1"`, and the README says
  why. A route already registered as `"v1"` should change to `"1"`: until it does, its calls are not
  counted against that version and its `Deprecation` and `Sunset` headers are never sent.

## 0.1.0

First release of the Go SDK, a port of the Python SDK (end-point-blank-py 0.14.0) with the same
wire contract.

### Added

- **Configuration.** `Configure(...)` with functional options, `ENDPOINTBLANK_*` environment
  fallbacks resolved at read time, the shared `cache_ttl` rule (`0` disables, negative refused,
  whole seconds only), `WithTrustProxyHeaders`, `WithDeriveBaseURLFromClientID` with the
  organization-slug rule (`ClientIDSlug`), a separate log base URL, `LogDirect` / `LogDelayed`
  with a worker count, masking rules and hook, version finder, route-pattern function, token TTL
  and application version. `Reset()` restores the defaults.
- **Outbound access tokens.** `AuthorizationHeader`, `SetBearer` and the `Transport`
  round-tripper mint and cache a Bearer token per application environment (longest path-prefix
  match on intake's canonical base URL, refreshed two minutes before expiry). Userinfo, query and
  fragment are stripped before the request (`StripURL`). When no token can be minted the call
  fails with `TokenUnavailableError`, never falling back to Basic credentials.
- **Inbound middleware.** `Middleware` reports requests, responses and panics; `Authorized` and
  `Authenticated` check the caller with EndPointBlank (`Authorize` / `Authenticate` for routers
  without `http.Handler` middleware). The route pattern is read from `Request.Pattern` (Go 1.23+),
  a configured function or `WithRoutePattern`, and normalized to `/students/{id}`. Refusals carry
  intake's status (401, 403, ..., 503 when intake did not answer). Granted results are cached for
  the cache TTL. `Deprecation` and `Sunset` headers are added for a deprecated version.
- **Reporting.** Request, response, log and error records with the sensitive-header list removed
  (read-only: `SensitiveHeaderNames`, `IsSensitiveHeader`), client-side masking (JSONPath subset
  and RE2 regex with `$n` backreferences), string, JSON and XML truncators, the reported base URL (`X-Forwarded-*`, last hop) and source IP.
  `ReportError`, `Log*`, an `slog.Handler` (`NewSlogHandler`) and `Flush`.
- **Endpoint registration.** `RegisterEndpoints`, `EndpointsForPattern` and a `Router` that
  remembers the routes registered on a `ServeMux`.
- **Management API client** (`management` package): every resource of the organization
  management API, including managed clients (`ForManagedClient`), `owner_email`, claim invites and
  portal sessions; `Page` and `Iterator` (with `All()` on Go 1.23+); retries with reused
  Idempotency-Keys; typed error classes matched with `errors.Is`.
- Every call to intake sends `x-epb-sdk: go/0.1.0`.
