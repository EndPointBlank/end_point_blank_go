package endpointblank_test

// Every Go snippet in README.md, verbatim, inside a function that gives it
// the variables it assumes, so `go vet` and `go test` compile them.
// TestREADMEGoSnippetsAreCompiled (readme_test.go) fails when a README
// snippet is missing from here: change both together.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	endpointblank "github.com/EndPointBlank/end_point_blank_go"
	"github.com/EndPointBlank/end_point_blank_go/management"
)

var (
	listUsers   = func(http.ResponseWriter, *http.Request) {}
	createUser  = func(http.ResponseWriter, *http.Request) {}
	protected   = func(http.ResponseWriter, *http.Request) {}
	showStudent = func(http.ResponseWriter, *http.Request) {}
	riskyCall   = func() error { return nil }
	storeSecret = func(clientID, clientSecret string) {}
)

// Quick start.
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

var _ = main

func readmeConfiguration() {
	endpointblank.Configure(endpointblank.WithTrustProxyHeaders(false))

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
	_ = err
}

func readmeAuthorizationHeader(ctx context.Context, req *http.Request) error {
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
	return nil
}

func readmeTransport() {
	client := &http.Client{Transport: endpointblank.NewTransport(nil)} // nil: http.DefaultTransport
	resp, err := client.Get("https://api.example.com/orders/42")
	_, _ = resp, err
}

func readmeGuards(handler http.Handler) {
	mux := http.NewServeMux()
	mux.Handle("GET /protected", endpointblank.Authenticated(http.HandlerFunc(protected)))
	mux.Handle("GET /students/{id}", endpointblank.Authorized(http.HandlerFunc(showStudent)))

	endpointblank.Authorized(handler, endpointblank.OnRefusal(
		func(w http.ResponseWriter, r *http.Request, err *endpointblank.UnauthorizedError) {
			http.Error(w, err.Message, err.StatusCode)
		}))
}

func readmeReporting(ctx context.Context, mux *http.ServeMux) {
	handler := endpointblank.Middleware(mux) // wraps any http.Handler
	_ = handler

	if err := riskyCall(); err != nil {
		endpointblank.ReportError(ctx, err)
	}

	endpointblank.LogInfo(ctx, "Payment processed", map[string]any{"amount": 42})
	endpointblank.LogWarn(ctx, "Slow query", map[string]any{"duration_ms": 812})
	endpointblank.LogError(ctx, "Database timeout", nil)
	endpointblank.LogFatal(ctx, "Out of memory", nil)

	slog.SetDefault(slog.New(endpointblank.NewSlogHandler(&endpointblank.SlogHandlerOptions{
		Level: slog.LevelWarn,
		Next:  slog.NewTextHandler(os.Stderr, nil),
	})))
}

func readmeDelayedMode() {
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
}

func readmeRouter() {
	mux := http.NewServeMux()
	router := endpointblank.NewRouter(mux)
	router.HandleFunc("GET /api/v1/users", listUsers, "v1", "v2")
	router.Handle("POST /api/v1/users", endpointblank.Authorized(http.HandlerFunc(createUser)), "v1")

	go func() {
		if err := router.Register(context.Background()); err != nil {
			log.Printf("EndPointBlank endpoint registration failed: %v", err)
		}
	}()

	http.ListenAndServe(":8080", endpointblank.Middleware(router))
}

func readmeMasking() {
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
}

func readmeManagementNew(ctx context.Context) {
	mgmt, err := management.New(
		os.Getenv("EPB_MANAGEMENT_KEY"), // epb_mk_...; anything else is a *ConfigurationError
		// management.WithBaseURL("https://app.endpointblank.com"), // the default
	)
	if err != nil {
		log.Fatal(err)
	}

	org, err := mgmt.GetOrganization(ctx)
	fmt.Println(org.Name, org.Key.Scope) // "read" or "write"
}

func readmeManagementLists(ctx context.Context, mgmt *management.Client) error {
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
	_ = err
	return nil
}

func readmeManagementInvite(ctx context.Context, mgmt *management.Client) {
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
	_, _ = assignment, err
}

func readmeManagementCredentials(ctx context.Context, mgmt *management.Client, production management.Environment) {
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
	_ = err
}

func readmeManagedClients(ctx context.Context, w http.ResponseWriter, r *http.Request, mgmt *management.Client,
	pkg *management.APIPackage, production management.Environment) {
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
	_, _ = credential, err
}

func readmeManagementErrors(ctx context.Context, mgmt *management.Client, client *management.ClientRecord,
	pkg *management.APIPackage, staging management.Environment) error {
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
	return nil
}

func readmeNetHTTP() {
	mux := http.NewServeMux()
	mux.Handle("GET /students/{id}", endpointblank.Authorized(http.HandlerFunc(showStudent)))
	http.ListenAndServe(":8080", endpointblank.Middleware(mux))
}
