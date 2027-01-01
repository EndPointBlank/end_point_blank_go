# EndPointBlank (Go)

Go SDK for [EndPointBlank](https://endpointblank.com) (`net/http`, and any router built on it):
authorize service-to-service API calls, report endpoint versions, and see which clients still call
deprecated API versions. It covers endpoint tracking, request authorization,
error/request/response/log reporting, client-side data masking, and the organization management
API.

## Installation

```sh
go get github.com/EndPointBlank/end_point_blank_go
```

```go
import endpointblank "github.com/EndPointBlank/end_point_blank_go"
import "github.com/EndPointBlank/end_point_blank_go/management"
```

Requires **Go >= 1.22**. The SDK uses only the standard library. `Request.Pattern` (the matched
`ServeMux` route) is read automatically on Go 1.23 and later; on Go 1.22 see
[The `path` is the route pattern](#the-path-is-the-route-pattern).

## Quick start

```go
package main

import (
	"log"
	"net/http"

	endpointblank "github.com/EndPointBlank/end_point_blank_go"
)

func main() {
	if err := endpointblank.Configure(
		endpointblank.WithClientID("your-client-id"),
		endpointblank.WithClientSecret("your-client-secret"),
		endpointblank.WithAppName("my-app"),
		endpointblank.WithEnvironment("production"),
	); err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/users", listUsers)

	// Wrap the outermost handler to report requests/responses/errors automatically.
	log.Fatal(http.ListenAndServe(":8080", endpointblank.Middleware(mux)))
}
```

That's it: every request and response passing through the wrapped handler is now reported to
EndPointBlank, and panics are captured and sent as error reports.

## Configuration

Call `endpointblank.Configure(...)` once at startup. Only the options you pass are updated;
everything else keeps its current value. `Configure` checks every option before it applies any of
them, so a bad value returns an error and changes nothing. `endpointblank.Reset()` restores the
defaults and empties the authorization and token caches (useful in tests).

A subset of settings also fall back to `ENDPOINTBLANK_*` environment variables so the library
works with zero code changes in 12-factor deployments. **Precedence for those settings is:**

```
explicit Configure(...) value  >  ENDPOINTBLANK_* environment variable  >  built-in default
```

Precedence is resolved at *read* time (not at start-up), so setting the env var after the process
has started but before the first call still takes effect as long as `Configure` wasn't called
with an explicit value for that setting. `endpointblank.CurrentConfiguration()` returns a snapshot
of the resolved settings.

| `Configure` option | Env var fallback | Default | Notes |
|---|---|---|---|
| `WithClientID` | `ENDPOINTBLANK_CLIENT_ID` | `""` | Your EndPointBlank client ID. |
| `WithClientSecret` | `ENDPOINTBLANK_CLIENT_SECRET` | `""` | Your EndPointBlank client secret. |
| `WithBaseURL` | `ENDPOINTBLANK_BASE_URL` | `https://in.endpointblank.com` | Control-plane API (authorize/authenticate, access tokens, endpoint updates). A URL ending in `/api` is refused: the SDK appends `/api/...` itself. So is one with userinfo (`user:password@`), which would otherwise be printed wherever the URL is logged. |
| `WithLogBaseURL` | `ENDPOINTBLANK_LOG_BASE_URL` | `https://log.endpointblank.com` | Log-plane API (requests/responses/logs/application errors). Refused with `/api` or userinfo, like `WithBaseURL`. |
| `WithAppName` | `ENDPOINTBLANK_APP_NAME` | `""` | Application name reported to the API. |
| `WithEnvironment` | `ENDPOINTBLANK_ENV` | `""` | Runtime environment name (e.g. `"production"`). |
| `WithWorkerCount` | — | `4` | Number of background goroutines used with `LogDelayed`. Must be >= 1. |
| `WithLogMode` | — | `LogDirect` | `LogDirect` sends each report before returning; `LogDelayed` queues onto background workers (call `Flush` before exit). |
| `WithVersionFinder` | — | none | `func(*http.Request) string` for custom API-version detection, overriding the built-in header/query/path lookup. |
| `WithRoutePatternFunc` | — | none | `func(*http.Request) string` reading the matched route from a router other than `ServeMux` (chi, gorilla/mux, ...). |
| `WithApplicationVersion` | — | `""` | The app version sent in endpoint updates. |
| `WithTokenTTL` | — | `0` (intake decides) | Access-token TTL requested from the token endpoint. Whole seconds; negative is refused. |
| `WithCacheTTL` | — | `300s` | How long a successful authorization is cached (keyed on client auth + path + method). `0` disables the cache. See [Cache TTL](#cache-ttl). |
| `WithTrustProxyHeaders` | — | `true` | Whether the per-request `scheme`/`host`/`port` report honors `X-Forwarded-Proto`/`-Host`/`-Port`. See [Reported base URL](#reported-base-url). |
| `WithMaskingRules` | — | none | Masking rules. See [Data masking](#data-masking). |
| `WithMaskHook` | — | none | `func(payload map[string]any, recordType string) map[string]any` run after rule-based masking. |
| `WithDeriveBaseURLFromClientID` | — | `false` | Derive the intake hostname from a slug-prefixed client ID when no base URL is set. See [Intake hostname from the client ID](#intake-hostname-from-the-client-id). |
| `WithHTTPClient` | — | 3s connect, 5s to response headers | The `*http.Client` used for calls to EndPointBlank. |
| `WithLogger` | — | `slog.Default()` | Where the SDK writes its own diagnostics. It never logs a credential. A diagnostic that would re-enter the `log` package (see [log reporting](#error-requestresponse-and-log-reporting)) goes straight to `os.Stderr`. |

### Cache TTL

The SDKs all follow the same `cache_ttl` rule; in Go it is a `time.Duration`:

| `WithCacheTTL` | Meaning |
|---|---|
| option left out | the default, 300 seconds (or the value an earlier `Configure` call set) |
| `0` | the authorization cache is disabled |
| a positive whole number of seconds | that long |
| a negative value | refused with an error: use `0` to disable the cache |
| not a whole number of seconds (`1500 * time.Millisecond`) | refused: every SDK reads `cache_ttl` as integer seconds |

The error is returned by `Configure` itself, before it applies any option, so a bad value stops
your application at startup rather than on its first authorized request.

### Reported base URL

Every request payload carries the base URL the *caller* used, as three separate fields:
`scheme`, `host` and `port`. A field that cannot be resolved is left out rather than sent as
null. EndPointBlank uses these to fill in an application environment's base URL for you, instead
of asking someone to type it.

By default the library honors `X-Forwarded-Proto`, `X-Forwarded-Host` and `X-Forwarded-Port`,
reading the **last** comma-separated hop. It resolves them the same way the Ruby, JS, Java,
Elixir and Python clients do, so all of them answer identically for the same request.

**Turn this off if your application is reachable directly, with no proxy in front of it**, or if
you would rather report nothing than report something a caller could influence:

```go
endpointblank.Configure(endpointblank.WithTrustProxyHeaders(false))
```

With it off, the `X-Forwarded-*` headers are ignored entirely and `scheme`, `host` and `port`
come from the connection and the `Host` header only. It defaults to `true` because most
production deployments sit behind a load balancer, and a client that ignored the forwarded headers
there would confidently report an internal hostname on an internal port. None of these values is
ever used as an identity or authorization key.

### Intake hostname from the client ID

Each organization's intake will answer at its own hostname, `https://<slug>.in.endpointblank.com`,
and every new client ID starts with that slug and a dot (`acima-x7k2mq.ijXI+MVwmrC5xH/9ZuGi...`).
With `WithDeriveBaseURLFromClientID(true)`, the library picks its intake in this order:

1. `WithBaseURL`, or else `ENDPOINTBLANK_BASE_URL`, if either is set;
2. else, if the client ID carries a slug prefix, `https://<slug>.in.endpointblank.com`;
3. else `https://in.endpointblank.com`.

A client ID carries a slug prefix only when the part before its first `.` has the exact shape of
an organization slug and something follows the dot (`endpointblank.ClientIDSlug`). A credential
issued before slugs, including one with a `.` in it such as `my.client`, keeps calling
`https://in.endpointblank.com`.

**This is off by default, and turns on by default in a later release, once DNS and TLS for
`*.in.endpointblank.com` are live.** Leave it off unless EndPointBlank has told you otherwise.
The logs hostname is never derived.

Every call to intake also sends `x-epb-sdk: go/<version>`, so EndPointBlank can tell which SDK
versions use a credential before it moves an organization to another intake.

### `Configure(...)` example

```go
err := endpointblank.Configure(
	endpointblank.WithClientID("your-client-id"),
	endpointblank.WithClientSecret("your-client-secret"),
	endpointblank.WithBaseURL("https://in.endpointblank.com"),
	endpointblank.WithAppName("my-app"),
	endpointblank.WithEnvironment("production"),
	endpointblank.WithLogMode(endpointblank.LogDelayed), // send reports from background workers
	endpointblank.WithWorkerCount(8),
	endpointblank.WithCacheTTL(10*time.Minute),
)
```

### 12-factor / env-var example

With these set in the environment, `Configure()` with no options (or only the ones not covered
by env vars, e.g. `WithLogMode`) is enough:

```sh
export ENDPOINTBLANK_CLIENT_ID="your-client-id"
export ENDPOINTBLANK_CLIENT_SECRET="your-client-secret"
export ENDPOINTBLANK_BASE_URL="https://in.endpointblank.com"
export ENDPOINTBLANK_LOG_BASE_URL="https://log.endpointblank.com"
export ENDPOINTBLANK_APP_NAME="my-app"
export ENDPOINTBLANK_ENV="production"
```

## Usage

### Authorization

`endpointblank.AuthorizationHeader(ctx, url)` builds the `Authorization` header for an outbound
call to a provider (the target: another application you are about to call). It returns
`Bearer <token>`, minting a token for that target if none is held, and nothing else.

```go
// Pass the URL you are about to call, NOT a hostname. Userinfo, query and
// fragment are removed before the token request; they are never sent to
// intake, logged, or kept on the error.
auth, err := endpointblank.AuthorizationHeader(ctx, "https://api.example.com/orders")
var unavailable *endpointblank.TokenUnavailableError
if errors.As(err, &unavailable) {
	// No token could be minted. Do not make the call, and do not send Basic
	// credentials instead: see below.
	log.Printf("%v (outcome=%v)", err, unavailable.Outcome())
	return err
}
req.Header.Set("Authorization", auth)
```

Or let an `http.Client` do it for every request:

```go
client := &http.Client{Transport: endpointblank.NewTransport(nil)} // nil: http.DefaultTransport
resp, err := client.Get("https://api.example.com/orders/42")
```

`endpointblank.SetBearer(req)` sets the header on one `*http.Request`. The `Transport` discards a
token the provider answers 401 to, so the next request mints a new one.

**Your client ID and secret are never sent to a provider.** When no token can be obtained
(EndPointBlank is unreachable or times out, it rejects the credential (401), the URL resolves to no
registered environment (4xx), or it fails (5xx)) the call returns a
`*endpointblank.TokenUnavailableError` instead of falling back to HTTP Basic. Its message says the
token could not be minted and why, in fixed words, never intake's response body or an error's
text. `BaseURL` is the URL you asked about, stripped to scheme, host, port and path; `Failure` is
the outcome and status of the mint made for this call (a `TokenResult` without its payload),
`Outcome()` its `TokenOutcome` and `Status` its HTTP status (`0` when nothing answered), so you can
decide whether a retry can help (`TokenTransportError`, `TokenServerError`) or not
(`TokenCredentialRejected`, `TokenRequestRejected`). A mint that failed for another reason (a bug
or a malformed request, not an unreachable intake) is a `TokenTransportError` with `Unexpected`
true, its error in `Cause` (and `errors.Unwrap`).

An empty URL, or one that is not an absolute http or https URL with a host (another scheme, a
port outside 1..65535), returns an error wrapping `endpointblank.ErrInvalidURL` without making a
request. A missing client ID or secret returns a `*endpointblank.ConfigurationError`: nothing is
sent, and retrying cannot help. The SDK's other calls to its intake refuse to send an empty
credential too, and log the error instead of failing your application: endpoint registration
returns and logs it, `Authorized` / `Authenticated` refuse the request with 503, and the writers
drop the record.

Intake matches the URL against the registered base URLs by longest path prefix, so you do not
need to know how the target registered itself: `https://api.example.com/orders/widgets/42`
resolves to whichever environment owns it. The scheme and host are lowercased and a default or
empty port is dropped, so `HTTPS://API.Example.com:443/orders` is sent as
`https://api.example.com/orders`; the path is kept as written (`endpointblank.StripURL`).

Tokens are cached per application environment (`endpointblank.Tokens()`), keyed on the canonical
base URL intake resolves the request to (not on the URL you passed), so a service that calls
several targets holds a token for each.

The SDK's own calls to EndPointBlank (authorize, token minting, endpoint registration, the
writers) still authenticate with HTTP Basic from the client ID and secret. That is deliberate:
EndPointBlank already holds this service's credential, so minting a token in order to present it
back would buy nothing.

Route authorization itself is enforced by the `Authenticated` and `Authorized` middleware, which
let a request through only when EndPointBlank accepts its caller (the source):

```go
mux := http.NewServeMux()
mux.Handle("GET /protected", endpointblank.Authenticated(http.HandlerFunc(protected)))
mux.Handle("GET /students/{id}", endpointblank.Authorized(http.HandlerFunc(showStudent)))
```

A refused request is answered with intake's own verdict as its status and a JSON body
`{"error": "<message>"}`. Pass `endpointblank.OnRefusal(fn)` to answer it yourself. The
`*endpointblank.UnauthorizedError` carries the status, so your handler can tell the two refusals
apart: 401 means the credential was not accepted, 403 means the credential is fine but no grant
covers this endpoint. They send an integrator to two different places, so they must not be
collapsed:

```go
endpointblank.Authorized(handler, endpointblank.OnRefusal(
	func(w http.ResponseWriter, r *http.Request, err *endpointblank.UnauthorizedError) {
		http.Error(w, err.Message, err.StatusCode)
	}))
```

| intake answered | `StatusCode` |
| --- | --- |
| 401 | `401`: re-check or re-issue the credential |
| 403 | `403`: ask for a grant covering this endpoint |
| any other non-201 | that status, verbatim |
| nothing at all | `503`: the check could not be made |

The check is made on the request's context, up to 3 attempts with the default client's 15-second
timeout each, so an intake that accepts the connection and then stalls can hold an inbound
request for about **45 seconds** before it is answered `503` (an intake that sends no response
headers at all is given up on after 5 seconds per attempt). Put a deadline on the request's
context, or pass a client with a shorter `Timeout` to `WithHTTPClient`, if that is too long.

For routers whose middleware is not an `http.Handler` wrapper, `endpointblank.Authorize(r)` and
`endpointblank.Authenticate(r)` make the same check and return the request carrying the grant, or
the `*UnauthorizedError`.

Both `POST` to `{base_url}/api/authorize` and send the same fields under the same names:

| field | what it is |
| --- | --- |
| `client_auth` | the caller's own `Authorization` header, verbatim: who is calling *you* |
| `path` | the **route pattern**, not the URL that was called: `/students/{id}`, never `/students/42`. See below |
| `http_method` | the request method |
| `endpoint_version` | the version detected (`FindVersion`), or `null`. Drives the deprecation lookup behind the `Deprecation` and `Sunset` headers |
| `source_ip` | the client address, from the first `X-Forwarded-For` hop where present (even with `WithTrustProxyHeaders(false)`) and the connection otherwise. A caller can set it, so it is informational only |

This service's own credential travels in the request's `Authorization` header as Basic, not in
the body.

#### The `path` is the route pattern

EndPointBlank resolves the endpoint by matching `path` exactly against what your application
registered at startup, so the concrete URL matches nothing. On Go 1.23+ the middleware reads the
matched `ServeMux` pattern (`Request.Pattern`) and normalizes it (`GET /students/{id...}` becomes
`/students/{id}`; chi's `{id:[0-9]+}`, gorilla's `{id}`, `:id` and `*path` are normalized the same
way, see `NormalizeRoutePattern`).

For anything else, tell the SDK the pattern:

- `endpointblank.WithRoutePatternFunc(fn)` in `Configure`, reading it from your router (see
  [chi](#chi) below);
- or `r = endpointblank.WithRoutePattern(r, "/students/{id}")` per request;
- on Go 1.22, where `Request.Pattern` does not exist, one of the two above.

It is documented because when it goes wrong the symptom is misleading: an unresolvable path is
refused as a **grant** failure, so a path problem presents as a permissions problem. When no route
pattern is known, the concrete path is sent, since that is better than sending nothing.

Successful `Authorized` results are cached in-process for the cache TTL (default 300 seconds), so
an authorized request does not cost a round trip every time. `Authenticated` never reads or writes
this cache. Each entry's validity is re-checked against the *currently* configured TTL on every
read: lowering it shortens the remaining life of entries already cached, and raising it never
extends an entry past the expiry it was written with. With the cache disabled (`0`), the next
authorization or direct cache call (`endpointblank.AuthCache()`; its `Keys()` embed callers'
`Authorization` headers, so never log them) clears the **entire** cache of
that process. The cache is per process; there is no action that clears every replica's.

A grant also names the service that called you. `Authorized` reads
`data[0].source_application_environment_id` and `data[0].source_organization_id` from
EndPointBlank's `201` and keeps them with the request; the response, log and error records written
for that request carry the environment id. Read them in your handler with
`endpointblank.SourceApplicationEnvironmentID(r.Context())` and
`endpointblank.SourceOrganizationID(r.Context())`. They are cached with the rest of the result, so
a cached request is named too.

### Error, request/response, and log reporting

`endpointblank.Middleware(handler)`:

- gives the request a per-request store in its context, with the id from `X-Request-Id` if
  present, else a generated UUID (`endpointblank.RequestUUID(ctx)`);
- sends the request record before the handler runs (a body with a declared `Content-Length` is
  copied, up to 1 MiB, and handed on whole; a body of unknown length, such as a chunked upload or
  an HTTP/2 stream, is not read, so streaming handlers start at once, and is reported as `null`);
- adds the `Deprecation` and `Sunset` headers when the authorized version is deprecated;
- sends the response record after the handler returns, with the status and headers the caller
  received;
- reports a panic with its stack, records it as a 500 response unless a status was already
  written, and re-panics, so `net/http` or an outer recovery middleware handles it as before.
  A panic with an `*UnauthorizedError` is expected traffic and is not reported as an error.

```go
handler := endpointblank.Middleware(mux) // wraps any http.Handler
```

You can also report directly, e.g. from a background job:

```go
if err := riskyCall(); err != nil {
	endpointblank.ReportError(ctx, err)
}

endpointblank.LogInfo(ctx, "Payment processed", map[string]any{"amount": 42})
endpointblank.LogWarn(ctx, "Slow query", map[string]any{"duration_ms": 812})
endpointblank.LogError(ctx, "Database timeout", nil)
endpointblank.LogFatal(ctx, "Out of memory", nil)
```

Pass the request's context inside a handler so the entry is correlated with the request. To send
your existing `log/slog` output, install the handler, forwarding to a concrete handler of your
own:

```go
slog.SetDefault(slog.New(endpointblank.NewSlogHandler(&endpointblank.SlogHandlerOptions{
	Level: slog.LevelWarn,
	Next:  slog.NewTextHandler(os.Stderr, nil),
})))
```

The SDK's own diagnostics are never sent back through it. Do not forward to
`slog.Default().Handler()` taken before any `slog.SetDefault`: that is stdlib's handler, which
writes through the `log` package, and `slog.SetDefault` points the `log` package back at the new
handler, so the two would call each other forever. `NewSlogHandler` replaces that handler with a
`slog.TextHandler` (Info level) on the `log` package's current output rather than deadlock.

Restoring the old default afterwards (`slog.SetDefault(old)`, as test helpers do) does not point
the `log` package back at stderr: stdlib leaves it writing into the SDK handler. If that handler
then fails to send and the SDK's diagnostic would go to stdlib's default handler, which writes
through the `log` package whose lock the outer `log.Print` holds, the SDK writes the diagnostic
straight to `os.Stderr` instead. Call `log.SetOutput(os.Stderr)` after restoring if you want
`log` output to stop reaching EndPointBlank.

Reports are sent before returning (`LogDirect`, the default, the same as the Python SDK) or queued
onto background goroutines (`LogDelayed`, `WithWorkerCount` workers). All writer failures are
logged (through `WithLogger`); they never fail into your application.

**`LogDirect` puts the log plane on your request path.** Each record is a synchronous `POST` of up
to 3 attempts with a 15-second timeout each. Under `Middleware` that is two of them per request:
the request record before your handler runs, and the response record before the response
completes. Every `Log*` / `ReportError` call, and every record through the `slog` handler, blocks
the same way. A slow or unreachable log plane therefore adds its latency to every request, up to
about 90 seconds each during an outage. **For servers, use `LogDelayed`**:

```go
endpointblank.Configure(
	endpointblank.WithLogMode(endpointblank.LogDelayed),
	endpointblank.WithWorkerCount(4),
)

// On shutdown, after the server has stopped taking requests:
ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
if err := endpointblank.Flush(ctx); err != nil {
	log.Printf("EndPointBlank reports not flushed: %v", err)
}
```

In delayed mode records wait in a queue of 500 per stream (request, response, log, error) and are
sent in batches of up to 4; when the queue is full, new records are dropped with a warning rather
than slowing your application. `Flush` waits for the records queued before it was called. Keep
`LogDirect` for short-lived processes (CLIs, jobs) where every record must be sent before the
process exits and the added latency does not matter.

### Endpoint registration

Publish your route list (and the API versions each serves) to EndPointBlank so it can associate
incoming traffic with known endpoints. `endpointblank.Router` wraps a `ServeMux` and remembers
each route registered through it:

```go
mux := http.NewServeMux()
router := endpointblank.NewRouter(mux)
router.HandleFunc("GET /api/v1/users", listUsers, "1", "2")
router.Handle("POST /api/v1/users", endpointblank.Authorized(http.HandlerFunc(createUser)), "1")

go func() {
	if err := router.Register(context.Background()); err != nil {
		log.Printf("EndPointBlank endpoint registration failed: %v", err)
	}
}()

http.ListenAndServe(":8080", endpointblank.Middleware(router))
```

Or build the list yourself: `endpointblank.RegisterEndpoints(ctx, endpoints)`, with
`endpointblank.EndpointsForPattern("GET /students/{id}", "1")` for each route. A pattern
without a method is registered as GET; HEAD and OPTIONS are not registered. A version's lifecycle
state (current, deprecated) is managed in the EndPointBlank portal.

**Declare a version as the number alone: `"1"`, not `"v1"`.** `FindVersion` reads
`Accept: application/vnd.api.v1+json`, `X-Api-Version: v1`, `?version=v1` and `/v1/` all as `"1"`,
and EndPointBlank compares the two strings exactly. A route declared as `"v1"` is still authorized,
but its calls are not counted against that version, and callers never get its `Deprecation` and
`Sunset` headers. With your own `WithVersionFinder`, declare exactly the strings it returns.

### Data masking

Mask sensitive data **before it leaves your app**. Configure an ordered list of rules; each rule
targets one field and masks by a JSONPath, a regex, or both. (The server-side intake also masks
independently, so this is defense in depth, not a replacement for it.)

```go
endpointblank.Configure(
	endpointblank.WithMaskingRules(
		// Replace any "ssn" field at any depth in the request body.
		endpointblank.MaskingRule{Target: endpointblank.MaskRequestBody, Path: "$..ssn", ReplacementValue: "***"},
		// Keep first/last 4 of a card number in error messages via backreferences.
		endpointblank.MaskingRule{Target: endpointblank.MaskErrorMessage,
			Regex: `(\d{4})-\d{4}-\d{4}-(\d{4})`, ReplacementValue: "$1-****-****-$2"},
	),
	// Optional: runs after the rules; last chance to transform the payload.
	endpointblank.WithMaskHook(func(payload map[string]any, recordType string) map[string]any {
		return payload
	}),
)
```

**Rule fields**

- `Target`: exactly one of `MaskRequestBody`, `MaskRequestHeaders`, `MaskPath`,
  `MaskResponseBody`, `MaskErrorMessage`.
- `Path`: an optional JSONPath (supported subset: `$`, `.name`, `['name']`, `[n]`, `.*` / `[*]`,
  and `..name` for recursive descent). Keys are case-sensitive.
- `Regex`: an optional regular expression, in Go's RE2 syntax (no lookaround or backreferences
  inside the pattern).
- `ReplacementValue`: the replacement string (default `"..."`).
- `Disabled`: set `true` to keep a rule defined but skip it.

**Semantics: path scopes, regex matches within.** With only a `Path`, the selected node is
replaced entirely. With only a `Regex`, every matching string is replaced. With both, the regex is
applied only within the path-selected node(s). When a `Regex` is present, `ReplacementValue`
supports backreferences: `$1`, `$2`, ... insert capture groups (`$0` the whole match; `$$` for a
literal `$`; an out-of-range or non-participating group expands to `""`).

A masked JSON body is sent re-encoded compactly with sorted keys and unescaped non-ASCII, where the
Python SDK keeps insertion order with `", "` / `": "` separators and `\uXXXX` escapes: the same
JSON value, different bytes. A regex that can match the empty string also differs from Python at
an empty match right after a non-empty one (`a*` on `baaac` with `R`: Go `RbRcR`, Python
`RbRRcR`).

Masking never fails: an uncompilable regex, a blank/malformed/unsupported path, a non-JSON body,
or a missing field all degrade to a no-op. A mask hook that panics drops the record rather than
sending it unmasked. Stacktraces and log messages are never masked.

A JSON request body over 1 MiB (`MaxReportedRequestBody`) is only copied in part, and part of a
JSON document cannot be masked. When a rule targets the request body, such a body is reported as
`[redacted: over 1048576 bytes, too large to mask]`; your handler still receives it whole.

**Credential and cookie headers are never sent.** Before any rule runs, request and response
records drop these headers, whatever their letter case: `Authorization`, `Proxy-Authorization`,
`Cookie`, `Set-Cookie`, `X-Api-Key`, `Api-Key`, `X-Auth-Token`, `X-Access-Token`,
`X-Refresh-Token`, `X-Amz-Security-Token`, `X-Csrf-Token`, `X-Xsrf-Token`, `X-Goog-Api-Key` and
`Ocp-Apim-Subscription-Key` (`endpointblank.SensitiveHeaderNames()`, `endpointblank.IsSensitiveHeader`). They are left out of the record,
not masked: they are not in the payload the rules and hook receive.

## Management API

The `management` package calls the EndPointBlank organization management API (`/api/v1` on the
portal), so a script or service can set up an organization without the portal: its API
packages, clients, package assignments and direct grants, applications, environments and runtime
credentials, and the clients you manage for your customers.

It is separate from the runtime SDK above. It is configured only by `management.New` (never by
`Configure` or an `ENDPOINTBLANK_*` variable), and the only credential it sends is a **management
API key** (`epb_mk_...`, created in the portal), as `Authorization: Bearer <key>`, to the portal.
Your runtime client ID and secret are never sent to `/api/v1`, and the management key is never
sent to intake. The key is never shown in an error, a log line or a formatted `Client`.

```go
mgmt, err := management.New(
	os.Getenv("EPB_MANAGEMENT_KEY"), // epb_mk_...; anything else is a *ConfigurationError
	// management.WithBaseURL("https://app.endpointblank.com"), // the default
)
if err != nil {
	log.Fatal(err)
}

org, err := mgmt.GetOrganization(ctx)
fmt.Println(org.Name, org.Key.Scope) // "read" or "write"
```

Every call takes a `context.Context`; give it a deadline, since the default HTTP client bounds
the wait for response headers (30 seconds) but not a response body that stalls. Optional request fields are params-struct fields: an empty
string or a nil pointer is left out of the request.

### Lists and pagination

Every list has a one-page call returning a `*Page[T]` (`Items` and `NextCursor`; `Limit` is
1-100, `0` leaves the default of 50 to the server) and an `Iter*` call returning an `*Iterator[T]`
that fetches page after page as you go:

```go
page, err := mgmt.ListClients(ctx, management.ListOptions{Limit: 20})
for _, client := range page.Items {
	fmt.Println(client.Name, client.Status)
}
if page.HasMore() {
	page, err = mgmt.ListClients(ctx, management.ListOptions{Limit: 20, After: page.NextCursor})
}

it := mgmt.IterAPIPackages(ctx, 0) // every page
for it.Next() {
	fmt.Println(it.Item().ID, it.Item().Name)
}
if err := it.Err(); err != nil {
	return err
}
```

On Go 1.23+ range over it:

```go
for pkg, err := range mgmt.IterAPIPackages(ctx, 0).All() {
	if err != nil {
		return err
	}
	fmt.Println(pkg.ID, pkg.Name)
}
```

`it.Collect()` reads the rest of the list into a slice.

### Invite a client and assign a package

The key's organization is the target (the provider); the client it invites is the source.

```go
pkg, err := mgmt.CreateAPIPackage(ctx, "Orders read")
endpoints, err := mgmt.ListEndpoints(ctx, management.ListEndpointsOptions{Version: "1.0.0", Limit: 1})
endpoint := endpoints.Items[0]
envs, err := mgmt.IterEnvironments(ctx, 0).Collect()
var production management.Environment
for _, e := range envs {
	if e.IsProduction() {
		production = e
	}
}
_, err = mgmt.AddPackageEndpoint(ctx, pkg.ID, management.AddPackageEndpointParams{
	ApplicationID: endpoint.ApplicationID,
	EndpointID:    endpoint.ID, // leave empty for every endpoint of the application
	EnvironmentID: production.ID,
})

client, err := mgmt.CreateClient(ctx, management.CreateClientParams{
	Name:     "Globex",
	Contacts: []management.ContactParams{{Email: "dev@globex.example", FirstName: "Ada", LastName: "Lee"}},
})
fmt.Println(client.InviteCode) // send this to the client; it accepts in the portal

// Before the client accepts this is recorded as "pending" and applied when it does.
assignment, err := mgmt.AssignPackage(ctx, client.ID, pkg.ID, production.ID)
```

Packages and grants can also be set up in the invite itself, with `CreateClientParams.Packages`
and `CreateClientParams.Grants`. The API's client model is `management.ClientRecord`
(`management.Client` is the API client itself).

### Credentials

```go
app, err := mgmt.CreateApplication(ctx, management.CreateApplicationParams{
	Name:                "Orders",
	EnvironmentBaseURLs: map[string]string{production.ID: "https://orders.example"},
})
appEnvs, err := mgmt.ListApplicationEnvironments(ctx, app.ID, management.ListOptions{})
credential, err := mgmt.CreateCredential(ctx, appEnvs.Items[0].ID)
storeSecret(credential.ClientID, credential.ClientSecret) // shown this once

rotated, err := mgmt.RotateCredential(ctx, credential.ID) // new secret; the old one works for the grace window
storeSecret(rotated.ClientID, rotated.ClientSecret)

_, err = mgmt.RevokeCredential(ctx, credential.ID)
```

`ClientSecret` is set only on the answer to a create or a rotate, is left out of the
credential's `String`, `GoString` and `LogValue`, and is never logged. Reads (`GetCredential`,
`ListCredentials`) return metadata only.

### Managed clients

A managed client is a client organization you create and run for your customer until they claim
it. `ForManagedClient(id)` gives the same application, environment and credential calls, sent
under `/api/v1/clients/<id>/...`:

```go
// OwnerEmail (optional) names the person at your customer who will own it;
// change it later with mgmt.UpdateClient(ctx, managed.ID, management.UpdateClientParams{...}).
managed, err := mgmt.CreateManagedClient(ctx, management.CreateManagedClientParams{
	Name: "Initech", OwnerEmail: "owner@initech.example",
})
initech, err := mgmt.ForManagedClient(managed.ID)

env, err := initech.CreateEnvironment(ctx, management.CreateEnvironmentParams{Name: "production-eu", Domain: "eu.initech.example"})
app, err := initech.CreateApplication(ctx, management.CreateApplicationParams{
	Name: "Initech billing", EnvironmentBaseURLs: map[string]string{env.ID: "https://billing.initech.example"},
})
appEnvs, err := initech.ListApplicationEnvironments(ctx, app.ID, management.ListOptions{})
credential, err := initech.CreateCredential(ctx, appEnvs.Items[0].ID) // hand this to your customer's service

_, err = mgmt.AssignPackage(ctx, managed.ID, pkg.ID, production.ID)
_, err = mgmt.SendClaimInvite(ctx, managed.ID, management.ClaimInviteParams{
	Email:    "owner@initech.example",
	ReturnTo: "https://app.example.com/welcome", // optional
})

// Until they claim it, send its owner into its EndPointBlank portal from your
// app: mint a link when they click and redirect their browser to it. The link
// works once and expires after 60 seconds, so never render it into a page, and
// mint a new one (with a new Idempotency-Key, the default) on every click.
returnURL := "https://app.example.com/welcome" // optional
session, err := mgmt.CreatePortalSession(ctx, managed.ID, management.PortalSessionParams{ReturnURL: &returnURL})
http.Redirect(w, r, session.URL, http.StatusSeeOther)
```

`ReturnTo` is optional: once the customer claims the account, EndPointBlank sends their browser
there. It must equal, byte for byte, a claim return URL your organization registered in
EndPointBlank; anything else is refused with 422 `return_to_not_registered` (`ErrRequestRefused`).
Without it, nothing is sent and the customer stays in EndPointBlank.

`CreatePortalSession` answers a `PortalSession` (`ClientID`, `URL`, `ExpiresAt`, `ReturnURL`;
`URL` is left out of its `String`). `ReturnURL` must likewise be one of your claim return URLs;
without it the request has no body. It is refused with `not_found` for a client that is not
yours, and with 422 `client_not_managed`, `client_being_removed`, `owner_email_missing` (set one
with `UpdateClient`) or `return_url_not_registered`. The answer is never replayed: a reused
Idempotency-Key returns `ErrIdempotencyReplayUnavailable`.

Once the customer claims it, the `initech` calls answer `not_found`. A managed client that still
holds credentials can't be deleted: revoke them first.

### Errors

Every failure the API answers is a `*management.Error` with `Code`, `Message`, `Details`,
`Status`, `Method`, `Path`, `Location` and, on a 429, `RetryAfter`. Match its class with
`errors.Is`, or its `Code` against the `management.Code*` constants (`DocumentedCodes` lists the
documented ones; a code this version does not know is still returned as sent):

```go
_, err := mgmt.AssignPackage(ctx, client.ID, pkg.ID, staging.ID)
var apiErr *management.Error
switch {
case errors.Is(err, management.ErrValidationFailed):
	errors.As(err, &apiErr)
	fmt.Println(apiErr.Details) // {"field": ["message", ...]}
case errors.Is(err, management.ErrPlanLimit):
	// 402: upgrade the plan
case errors.As(err, &apiErr) && apiErr.Code == management.CodeNothingPublishedInEnvironment:
	fmt.Println(apiErr.Message, apiErr.Details["published_in"])
case err != nil:
	return err
}
```

| Class | Codes |
|---|---|
| `ErrAuthentication` (401) | `missing_key`, `invalid_key`, `runtime_credential_refused` |
| `ErrPlanLimit` (402) | `plan_limit` |
| `ErrInsufficientScope` (403) | `insufficient_scope` (a read key tried to write) |
| `ErrNotFound` (404) | `not_found` |
| `ErrConflict` (409) | `idempotency_request_in_progress`, `intake_credential`, `grant_revoked_concurrently` |
| `ErrIdempotencyReplayUnavailable` (409, also `ErrConflict`) | `idempotency_replay_unavailable` |
| `ErrValidationFailed` (422) | `validation_failed` |
| `ErrRequestRefused` (422) | every other 422 refusal (`has_dependents`, `already_assigned`, `delete_refused`, ...) |
| `ErrRateLimited` (429) | `rate_limited` |
| `ErrServer` / `ErrServiceUnavailable` (5xx / 503, also `ErrServer`) | `internal_server_error` / `audit_unavailable`, `intake_unavailable` |
| `ErrBadRequest` (400) | `invalid_pagination`, `invalid_idempotency_key`, `bad_request` |
| `ErrConnection` | `connection_error`: no response arrived |
| `ErrInvalidResponse` | `invalid_response`: a 2xx this SDK could not read |

An error body that is not the API's JSON shape (an HTML page from a proxy) has the code
`http_<status>`. An empty or dot-segment id, a limit outside 1..100 or a bad Idempotency-Key is
refused before any request with an error matching `management.ErrInvalidArgument`.

### Retries and idempotency

Every POST sends an `Idempotency-Key` header (a generated UUID, or the
`management.WithIdempotencyKey(key)` you pass) and the same key on each automatic retry, so a
retried POST runs at most once. A call is retried up to `WithMaxRetries` times (default 2; `0`
turns retries off):

- a 429 after its `Retry-After` (a wait longer than `WithMaxRetryWait`, default 60 seconds,
  returns `ErrRateLimited` instead);
- a 5xx or a request that never got an answer, with backoff (0.5s, 1s, 2s, ... capped at 8s),
  for GET, DELETE and POST, never for PATCH;
- a POST answered `idempotency_request_in_progress`, with the same key.

A DELETE whose first attempt took effect but whose answer was lost returns `ErrNotFound` on its
retry: the resource is gone either way. Cancelling the context stops the wait between retries.

A credential create or rotate retried after it already succeeded is answered
`idempotency_replay_unavailable`: the secret is shown only once, so it is returned as
`ErrIdempotencyReplayUnavailable` and never retried. Read the credential (`Error.Location` names
it) and rotate it if the secret was lost.

## Framework integration

### net/http

```go
mux := http.NewServeMux()
mux.Handle("GET /students/{id}", endpointblank.Authorized(http.HandlerFunc(showStudent)))
http.ListenAndServe(":8080", endpointblank.Middleware(mux))
```

Wrap the outermost handler with `Middleware`, so the matched route is known when the response is
recorded. `Authorized` and `Authenticated` work with or without it.

### chi

chi builds its own route context, so tell the SDK how to read the pattern, and mount
`RecordRoute` inside the router so the response record has it:

```go
endpointblank.Configure(endpointblank.WithRoutePatternFunc(func(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		return rctx.RoutePattern()
	}
	return ""
}))

authorized := func(next http.Handler) http.Handler { return endpointblank.Authorized(next) }

r := chi.NewRouter()
r.Use(endpointblank.RecordRoute)
r.With(authorized).Get("/students/{id}", showStudent)
http.ListenAndServe(":8080", endpointblank.Middleware(r))
```

`{id:[0-9]+}` patterns are sent as `{id}`.

### gin

gin middleware is not an `http.Handler` wrapper: wrap the engine with `Middleware`, and call
`Authorize` from a gin handler with the route gin matched:

```go
func epbAuthorized(c *gin.Context) {
	req := endpointblank.WithRoutePattern(c.Request, c.FullPath()) // "/students/:id" is sent as "/students/{id}"
	req, err := endpointblank.Authorize(req)
	var refused *endpointblank.UnauthorizedError
	if errors.As(err, &refused) {
		c.AbortWithStatusJSON(refused.StatusCode, gin.H{"error": refused.Message})
		return
	}
	c.Request = req
	c.Next()
}

engine := gin.New()
engine.GET("/students/:id", epbAuthorized, showStudent)
http.ListenAndServe(":8080", endpointblank.Middleware(engine))
```

For the response record to carry the route on every request (not only authorized ones), add a
gin middleware that calls `endpointblank.WithRoutePattern(c.Request, c.FullPath())`. Other
routers (echo, gorilla/mux, fiber's net/http adaptor) follow one of these two shapes.

## Development

```sh
go build ./...
go vet ./...
gofmt -l .           # prints nothing when formatted
go test -race ./...
```

The tests run against `httptest` fake intake and management servers; nothing calls
EndPointBlank.

Every Go snippet in this README is compiled: `readme_example_test.go` (and
`readme_example_go123_test.go` for Go 1.23+ code) holds each one inside a function, and
`TestREADMEGoSnippetsAreCompiled` fails when a README snippet is not found there verbatim. Change
both together. The chi and gin snippets are the exception, since the module depends on neither.

### Layout

```
.
├── version.go            # Version, the x-epb-sdk value
├── config.go             # Configure(...) options, CurrentConfiguration, env fallbacks, URL builders
├── errors.go             # ConfigurationError, UnauthorizedError, TokenUnavailableError, TokenResult
├── http.go               # intake transport: Basic auth, x-epb-sdk, retries, SDK log marker
├── stripurl.go           # StripURL: drops userinfo/query/fragment before a token request
├── tokens.go             # access-token cache, one entry per application environment
├── authorization.go      # AuthorizationHeader, SetBearer, Transport (Bearer only for providers)
├── authorize.go          # Authorized/Authenticated middleware, Authorize/Authenticate
├── authcache.go          # authorization cache
├── requeststore.go       # per-request state in the request context
├── baseurl.go            # reported scheme/host/port, source IP
├── versionfinder.go      # FindVersion, NormalizeRoutePattern, route pattern lookup
├── deprecation.go        # Deprecation and Sunset headers
├── middleware.go         # Middleware, RecordRoute
├── writers.go            # request/response/log/error records, direct and delayed sending
├── slog.go               # slog.Handler sending to EndPointBlank
├── masking.go            # client-side masking engine (JSONPath subset + regex)
├── truncate.go           # string/JSON/XML truncators
├── sensitiveheaders.go   # SensitiveHeaderNames: never sent in a request or response record
├── endpoints.go          # RegisterEndpoints, EndpointsForPattern, Router
├── internal/             # uuid, SDK log marker
└── management/           # management API client (/api/v1)
```

## License

See [LICENSE](LICENSE).

## Links

- Repository: https://github.com/EndPointBlank/end_point_blank_go
