package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	endpointblank "github.com/EndPointBlank/end_point_blank_go"
	"github.com/EndPointBlank/end_point_blank_go/internal/uuid"
)

// --- construction -----------------------------------------------------------

func TestNewRefusesAnythingButAManagementKey(t *testing.T) {
	for _, key := range []string{"", "  ", "epb_mk_", "acme.runtime-client-id", "runtime-secret",
		"Bearer epb_mk_abc", "epb_mk_SECRET PART", "epb_mk_SECRET\nPART", "epb_mk_SECRET\tPART",
		"epb_mk_SECRET+PART/=", "epb_mk_SECRÉT"} {
		_, err := New(key)
		var cfg *endpointblank.ConfigurationError
		if !errors.As(err, &cfg) {
			t.Fatalf("New(%q) = %v, want a ConfigurationError", key, err)
		}
		text := err.Error() + fmt.Sprintf("%#v %+v", err, err)
		if !contains(text, "epb_mk_") {
			t.Errorf("message should name the prefix: %s", text)
		}
		if contains(text, "SECRET") || (strings.TrimSpace(key) != "" && key != "epb_mk_" && contains(text, key)) {
			t.Errorf("message repeats the value %q: %s", key, text)
		}
	}
}

func TestNewAcceptsAKeyAsThePortalMintsIt(t *testing.T) {
	if _, err := New("epb_mk_" + strings.Repeat("Ab9-_", 8)); err != nil {
		t.Fatal(err)
	}
}

func TestNewDefaultsToThePortal(t *testing.T) {
	c, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != "https://app.endpointblank.com" || c.MaxRetries() != 2 {
		t.Fatalf("base URL %q, retries %d", c.BaseURL(), c.MaxRetries())
	}
}

func TestBaseURLIsOverridableAndTrailingSlashDropped(t *testing.T) {
	c, err := New(testKey, WithBaseURL(" http://localhost:4000/ "))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != "http://localhost:4000" {
		t.Fatalf("got %q", c.BaseURL())
	}
}

func TestNewRefusesABadBaseURL(t *testing.T) {
	for _, base := range []string{"ftp://x", "localhost:4000", "https://", "https://u:p@h", "https://h?q=1",
		"https://h#frag", "https://h?", ""} {
		if _, err := New(testKey, WithBaseURL(base)); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("WithBaseURL(%q) = %v", base, err)
		}
	}
}

func TestNewRefusesBadOptions(t *testing.T) {
	for name, opt := range map[string]Option{
		"retries":    WithMaxRetries(-1),
		"retry wait": WithMaxRetryWait(-1),
		"client":     WithHTTPClient(nil),
		"sleep":      WithSleep(nil),
		"logger":     WithLogger(nil),
	} {
		if _, err := New(testKey, opt); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFormattingRedactsTheKey(t *testing.T) {
	h := newHarness(t)
	managed, err := h.client.ForManagedClient("c1")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{h.client.String(), fmt.Sprintf("%v %+v %#v", h.client, h.client, h.client),
		fmt.Sprintf("%v %#v", managed, managed), h.client.LogValue().String()} {
		if contains(text, testKey) || contains(text, "test_9f8e") {
			t.Fatalf("key in %q", text)
		}
	}
	if !contains(h.client.String(), "redacted") {
		t.Fatal("String should say the key is redacted")
	}
}

func TestSurroundingWhitespaceInTheKeyIsDropped(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET", "/organization", jsonReply(200, map[string]any{"data": map[string]any{"id": "o1"}}))
	c, err := New("  "+testKey+"\n", WithBaseURL(api.server.URL))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetOrganization(ctx()); err != nil {
		t.Fatal(err)
	}
	if got := api.last().Header.Get("Authorization"); got != "Bearer "+testKey {
		t.Fatalf("Authorization %q", got)
	}
}

// --- what is sent -----------------------------------------------------------

func TestGetSendsBearerKeyAcceptAndUserAgent(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", jsonReply(200, map[string]any{"data": map[string]any{"id": "o1"}}))
	if _, err := h.client.GetOrganization(ctx()); err != nil {
		t.Fatal(err)
	}
	hd := h.api.last().Header
	if hd.Get("Authorization") != "Bearer "+testKey || hd.Get("Accept") != "application/json" {
		t.Fatalf("headers %v", hd)
	}
	if hd.Get("User-Agent") != "end-point-blank-go/"+endpointblank.Version+" (management; go)" {
		t.Fatalf("User-Agent %q", hd.Get("User-Agent"))
	}
	if hd.Get("Content-Type") != "" || hd.Get("Idempotency-Key") != "" {
		t.Fatalf("GET carries Content-Type or Idempotency-Key: %v", hd)
	}
}

func TestABodyIsJSON(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/api_packages", jsonReply(201, map[string]any{"data": map[string]any{"id": "p1"}}))
	if _, err := h.client.CreateAPIPackage(ctx(), "Gold"); err != nil {
		t.Fatal(err)
	}
	if got := h.api.last().Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type %q", got)
	}
}

func TestRuntimeCredentialsAreNeverSent(t *testing.T) {
	endpointblank.Reset()
	t.Cleanup(endpointblank.Reset)
	if err := endpointblank.Configure(endpointblank.WithClientID("acme.runtime-client-id"),
		endpointblank.WithClientSecret("runtime-secret-never-sent")); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.api.on("GET", "/clients", jsonReply(200, map[string]any{"data": []any{}, "next_cursor": nil}))
	h.api.on("POST", "/credentials", jsonReply(201, map[string]any{"data": map[string]any{"id": "c1", "client_secret": "s"}}))
	h.api.on("PATCH", "/environments/e1", jsonReply(200, map[string]any{"data": map[string]any{"id": "e1"}}))
	h.api.on("DELETE", "/clients/c1", jsonReply(200, map[string]any{"data": map[string]any{"id": "c1", "deleted": true}}))
	mustOK(t)(h.client.ListClients(ctx(), ListOptions{}))
	mustOK(t)(h.client.CreateCredential(ctx(), "ae1"))
	mustOK(t)(h.client.UpdateEnvironment(ctx(), "e1", UpdateEnvironmentParams{Name: ptr("Staging")}))
	mustOK(t)(h.client.DeleteClient(ctx(), "c1"))
	for _, r := range h.api.requests() {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Fatalf("Authorization %q", r.Header.Get("Authorization"))
		}
		everything := r.Path + r.Query.Encode() + fmt.Sprint(r.Header) + string(r.Body)
		for _, banned := range []string{"acme.runtime-client-id", "runtime-secret-never-sent", "Basic"} {
			if contains(everything, banned) {
				t.Fatalf("%q sent: %s", banned, everything)
			}
		}
		for name := range r.Header {
			if strings.EqualFold(name, "x-epb-sdk") {
				t.Fatal("x-epb-sdk sent to the management API")
			}
		}
	}
}

func mustOK(t *testing.T) func(any, error) {
	t.Helper()
	return func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestIDsAreEscapedIntoOnePathSegment(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/applications/a%2F..%2Fx%3F%23%20%25", jsonReply(200, map[string]any{"data": map[string]any{"id": "x"}}))
	if _, err := h.client.GetApplication(ctx(), "a/../x?# %"); err != nil {
		t.Fatal(err)
	}
	if got := h.api.last().Path; got != "/api/v1/applications/a%2F..%2Fx%3F%23%20%25" {
		t.Fatalf("path %q", got)
	}
}

func TestRefusesAnEmptyID(t *testing.T) {
	h := newHarness(t)
	for _, bad := range []string{"", "  "} {
		if _, err := h.client.GetApplication(ctx(), bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if len(h.api.requests()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestRefusesADotSegmentIDWithoutARequest(t *testing.T) {
	h := newHarness(t)
	calls := map[string]func(string) error{
		"grant":            func(d string) error { _, err := h.client.DeleteClientGrant(ctx(), "c1", d); return err },
		"assignment":       func(d string) error { _, err := h.client.UnassignPackage(ctx(), "c1", d); return err },
		"package-endpoint": func(d string) error { _, err := h.client.RemovePackageEndpoint(ctx(), "p1", d); return err },
		"app-env":          func(d string) error { _, err := h.client.DeleteApplicationEnvironment(ctx(), "a1", d); return err },
		"client":           func(d string) error { _, err := h.client.DeleteClient(ctx(), d); return err },
		"credential":       func(d string) error { _, err := h.client.RevokeCredential(ctx(), d); return err },
		"managed-client":   func(d string) error { _, err := h.client.ForManagedClient(d); return err },
		"managed-app-env": func(d string) error {
			m, err := h.client.ForManagedClient("mc1")
			if err != nil {
				return err
			}
			_, err = m.DeleteApplicationEnvironment(ctx(), "a1", d)
			return err
		},
	}
	for name, call := range calls {
		for _, dots := range []string{".", "..", "..."} {
			if err := call(dots); !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("%s %q: %v", name, dots, err)
			}
		}
	}
	if len(h.api.requests()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestIDsWithDotsInsideAreFine(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/applications/v1.2..3", jsonReply(200, map[string]any{"data": map[string]any{"id": "v1.2..3"}}))
	app, err := h.client.GetApplication(ctx(), "v1.2..3")
	if err != nil || app.ID != "v1.2..3" {
		t.Fatal(app, err)
	}
}

func TestAcceptsAUUIDID(t *testing.T) {
	h := newHarness(t)
	some := uuid.New()
	h.api.on("GET", "/environments/"+some, jsonReply(200, map[string]any{"data": map[string]any{"id": some}}))
	env, err := h.client.GetEnvironment(ctx(), some)
	if err != nil || env.ID != some {
		t.Fatal(env, err)
	}
}

// --- every resource method --------------------------------------------------

var (
	oneAnswer = map[string]any{"data": map[string]any{"id": "x1"}}
	aPage     = map[string]any{"data": []any{map[string]any{"id": "x1"}, map[string]any{"id": "x2"}}, "next_cursor": "cur2"}
	deleted   = map[string]any{"data": map[string]any{"id": "x1", "deleted": true}}
)

type resourceCase struct {
	name   string
	call   func(c *Client) (any, error)
	method string
	path   string
	query  url.Values
	body   string // JSON, "" for no body
	status int
	answer map[string]any
	want   string // result type, %T
}

type orgCase struct {
	name   string
	call   func(o *orgResources) (any, error)
	method string
	path   string
	query  url.Values
	body   string
	status int
	answer map[string]any
	want   string
}

var resourceCases = []resourceCase{
	{"GetOrganization", func(c *Client) (any, error) { return c.GetOrganization(ctx()) }, "GET", "/organization", nil, "", 200,
		map[string]any{"data": map[string]any{"id": "o1", "name": "Acme", "domain": "acme.test", "slug": "acme",
			"key": map[string]any{"name": "ci", "scope": "write"}}}, "*management.Organization"},
	{"ListAPIPackages", func(c *Client) (any, error) { return c.ListAPIPackages(ctx(), ListOptions{Limit: 2, After: "c1"}) },
		"GET", "/api_packages", url.Values{"limit": {"2"}, "after": {"c1"}}, "", 200, aPage, "*management.Page[...APIPackage]"},
	{"GetAPIPackage", func(c *Client) (any, error) { return c.GetAPIPackage(ctx(), "p1") }, "GET", "/api_packages/p1", nil, "", 200,
		oneAnswer, "*management.APIPackage"},
	{"CreateAPIPackage", func(c *Client) (any, error) { return c.CreateAPIPackage(ctx(), "Gold") }, "POST", "/api_packages", nil,
		`{"name":"Gold"}`, 201, oneAnswer, "*management.APIPackage"},
	{"UpdateAPIPackage", func(c *Client) (any, error) { return c.UpdateAPIPackage(ctx(), "p1", "Silver") }, "PATCH",
		"/api_packages/p1", nil, `{"name":"Silver"}`, 200, oneAnswer, "*management.APIPackage"},
	{"DeleteAPIPackage", func(c *Client) (any, error) { return c.DeleteAPIPackage(ctx(), "p1") }, "DELETE", "/api_packages/p1",
		nil, "", 200, deleted, "*management.Deleted"},
	{"ListPackageEndpoints", func(c *Client) (any, error) { return c.ListPackageEndpoints(ctx(), "p1", ListOptions{}) }, "GET",
		"/api_packages/p1/endpoints", nil, "", 200, aPage, "*management.Page[...PackageEndpoint]"},
	{"AddPackageEndpoint", func(c *Client) (any, error) {
		return c.AddPackageEndpoint(ctx(), "p1", AddPackageEndpointParams{ApplicationID: "a1", EnvironmentID: "e1", EndpointID: "ep1"})
	}, "POST", "/api_packages/p1/endpoints", nil, `{"application_id":"a1","environment_id":"e1","endpoint_id":"ep1"}`, 201,
		map[string]any{"data": map[string]any{"id": "acc1", "all_endpoints": false}, "warnings": []any{}}, "*management.PackageEndpointAdded"},
	{"AddPackageEndpoint all endpoints", func(c *Client) (any, error) {
		return c.AddPackageEndpoint(ctx(), "p1", AddPackageEndpointParams{ApplicationID: "a1", EnvironmentID: "e1"})
	}, "POST", "/api_packages/p1/endpoints", nil, `{"application_id":"a1","environment_id":"e1"}`, 201,
		map[string]any{"data": map[string]any{"id": "acc1", "all_endpoints": true}, "warnings": []any{}}, "*management.PackageEndpointAdded"},
	{"RemovePackageEndpoint", func(c *Client) (any, error) { return c.RemovePackageEndpoint(ctx(), "p1", "acc1") }, "DELETE",
		"/api_packages/p1/endpoints/acc1", nil, "", 200,
		map[string]any{"data": map[string]any{"id": "acc1", "deleted": true}, "warnings": []any{}}, "*management.Deleted"},
	{"ListEndpoints", func(c *Client) (any, error) {
		return c.ListEndpoints(ctx(), ListEndpointsOptions{ApplicationID: "a1", Version: "1.0.0", Limit: 10})
	}, "GET", "/endpoints", url.Values{"application_id": {"a1"}, "version": {"1.0.0"}, "limit": {"10"}}, "", 200, aPage,
		"*management.Page[...Endpoint]"},
	{"ListClients", func(c *Client) (any, error) { return c.ListClients(ctx(), ListOptions{}) }, "GET", "/clients", nil, "", 200,
		aPage, "*management.Page[...ClientRecord]"},
	{"GetClient", func(c *Client) (any, error) { return c.GetClient(ctx(), "c1") }, "GET", "/clients/c1", nil, "", 200, oneAnswer,
		"*management.ClientRecord"},
	{"CreateClient invite", func(c *Client) (any, error) {
		return c.CreateClient(ctx(), CreateClientParams{
			Name:     "Globex",
			Contacts: []ContactParams{{Email: "a@globex.test", FirstName: "A", LastName: "B"}},
			Packages: []PackageParams{{APIPackageID: "p1", EnvironmentID: "e1"}},
			Grants:   []GrantParams{{TargetApplicationID: "a1", EnvironmentID: "e1"}},
		})
	}, "POST", "/clients", nil,
		`{"name":"Globex","contacts":[{"email":"a@globex.test","first_name":"A","last_name":"B"}],` +
			`"packages":[{"api_package_id":"p1","environment_id":"e1"}],` +
			`"grants":[{"target_application_id":"a1","environment_id":"e1"}]}`, 201,
		map[string]any{"data": map[string]any{"id": "c1", "status": "pending", "invite_code": "INV"}}, "*management.ClientRecord"},
	{"CreateManagedClient", func(c *Client) (any, error) {
		return c.CreateManagedClient(ctx(), CreateManagedClientParams{Name: "Initech"})
	}, "POST", "/clients", nil, `{"name":"Initech","managed":true}`, 201,
		map[string]any{"data": map[string]any{"id": "c1", "managed": true, "status": "accepted"}}, "*management.ClientRecord"},
	{"CreateManagedClient with owner email", func(c *Client) (any, error) {
		return c.CreateManagedClient(ctx(), CreateManagedClientParams{Name: "Initech", OwnerEmail: "owner@initech.test"})
	}, "POST", "/clients", nil, `{"name":"Initech","managed":true,"owner_email":"owner@initech.test"}`, 201,
		map[string]any{"data": map[string]any{"id": "c1", "managed": true, "owner_email": "owner@initech.test"}}, "*management.ClientRecord"},
	{"CreateClient managed with owner email", func(c *Client) (any, error) {
		return c.CreateClient(ctx(), CreateClientParams{Name: "Initech", Managed: ptr(true), OwnerEmail: "owner@initech.test"})
	}, "POST", "/clients", nil, `{"name":"Initech","managed":true,"owner_email":"owner@initech.test"}`, 201,
		map[string]any{"data": map[string]any{"id": "c1", "managed": true}}, "*management.ClientRecord"},
	{"UpdateClient", func(c *Client) (any, error) {
		return c.UpdateClient(ctx(), "c1", UpdateClientParams{OwnerEmail: ptr("new-owner@initech.test")})
	}, "PATCH", "/clients/c1", nil, `{"owner_email":"new-owner@initech.test"}`, 200,
		map[string]any{"data": map[string]any{"id": "c1", "owner_email": "new-owner@initech.test"}}, "*management.ClientRecord"},
	{"DeleteClient", func(c *Client) (any, error) { return c.DeleteClient(ctx(), "c1") }, "DELETE", "/clients/c1", nil, "", 200,
		deleted, "*management.Deleted"},
	{"SendClaimInvite", func(c *Client) (any, error) {
		return c.SendClaimInvite(ctx(), "c1", ClaimInviteParams{Email: "owner@initech.test"})
	}, "POST", "/clients/c1/claim_invites", nil, `{"email":"owner@initech.test"}`, 201,
		map[string]any{"data": map[string]any{"client_id": "c1", "email": "owner@initech.test"}}, "*management.ClaimInvite"},
	{"SendClaimInvite with return_to", func(c *Client) (any, error) {
		return c.SendClaimInvite(ctx(), "c1", ClaimInviteParams{Email: "owner@initech.test", ReturnTo: "https://app.example.test/welcome"})
	}, "POST", "/clients/c1/claim_invites", nil, `{"email":"owner@initech.test","return_to":"https://app.example.test/welcome"}`, 201,
		map[string]any{"data": map[string]any{"client_id": "c1", "email": "owner@initech.test"}}, "*management.ClaimInvite"},
	{"CreatePortalSession", func(c *Client) (any, error) {
		return c.CreatePortalSession(ctx(), "c1", PortalSessionParams{})
	}, "POST", "/clients/c1/portal_sessions", nil, "", 201,
		map[string]any{"data": map[string]any{"client_id": "c1", "url": "https://portal.test/managed/sessions/abc",
			"expires_at": "2026-10-07T12:01:00Z", "return_url": nil}}, "*management.PortalSession"},
	{"CreatePortalSession with return_url", func(c *Client) (any, error) {
		return c.CreatePortalSession(ctx(), "c1", PortalSessionParams{ReturnURL: ptr("https://provider.test/portal/credential/claimed")})
	}, "POST", "/clients/c1/portal_sessions", nil, `{"return_url":"https://provider.test/portal/credential/claimed"}`, 201,
		map[string]any{"data": map[string]any{"client_id": "c1", "url": "https://portal.test/managed/sessions/abc"}}, "*management.PortalSession"},
	{"ListClientPackages", func(c *Client) (any, error) { return c.ListClientPackages(ctx(), "c1", ListOptions{}) }, "GET",
		"/clients/c1/packages", nil, "", 200, aPage, "*management.Page[...PackageAssignment]"},
	{"AssignPackage", func(c *Client) (any, error) { return c.AssignPackage(ctx(), "c1", "p1", "e1") }, "POST",
		"/clients/c1/packages", nil, `{"api_package_id":"p1","environment_id":"e1"}`, 201,
		map[string]any{"data": map[string]any{"id": "as1", "status": "active"}}, "*management.PackageAssignment"},
	{"UpdateClientPackage", func(c *Client) (any, error) { return c.UpdateClientPackage(ctx(), "c1", "as1", "e2") }, "PATCH",
		"/clients/c1/packages/as1", nil, `{"environment_id":"e2"}`, 200, oneAnswer, "*management.PackageAssignment"},
	{"UnassignPackage", func(c *Client) (any, error) { return c.UnassignPackage(ctx(), "c1", "as1") }, "DELETE",
		"/clients/c1/packages/as1", nil, "", 200, deleted, "*management.Deleted"},
	{"ListClientGrants", func(c *Client) (any, error) { return c.ListClientGrants(ctx(), "c1", ListOptions{}) }, "GET",
		"/clients/c1/grants", nil, "", 200, aPage, "*management.Page[...Grant]"},
	{"CreateClientGrant", func(c *Client) (any, error) {
		return c.CreateClientGrant(ctx(), "c1", CreateClientGrantParams{TargetApplicationID: "a1", EnvironmentID: "e1", TargetEndpointID: "ep1"})
	}, "POST", "/clients/c1/grants", nil, `{"target_application_id":"a1","environment_id":"e1","target_endpoint_id":"ep1"}`, 201,
		oneAnswer, "*management.Grant"},
	{"DeleteClientGrant", func(c *Client) (any, error) { return c.DeleteClientGrant(ctx(), "c1", "g1") }, "DELETE",
		"/clients/c1/grants/g1", nil, "", 200,
		map[string]any{"data": map[string]any{"id": "g1", "deleted": true, "still_granted_by_package": true}}, "*management.Deleted"},
}

// Served for the key's organization and, under /clients/<id>, a managed
// client's.
var orgCases = []orgCase{
	{"ListApplications", func(o *orgResources) (any, error) { return o.ListApplications(ctx(), ListOptions{Limit: 5}) }, "GET",
		"/applications", url.Values{"limit": {"5"}}, "", 200, aPage, "*management.Page[...Application]"},
	{"GetApplication", func(o *orgResources) (any, error) { return o.GetApplication(ctx(), "a1") }, "GET", "/applications/a1", nil,
		"", 200, oneAnswer, "*management.Application"},
	{"CreateApplication", func(o *orgResources) (any, error) {
		return o.CreateApplication(ctx(), CreateApplicationParams{Name: "Orders",
			EnvironmentBaseURLs: map[string]string{"e1": "https://orders.test"}, Public: ptr(false)})
	}, "POST", "/applications", nil, `{"name":"Orders","environment_base_urls":{"e1":"https://orders.test"},"public":false}`, 201,
		oneAnswer, "*management.Application"},
	{"CreateApplication in a group", func(o *orgResources) (any, error) {
		return o.CreateApplication(ctx(), CreateApplicationParams{Name: "Orders",
			EnvironmentBaseURLs: map[string]string{"e1": "https://orders.test"}, OrganizationGroupID: "g1"})
	}, "POST", "/applications", nil, `{"name":"Orders","environment_base_urls":{"e1":"https://orders.test"},"organization_group_id":"g1"}`,
		201, oneAnswer, "*management.Application"},
	{"UpdateApplication", func(o *orgResources) (any, error) {
		return o.UpdateApplication(ctx(), "a1", UpdateApplicationParams{Name: ptr("Orders v2")})
	}, "PATCH", "/applications/a1", nil, `{"name":"Orders v2"}`, 200, oneAnswer, "*management.Application"},
	{"DeleteApplication", func(o *orgResources) (any, error) { return o.DeleteApplication(ctx(), "a1") }, "DELETE",
		"/applications/a1", nil, "", 200, deleted, "*management.Deleted"},
	{"ListApplicationEnvironments", func(o *orgResources) (any, error) {
		return o.ListApplicationEnvironments(ctx(), "a1", ListOptions{})
	}, "GET", "/applications/a1/environments", nil, "", 200, aPage, "*management.Page[...ApplicationEnvironment]"},
	{"CreateApplicationEnvironment", func(o *orgResources) (any, error) {
		return o.CreateApplicationEnvironment(ctx(), "a1", "e1", "https://orders.test")
	}, "POST", "/applications/a1/environments", nil, `{"environment_id":"e1","base_url":"https://orders.test"}`, 201, oneAnswer,
		"*management.ApplicationEnvironment"},
	{"DeleteApplicationEnvironment", func(o *orgResources) (any, error) {
		return o.DeleteApplicationEnvironment(ctx(), "a1", "ae1")
	}, "DELETE", "/applications/a1/environments/ae1", nil, "", 200, deleted, "*management.Deleted"},
	{"ListEnvironments", func(o *orgResources) (any, error) { return o.ListEnvironments(ctx(), ListOptions{}) }, "GET",
		"/environments", nil, "", 200, aPage, "*management.Page[...Environment]"},
	{"GetEnvironment", func(o *orgResources) (any, error) { return o.GetEnvironment(ctx(), "e1") }, "GET", "/environments/e1",
		nil, "", 200, oneAnswer, "*management.Environment"},
	{"CreateEnvironment", func(o *orgResources) (any, error) {
		return o.CreateEnvironment(ctx(), CreateEnvironmentParams{Name: "Staging", Domain: "staging.test", IsDefault: ptr(false)})
	}, "POST", "/environments", nil, `{"name":"Staging","domain":"staging.test","is_default":false}`, 201, oneAnswer,
		"*management.Environment"},
	{"UpdateEnvironment", func(o *orgResources) (any, error) {
		return o.UpdateEnvironment(ctx(), "e1", UpdateEnvironmentParams{Domain: ptr("stage.test")})
	}, "PATCH", "/environments/e1", nil, `{"domain":"stage.test"}`, 200, oneAnswer, "*management.Environment"},
	{"DeleteEnvironment", func(o *orgResources) (any, error) { return o.DeleteEnvironment(ctx(), "e1") }, "DELETE",
		"/environments/e1", nil, "", 200, deleted, "*management.Deleted"},
	{"ListCredentials", func(o *orgResources) (any, error) {
		return o.ListCredentials(ctx(), ListCredentialsOptions{ApplicationEnvironmentID: "ae1"})
	}, "GET", "/credentials", url.Values{"application_environment_id": {"ae1"}}, "", 200, aPage, "*management.Page[...Credential]"},
	{"GetCredential", func(o *orgResources) (any, error) { return o.GetCredential(ctx(), "cr1") }, "GET", "/credentials/cr1", nil,
		"", 200, oneAnswer, "*management.Credential"},
	{"CreateCredential", func(o *orgResources) (any, error) { return o.CreateCredential(ctx(), "ae1") }, "POST", "/credentials",
		nil, `{"application_environment_id":"ae1"}`, 201,
		map[string]any{"data": map[string]any{"id": "cr1", "client_secret": "sek"}}, "*management.Credential"},
	{"RotateCredential", func(o *orgResources) (any, error) { return o.RotateCredential(ctx(), "cr1") }, "POST",
		"/credentials/cr1/rotate", nil, "", 200, map[string]any{"data": map[string]any{"id": "cr1", "client_secret": "sek2"}},
		"*management.Credential"},
	{"RevokeCredential", func(o *orgResources) (any, error) { return o.RevokeCredential(ctx(), "cr1") }, "DELETE",
		"/credentials/cr1", nil, "", 200, deleted, "*management.Deleted"},
}

func typeName(v any) string {
	name := fmt.Sprintf("%T", v)
	// *management.Page[github.com/.../management.Client] -> *management.Page[...Client]
	if i := strings.Index(name, "["); i >= 0 {
		inner := name[i+1 : len(name)-1]
		inner = inner[strings.LastIndex(inner, ".")+1:]
		name = name[:i] + "[..." + inner + "]"
	}
	return name
}

func checkCase(t *testing.T, h *harness, prefix string, call func() (any, error), method, path string,
	query url.Values, body string, status int, answer map[string]any, want string) {
	t.Helper()
	h.api.on(method, prefix+path, jsonReply(status, answer))
	result, err := call()
	if err != nil {
		t.Fatal(err)
	}
	r := h.api.last()
	if r.Method != method || r.Path != "/api/v1"+prefix+path {
		t.Fatalf("sent %s %s", r.Method, r.Path)
	}
	if query == nil {
		query = url.Values{}
	}
	if !reflect.DeepEqual(r.Query, query) {
		t.Fatalf("query %v, want %v", r.Query, query)
	}
	var wantBody any
	if body != "" {
		if err := json.Unmarshal([]byte(body), &wantBody); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.bodyJSON(t); !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("body %s, want %s", r.Body, body)
	}
	if (body == "") != (r.Header.Get("Content-Type") == "") {
		t.Fatalf("Content-Type %q with body %q", r.Header.Get("Content-Type"), r.Body)
	}
	if got := typeName(result); got != want {
		t.Fatalf("result %s, want %s", got, want)
	}
	if method == "POST" {
		if !uuid.IsV4(r.Header.Get("Idempotency-Key")) {
			t.Fatalf("Idempotency-Key %q", r.Header.Get("Idempotency-Key"))
		}
	} else if r.Header.Get("Idempotency-Key") != "" {
		t.Fatal("Idempotency-Key on a " + method)
	}
}

func TestResourceMethods(t *testing.T) {
	for _, tc := range resourceCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			checkCase(t, h, "", func() (any, error) { return tc.call(h.client) }, tc.method, tc.path, tc.query, tc.body,
				tc.status, tc.answer, tc.want)
		})
	}
	for _, tc := range orgCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			checkCase(t, h, "", func() (any, error) { return tc.call(&h.client.orgResources) }, tc.method, tc.path, tc.query,
				tc.body, tc.status, tc.answer, tc.want)
		})
	}
}

func TestManagedClientMethodsAreScopedUnderTheClient(t *testing.T) {
	for _, tc := range orgCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			managed, err := h.client.ForManagedClient("mc1")
			if err != nil {
				t.Fatal(err)
			}
			if managed.ClientID != "mc1" {
				t.Fatalf("ClientID %q", managed.ClientID)
			}
			checkCase(t, h, "/clients/mc1", func() (any, error) { return tc.call(&managed.orgResources) }, tc.method, tc.path,
				tc.query, tc.body, tc.status, tc.answer, tc.want)
			if h.api.last().Header.Get("Authorization") != "Bearer "+testKey {
				t.Fatal("managed client sent another credential")
			}
		})
	}
}

func TestManagedClientIDIsEscaped(t *testing.T) {
	h := newHarness(t)
	managed, err := h.client.ForManagedClient("m/1")
	if err != nil {
		t.Fatal(err)
	}
	h.api.on("GET", "/clients/m%2F1/environments/e1", jsonReply(200, oneAnswer))
	if _, err := managed.GetEnvironment(ctx(), "e1"); err != nil {
		t.Fatal(err)
	}
}
