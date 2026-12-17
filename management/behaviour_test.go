package management

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/EndPointBlank/end_point_blank_go/internal/uuid"
)

func errorBody(code, message string, details any) map[string]any {
	e := map[string]any{"code": code, "message": message}
	if details != nil {
		e["details"] = details
	}
	return map[string]any{"error": e}
}

func withHeader(r reply, k, v string) reply {
	h := map[string]string{}
	for key, value := range r.headers {
		h[key] = value
	}
	h[k] = v
	r.headers = h
	return r
}

func asAPIError(t *testing.T, err error) *Error {
	t.Helper()
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *management.Error, got %T %v", err, err)
	}
	return apiErr
}

func secs(s ...float64) []time.Duration {
	out := []time.Duration{}
	for _, v := range s {
		out = append(out, time.Duration(v*float64(time.Second)))
	}
	return out
}

func sameSleeps(t *testing.T, got []time.Duration, want ...float64) {
	t.Helper()
	if got == nil {
		got = []time.Duration{}
	}
	if !reflect.DeepEqual(got, secs(want...)) {
		t.Fatalf("sleeps %v, want %v", got, secs(want...))
	}
}

// --- models -----------------------------------------------------------------

func TestOrganizationModel(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", jsonReply(200, map[string]any{"data": map[string]any{"id": "o1", "name": "Acme",
		"slug": "acme", "domain": nil, "key": map[string]any{"name": "ci", "scope": "read"}}}))
	org, err := h.client.GetOrganization(ctx())
	if err != nil {
		t.Fatal(err)
	}
	if org.ID != "o1" || org.Name != "Acme" || org.Slug != "acme" || org.Domain != "" || org.Key.Name != "ci" || org.Key.Scope != "read" {
		t.Fatalf("%+v", org)
	}
}

func TestClientRecordAndItsPreAssignments(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients/c1", jsonReply(200, map[string]any{"data": map[string]any{
		"id": "c1", "name": "Globex", "status": "pending", "invite_code": "INV-123", "managed": false,
		"claimed_at": nil, "client_organization": nil,
		"contacts": []any{map[string]any{"id": "k1", "email": "a@globex.test", "first_name": "A", "last_name": "B"}},
		"pre_assignments": map[string]any{
			"packages": []any{map[string]any{"id": "pp1", "api_package_id": "p1", "status": "refused",
				"refusal": map[string]any{"code": "nothing_published_in_environment", "message": "m", "at": "t"}}},
			"grants": []any{map[string]any{"id": "pg1", "target_application_id": "a1", "all_endpoints": true,
				"status": "pending", "also_granted_by_api_package_ids": []any{}}},
		},
		"future_field": 1,
	}}))
	client, err := h.client.GetClient(ctx(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if client.InviteCode != "INV-123" {
		t.Fatalf("invite code %q", client.InviteCode)
	}
	for _, text := range []string{client.String(), fmt.Sprintf("%v %+v %#v", *client, *client, *client), client.LogValue().String()} {
		if contains(text, "INV-123") {
			t.Fatalf("invite code in %q", text)
		}
	}
	if client.Contacts[0].Email != "a@globex.test" ||
		client.PreAssignments.Packages[0].Refusal.Code != CodeNothingPublishedInEnvironment ||
		!client.PreAssignments.Grants[0].AllEndpoints {
		t.Fatalf("%+v", client)
	}
	if client.Raw["future_field"] != float64(1) {
		t.Fatalf("raw %v", client.Raw)
	}
}

func TestPackageEndpointAddedCarriesWarnings(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/api_packages/p1/endpoints", jsonReply(201, map[string]any{
		"data": map[string]any{"id": "acc1", "application_id": "a1", "endpoint_id": "ep1", "all_endpoints": false,
			"endpoint": map[string]any{"id": "ep1", "path": "/orders", "action": "GET"}, "environment_id": "e1"},
		"warnings": []any{map[string]any{"code": "assignment_derives_nothing", "message": "m",
			"client_organization_id": "co1", "environment_id": "e2"}},
	}))
	added, err := h.client.AddPackageEndpoint(ctx(), "p1", AddPackageEndpointParams{ApplicationID: "a1", EnvironmentID: "e1", EndpointID: "ep1"})
	if err != nil {
		t.Fatal(err)
	}
	if added.Endpoint.Endpoint.Path != "/orders" || added.Warnings[0].Code != CodeAssignmentDerivesNothing ||
		added.Warnings[0].ClientOrganizationID != "co1" {
		t.Fatalf("%+v", added)
	}
}

func TestDeletedCarriesStillGrantedAndWarnings(t *testing.T) {
	h := newHarness(t)
	h.api.on("DELETE", "/clients/c1/grants/g1", jsonReply(200,
		map[string]any{"data": map[string]any{"id": "g1", "deleted": true, "still_granted_by_package": true}}))
	h.api.on("DELETE", "/api_packages/p1/endpoints/acc1", jsonReply(200, map[string]any{
		"data":     map[string]any{"id": "acc1", "deleted": true},
		"warnings": []any{map[string]any{"code": "assignment_derives_nothing", "message": "m"}}}))
	d, err := h.client.DeleteClientGrant(ctx(), "c1", "g1")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Deleted || d.StillGrantedByPackage == nil || !*d.StillGrantedByPackage || d.Warnings != nil {
		t.Fatalf("%+v", d)
	}
	d, err = h.client.RemovePackageEndpoint(ctx(), "p1", "acc1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Warnings) != 1 || d.Warnings[0].Code != CodeAssignmentDerivesNothing {
		t.Fatalf("%+v", d)
	}
}

func TestCredentialSecretIsReturnedButNotFormatted(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/credentials", jsonReply(201, map[string]any{"data": map[string]any{
		"id": "cr1", "client_id": "acme.abc", "client_secret": "s3cr3t-value", "secret_last_4": "alue",
		"application_environment_id": "ae1", "application_id": "a1",
		"environment":     map[string]any{"id": "e1", "name": "production"},
		"previous_secret": nil, "expired_at": nil, "created_at": "t", "updated_at": "t"}}))
	cred, err := h.client.CreateCredential(ctx(), "ae1")
	if err != nil {
		t.Fatal(err)
	}
	if cred.ClientSecret != "s3cr3t-value" || cred.Environment.Name != "production" {
		t.Fatalf("%+v", cred)
	}
	for _, text := range []string{cred.String(), fmt.Sprintf("%v %+v %#v", *cred, *cred, *cred), cred.LogValue().String()} {
		if contains(text, "s3cr3t-value") {
			t.Fatalf("secret in %q", text)
		}
	}
}

func TestRotatedCredentialNamesThePreviousSecret(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/credentials/cr1/rotate", jsonReply(200, map[string]any{"data": map[string]any{
		"id": "cr1", "client_secret": "new", "previous_secret": map[string]any{"last_4": "abcd", "expires_at": "t"}}}))
	cred, err := h.client.RotateCredential(ctx(), "cr1")
	if err != nil {
		t.Fatal(err)
	}
	if cred.PreviousSecret == nil || cred.PreviousSecret.Last4 != "abcd" {
		t.Fatalf("%+v", cred)
	}
	if r := h.api.last(); len(r.Body) != 0 || r.Header.Get("Content-Type") != "" {
		t.Fatal("rotate sent a body")
	}
}

// --- pagination ---------------------------------------------------------------

func TestOnePage(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients", jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c1"}, map[string]any{"id": "c2"}}, "next_cursor": "cur"}))
	p, err := h.client.ListClients(ctx(), ListOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 2 || p.Items[0].ID != "c1" || p.NextCursor != "cur" || !p.HasMore() {
		t.Fatalf("%+v", p)
	}
}

func TestLastPageHasNoMore(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients", jsonReply(200, map[string]any{"data": []any{}, "next_cursor": nil}))
	p, err := h.client.ListClients(ctx(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Items == nil || len(p.Items) != 0 || p.HasMore() {
		t.Fatalf("%+v", p)
	}
}

func TestIteratesEveryPage(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/api_packages",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "p1"}, map[string]any{"id": "p2"}}, "next_cursor": "cur2"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "p3"}, map[string]any{"id": "p4"}}, "next_cursor": "cur3"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "p5"}}, "next_cursor": nil}))
	items, err := h.client.IterAPIPackages(ctx(), 2).Collect()
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, p := range items {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "p1,p2,p3,p4,p5" {
		t.Fatalf("ids %v", ids)
	}
	queries := []string{}
	for _, r := range h.api.requests() {
		queries = append(queries, r.Query.Encode())
	}
	if strings.Join(queries, "|") != "limit=2|after=cur2&limit=2|after=cur3&limit=2" {
		t.Fatalf("queries %v", queries)
	}
}

func TestIteratingIsLazy(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/environments", jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "e1"}}, "next_cursor": "more"}))
	it := h.client.IterEnvironments(ctx(), 0)
	if len(h.api.requests()) != 0 {
		t.Fatal("a request was sent before Next")
	}
	if !it.Next() || it.Item().ID != "e1" {
		t.Fatal(it.Err())
	}
	if len(h.api.requests()) != 1 {
		t.Fatal("want exactly one request")
	}
}

func TestIteratesANestedListWithFilters(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients/c1/grants",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "g1"}}, "next_cursor": "n"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "g2"}}, "next_cursor": nil}))
	h.api.on("GET", "/credentials",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "cr1"}}, "next_cursor": "n"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "cr2"}}, "next_cursor": nil}))
	grants, err := h.client.IterClientGrants(ctx(), "c1", 0).Collect()
	if err != nil || len(grants) != 2 || grants[1].ID != "g2" {
		t.Fatal(grants, err)
	}
	creds, err := h.client.IterCredentials(ctx(), ListCredentialsOptions{ApplicationEnvironmentID: "ae1"}).Collect()
	if err != nil || len(creds) != 2 || creds[1].ID != "cr2" {
		t.Fatal(creds, err)
	}
	if got := h.api.requests()[3].Query.Encode(); got != "after=n&application_environment_id=ae1" {
		t.Fatalf("query %q", got)
	}
}

func TestIteratorsOfEveryList(t *testing.T) {
	h := newHarness(t)
	idsOf := map[string]func() (int, error){
		"/applications": func() (int, error) { x, err := h.client.IterApplications(ctx(), 0).Collect(); return len(x), err },
		"/applications/a1/environments": func() (int, error) {
			x, err := h.client.IterApplicationEnvironments(ctx(), "a1", 0).Collect()
			return len(x), err
		},
		"/api_packages/p1/endpoints": func() (int, error) {
			x, err := h.client.IterPackageEndpoints(ctx(), "p1", 0).Collect()
			return len(x), err
		},
		"/endpoints": func() (int, error) {
			x, err := h.client.IterEndpoints(ctx(), ListEndpointsOptions{Version: "2"}).Collect()
			return len(x), err
		},
		"/clients": func() (int, error) { x, err := h.client.IterClients(ctx(), 0).Collect(); return len(x), err },
		"/clients/c1/packages": func() (int, error) {
			x, err := h.client.IterClientPackages(ctx(), "c1", 0).Collect()
			return len(x), err
		},
	}
	for path, collect := range idsOf {
		h.api.on("GET", path, jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "x"}}, "next_cursor": nil}))
		if n, err := collect(); err != nil || n != 1 {
			t.Fatalf("%s: %d %v", path, n, err)
		}
	}
}

func TestTheManagedClientIteratesItsOwnLists(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients/mc1/applications",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "a1"}}, "next_cursor": "n"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "a2"}}, "next_cursor": nil}))
	m, _ := h.client.ForManagedClient("mc1")
	apps, err := m.IterApplications(ctx(), 0).Collect()
	if err != nil || len(apps) != 2 || apps[1].ID != "a2" {
		t.Fatal(apps, err)
	}
}

func TestRefusesABadLimitWithoutARequest(t *testing.T) {
	h := newHarness(t)
	for _, limit := range []int{101, -1} {
		if _, err := h.client.ListClients(ctx(), ListOptions{Limit: limit}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("limit %d: %v", limit, err)
		}
		for _, it := range []*Iterator[ClientRecord]{h.client.IterClients(ctx(), limit)} {
			if it.Next() || !errors.Is(it.Err(), ErrInvalidArgument) {
				t.Fatalf("iterator limit %d: %v", limit, it.Err())
			}
		}
		if it := h.client.IterClientGrants(ctx(), "c1", limit); it.Next() || !errors.Is(it.Err(), ErrInvalidArgument) {
			t.Fatalf("grants iterator limit %d: %v", limit, it.Err())
		}
	}
	if it := h.client.IterClientGrants(ctx(), "..", 0); it.Next() || !errors.Is(it.Err(), ErrInvalidArgument) {
		t.Fatal("bad id accepted by an iterator")
	}
	if len(h.api.requests()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestARepeatedCursorStopsPagingLoudly(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c1"}}, "next_cursor": "same"}),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c2"}}, "next_cursor": "same"}))
	items, err := h.client.IterClients(ctx(), 0).Collect()
	if len(items) != 2 || items[1].ID != "c2" || !errors.Is(err, ErrInvalidResponse) {
		t.Fatal(items, err)
	}
	if !contains(err.Error(), "same next_cursor twice") || len(h.api.requests()) != 2 {
		t.Fatal(err)
	}
}

func TestAcceptsTheLimitBounds(t *testing.T) {
	for _, limit := range []int{1, 100} {
		h := newHarness(t)
		h.api.on("GET", "/clients", jsonReply(200, map[string]any{"data": []any{}, "next_cursor": nil}))
		if _, err := h.client.ListClients(ctx(), ListOptions{Limit: limit}); err != nil {
			t.Fatal(err)
		}
		if got := h.api.last().Query.Encode(); got != fmt.Sprintf("limit=%d", limit) {
			t.Fatalf("query %q", got)
		}
	}
}

// --- managed clients' owners and portal sessions -------------------------------

func TestUpdateClientIsNeverRetriedAfterA5xx(t *testing.T) {
	h := newHarness(t)
	h.api.on("PATCH", "/clients/c1", jsonReply(500, errorBody("internal_server_error", "boom", nil)))
	_, err := h.client.UpdateClient(ctx(), "c1", UpdateClientParams{OwnerEmail: ptr("owner@initech.test")})
	if !errors.Is(err, ErrServer) || len(h.api.requests()) != 1 {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
	if h.api.last().Header.Get("Idempotency-Key") != "" {
		t.Fatal("PATCH carried an Idempotency-Key")
	}
}

func TestUpdateClientIsNotRetriedAfterALostConnection(t *testing.T) {
	h := newHarness(t)
	h.api.on("PATCH", "/clients/c1", reply{drop: true})
	_, err := h.client.UpdateClient(ctx(), "c1", UpdateClientParams{OwnerEmail: ptr("owner@initech.test")})
	if !errors.Is(err, ErrConnection) || len(h.api.requests()) != 1 {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
}

func TestCreatePortalSessionAnswersTheSession(t *testing.T) {
	h := newHarness(t)
	data := map[string]any{"client_id": "c1", "url": "https://portal.test/managed/sessions/abc",
		"expires_at": "2026-10-07T12:01:00Z", "return_url": nil}
	h.api.on("POST", "/clients/c1/portal_sessions", jsonReply(201, map[string]any{"data": data}))
	s, err := h.client.CreatePortalSession(ctx(), "c1", PortalSessionParams{})
	if err != nil {
		t.Fatal(err)
	}
	if s.ClientID != "c1" || s.URL != "https://portal.test/managed/sessions/abc" || s.ExpiresAt != "2026-10-07T12:01:00Z" || s.ReturnURL != "" {
		t.Fatalf("%+v", s)
	}
	if !reflect.DeepEqual(s.Raw, data) {
		t.Fatalf("raw %v", s.Raw)
	}
	for _, text := range []string{s.String(), fmt.Sprintf("%v %+v %#v", *s, *s, *s), s.LogValue().String()} {
		if contains(text, "sessions/abc") {
			t.Fatalf("link in %q", text)
		}
	}
	r := h.api.last()
	if len(r.Body) != 0 || r.Header.Get("Content-Type") != "" || !uuid.IsV4(r.Header.Get("Idempotency-Key")) {
		t.Fatalf("%+v", r)
	}
}

func TestCreatePortalSessionSendsANewKeyOnEveryCallUnlessGivenOne(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients/c1/portal_sessions", jsonReply(201, map[string]any{"data": map[string]any{"client_id": "c1"}}))
	for i := 0; i < 2; i++ {
		if _, err := h.client.CreatePortalSession(ctx(), "c1", PortalSessionParams{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.client.CreatePortalSession(ctx(), "c1", PortalSessionParams{}, WithIdempotencyKey("click-1")); err != nil {
		t.Fatal(err)
	}
	calls := h.api.requests()
	if calls[0].Header.Get("Idempotency-Key") == calls[1].Header.Get("Idempotency-Key") {
		t.Fatal("the key was reused")
	}
	if calls[2].Header.Get("Idempotency-Key") != "click-1" {
		t.Fatal("the caller's key was not sent")
	}
}

func TestCreatePortalSessionAnswersTheRefusal(t *testing.T) {
	for _, code := range []string{"client_not_managed", "client_being_removed", "owner_email_missing", "return_url_not_registered"} {
		h := newHarness(t)
		h.api.on("POST", "/clients/c1/portal_sessions", jsonReply(422, errorBody(code, "no", nil)))
		_, err := h.client.CreatePortalSession(ctx(), "c1", PortalSessionParams{ReturnURL: ptr("")})
		e := asAPIError(t, err)
		if !errors.Is(err, ErrRequestRefused) || string(e.Code) != code || e.Status != 422 {
			t.Fatal(err)
		}
		if string(h.api.last().Body) != `{"return_url":""}` {
			t.Fatalf("body %s", h.api.last().Body)
		}
	}
}

func TestCreatePortalSessionSaysToCreateANewSessionWhenAKeyIsReused(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients/c1/portal_sessions", jsonReply(409, errorBody("idempotency_replay_unavailable", "server text.", nil)))
	_, err := h.client.CreatePortalSession(ctx(), "c1", PortalSessionParams{}, WithIdempotencyKey("k1"))
	e := asAPIError(t, err)
	if e.Code != CodeIdempotencyReplayUnavailable || e.Status != 409 || !errors.Is(err, ErrIdempotencyReplayUnavailable) {
		t.Fatal(err)
	}
	if !contains(e.Message, "was not retried") || !contains(e.Message, "portal session, create a new one with a new key") {
		t.Fatal(e.Message)
	}
	if len(h.api.requests()) != 1 {
		t.Fatal("retried")
	}
	sameSleeps(t, h.sleeps.got())
}

func TestClaimInviteWithoutReturnToLeavesItOut(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients/c1/claim_invites", jsonReply(422, errorBody("return_to_not_registered", "no", nil)))
	_, err := h.client.SendClaimInvite(ctx(), "c1", ClaimInviteParams{Email: "o@initech.test", ReturnTo: "https://evil.example.test/"})
	if e := asAPIError(t, err); e.Code != CodeReturnToNotRegistered || !errors.Is(err, ErrRequestRefused) {
		t.Fatal(err)
	}
	if !contains(string(h.api.last().Body), `"return_to":"https://evil.example.test/"`) {
		t.Fatalf("body %s", h.api.last().Body)
	}
}

// --- idempotency and retries ----------------------------------------------------

func TestEachPostGetsItsOwnGeneratedKey(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/environments", jsonReply(201, oneAnswer))
	for _, name := range []string{"A", "B"} {
		if _, err := h.client.CreateEnvironment(ctx(), CreateEnvironmentParams{Name: name, Domain: "x.test"}); err != nil {
			t.Fatal(err)
		}
	}
	calls := h.api.requests()
	a, b := calls[0].Header.Get("Idempotency-Key"), calls[1].Header.Get("Idempotency-Key")
	if a == b || !uuid.IsV4(a) || !uuid.IsV4(b) {
		t.Fatalf("keys %q %q", a, b)
	}
}

func TestTheCallersKeyIsSent(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients/c1/packages", jsonReply(201, oneAnswer))
	if _, err := h.client.AssignPackage(ctx(), "c1", "p1", "e1", WithIdempotencyKey("assign-c1-p1")); err != nil {
		t.Fatal(err)
	}
	if h.api.last().Header.Get("Idempotency-Key") != "assign-c1-p1" {
		t.Fatal(h.api.last().Header)
	}
}

func TestRefusesABadIdempotencyKeyWithoutARequest(t *testing.T) {
	h := newHarness(t)
	for _, key := range []string{"", "   ", strings.Repeat("x", 256), strings.Repeat("é", 128), "a\r\nb"} {
		if _, err := h.client.CreateAPIPackage(ctx(), "Gold", WithIdempotencyKey(key)); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("%q: %v", key, err)
		}
	}
	if len(h.api.requests()) != 0 {
		t.Fatal("a refused key was sent")
	}
	h.api.on("POST", "/api_packages", jsonReply(201, oneAnswer))
	if _, err := h.client.CreateAPIPackage(ctx(), "Gold", WithIdempotencyKey(strings.Repeat("x", 255))); err != nil {
		t.Fatalf("a 255-byte key was refused: %v", err)
	}
	if len(h.api.requests()) != 1 {
		t.Fatal("want one request")
	}
}

func TestTheSameGeneratedKeyIsReusedOnRetry(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/applications",
		jsonReply(503, errorBody("audit_unavailable", "later", nil)),
		jsonReply(500, errorBody("internal_server_error", "boom", nil)),
		jsonReply(201, oneAnswer))
	if _, err := h.client.CreateApplication(ctx(), CreateApplicationParams{Name: "Orders",
		EnvironmentBaseURLs: map[string]string{"e1": "https://orders.test"}}); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, r := range h.api.requests() {
		keys[r.Header.Get("Idempotency-Key")] = true
	}
	if len(h.api.requests()) != 3 || len(keys) != 1 {
		t.Fatalf("%d calls, keys %v", len(h.api.requests()), keys)
	}
	sameSleeps(t, h.sleeps.got(), 0.5, 1.0)
}

func TestTheCallersKeyIsReusedOnRetryAfter429(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/credentials/cr1/rotate",
		withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "3"),
		jsonReply(200, map[string]any{"data": map[string]any{"id": "cr1", "client_secret": "s"}}))
	if _, err := h.client.RotateCredential(ctx(), "cr1", WithIdempotencyKey("rotate-1")); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.api.requests() {
		if r.Header.Get("Idempotency-Key") != "rotate-1" {
			t.Fatal(r.Header)
		}
	}
	sameSleeps(t, h.sleeps.got(), 3)
}

func TestInProgressIsRetriedWithTheSameKey(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients",
		jsonReply(409, errorBody("idempotency_request_in_progress", "wait", nil)),
		jsonReply(201, map[string]any{"data": map[string]any{"id": "c1"}}))
	if _, err := h.client.CreateClient(ctx(), CreateClientParams{Name: "Globex"}); err != nil {
		t.Fatal(err)
	}
	calls := h.api.requests()
	if len(calls) != 2 || calls[0].Header.Get("Idempotency-Key") != calls[1].Header.Get("Idempotency-Key") {
		t.Fatal(calls)
	}
	sameSleeps(t, h.sleeps.got(), 0.5)
}

func TestALostConnectionOnPostIsRetriedWithTheSameKey(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/api_packages", reply{drop: true}, jsonReply(201, oneAnswer))
	if _, err := h.client.CreateAPIPackage(ctx(), "Gold"); err != nil {
		t.Fatal(err)
	}
	calls := h.api.requests()
	if len(calls) != 2 || calls[0].Header.Get("Idempotency-Key") != calls[1].Header.Get("Idempotency-Key") {
		t.Fatal(calls)
	}
	if string(calls[1].Body) != `{"name":"Gold"}` {
		t.Fatalf("retried body %s", calls[1].Body)
	}
}

func TestReplayUnavailableIsNotRetriedAndSaysToReadTheResource(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/credentials", withHeader(
		jsonReply(409, errorBody("idempotency_replay_unavailable", "can't be replayed.", nil)), "Location", "/api/v1/credentials/cr1"))
	_, err := h.client.CreateCredential(ctx(), "ae1", WithIdempotencyKey("k1"))
	e := asAPIError(t, err)
	if !errors.Is(err, ErrConflict) || !errors.Is(err, ErrIdempotencyReplayUnavailable) || e.Status != 409 {
		t.Fatal(err)
	}
	if e.Location != "/api/v1/credentials/cr1" || !contains(e.Message, "read or list the resource") ||
		!contains(e.Message, "rotate the credential if its secret was lost") {
		t.Fatalf("%+v", e)
	}
	if len(h.api.requests()) != 1 {
		t.Fatal("retried")
	}
	sameSleeps(t, h.sleeps.got())
}

func Test429WaitsRetryAfterThenSucceeds(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients",
		withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "7"),
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c1"}}, "next_cursor": nil}))
	p, err := h.client.ListClients(ctx(), ListOptions{})
	if err != nil || p.Items[0].ID != "c1" {
		t.Fatal(p, err)
	}
	sameSleeps(t, h.sleeps.got(), 7)
}

func Test429IsRetriedABoundedNumberOfTimes(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", withHeader(jsonReply(429, errorBody("rate_limited", "slow down", nil)), "Retry-After", "2"))
	_, err := h.client.GetOrganization(ctx())
	e := asAPIError(t, err)
	if !errors.Is(err, ErrRateLimited) || e.RetryAfter == nil || *e.RetryAfter != 2*time.Second || e.Status != 429 {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 2, 2)
	if len(h.api.requests()) != 3 {
		t.Fatal(len(h.api.requests()))
	}
}

func TestRetriesAreConfigurable(t *testing.T) {
	h := newHarness(t, WithMaxRetries(4))
	limited := withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "1")
	h.api.on("GET", "/organization", limited, limited, limited, limited,
		jsonReply(200, map[string]any{"data": map[string]any{"id": "o1"}}))
	org, err := h.client.GetOrganization(ctx())
	if err != nil || org.ID != "o1" {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 1, 1, 1, 1)
}

func TestRetriesCanBeTurnedOff(t *testing.T) {
	h := newHarness(t, WithMaxRetries(0))
	h.api.on("GET", "/organization", withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "1"))
	if _, err := h.client.GetOrganization(ctx()); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
	if h.client.MaxRetries() != 0 {
		t.Fatal("MaxRetries")
	}
}

func TestARetryAfterLongerThanMaxRetryWaitIsNotWaitedOut(t *testing.T) {
	h := newHarness(t, WithMaxRetryWait(5*time.Second))
	h.api.on("GET", "/organization", withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "30"))
	_, err := h.client.GetOrganization(ctx())
	if e := asAPIError(t, err); e.RetryAfter == nil || *e.RetryAfter != 30*time.Second {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
}

func TestRetryAfterAsAnHTTPDate(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization",
		withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "Wed, 21 Oct 2015 07:28:00 GMT"),
		jsonReply(200, map[string]any{"data": map[string]any{"id": "o1"}}))
	if _, err := h.client.GetOrganization(ctx()); err != nil {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 0)
}

func Test429WithoutRetryAfterBacksOff(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", jsonReply(429, errorBody("rate_limited", "slow", nil)),
		jsonReply(200, map[string]any{"data": map[string]any{"id": "o1"}}))
	if _, err := h.client.GetOrganization(ctx()); err != nil {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 0.5)
}

func TestPatchIsRetriedAfter429(t *testing.T) {
	h := newHarness(t)
	h.api.on("PATCH", "/applications/a1",
		withHeader(jsonReply(429, errorBody("rate_limited", "slow", nil)), "Retry-After", "1"), jsonReply(200, oneAnswer))
	if _, err := h.client.UpdateApplication(ctx(), "a1", UpdateApplicationParams{Public: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 1)
}

func TestPatchIsNeverRetriedAfterA5xx(t *testing.T) {
	for status, code := range map[int]string{500: "internal_server_error", 503: "intake_unavailable"} {
		h := newHarness(t)
		h.api.on("PATCH", "/environments/e1", jsonReply(status, errorBody(code, "no", nil)))
		if _, err := h.client.UpdateEnvironment(ctx(), "e1", UpdateEnvironmentParams{Name: ptr("x")}); !errors.Is(err, ErrServer) {
			t.Fatal(err)
		}
		if len(h.api.requests()) != 1 {
			t.Fatal("retried")
		}
		sameSleeps(t, h.sleeps.got())
	}
}

func TestPatchIsNotRetriedAfterALostConnection(t *testing.T) {
	h := newHarness(t)
	h.api.on("PATCH", "/api_packages/p1", reply{drop: true})
	if _, err := h.client.UpdateAPIPackage(ctx(), "p1", "x"); !errors.Is(err, ErrConnection) {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
}

func TestGetAndDeleteAreRetriedAfterA5xx(t *testing.T) {
	cases := map[string]struct {
		path string
		call func(c *Client) error
	}{
		"GET":    {"/organization", func(c *Client) error { _, err := c.GetOrganization(ctx()); return err }},
		"DELETE": {"/credentials/cr1", func(c *Client) error { _, err := c.RevokeCredential(ctx(), "cr1"); return err }},
	}
	for method, tc := range cases {
		h := newHarness(t)
		h.api.on(method, tc.path,
			jsonReply(503, errorBody("intake_unavailable", "later", nil)),
			reply{status: 502, body: "<html>bad gateway</html>", headers: map[string]string{"Content-Type": "text/html"}},
			jsonReply(200, map[string]any{"data": map[string]any{"id": "x", "deleted": true}}))
		if err := tc.call(h.client); err != nil {
			t.Fatal(method, err)
		}
		if len(h.api.requests()) != 3 {
			t.Fatal(method, len(h.api.requests()))
		}
		sameSleeps(t, h.sleeps.got(), 0.5, 1.0)
	}
}

func TestALostConnectionIsRetriedThenReturned(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", reply{drop: true})
	_, err := h.client.GetOrganization(ctx())
	e := asAPIError(t, err)
	if !errors.Is(err, ErrConnection) || e.Code != CodeConnectionError || e.Status != 0 {
		t.Fatal(err)
	}
	if len(h.api.requests()) != 3 {
		t.Fatal(len(h.api.requests()))
	}
	sameSleeps(t, h.sleeps.got(), 0.5, 1.0)
}

func TestA4xxIsNotRetried(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients/c1", jsonReply(404, errorBody("not_found", "Not found.", nil)))
	if _, err := h.client.GetClient(ctx(), "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got())
}

func TestBackoffIsCapped(t *testing.T) {
	h := newHarness(t, WithMaxRetries(6))
	h.api.on("GET", "/organization", jsonReply(500, errorBody("internal_server_error", "boom", nil)))
	if _, err := h.client.GetOrganization(ctx()); !errors.Is(err, ErrServer) {
		t.Fatal(err)
	}
	sameSleeps(t, h.sleeps.got(), 0.5, 1, 2, 4, 8, 8)
}

func TestACancelledContextStopsRetrying(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET", "/organization", jsonReply(503, errorBody("intake_unavailable", "later", nil)))
	c, err := New(testKey, WithBaseURL(api.server.URL), WithLogger(newHarness(t).client.t.logger),
		WithSleep(func(ctx context.Context, d time.Duration) error { return context.Canceled }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetOrganization(ctx())
	if !errors.Is(err, ErrServiceUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(api.requests()) != 1 {
		t.Fatal(len(api.requests()))
	}
}

// --- error mapping ----------------------------------------------------------------

func TestNotFound(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/api_packages/p1", jsonReply(404, errorBody("not_found", "Not found.", nil)))
	_, err := h.client.GetAPIPackage(ctx(), "p1")
	e := asAPIError(t, err)
	if e.Code != CodeNotFound || e.Message != "Not found." || e.Status != 404 || e.Details != nil {
		t.Fatalf("%+v", e)
	}
	if e.Method != "GET" || e.Path != "/api_packages/p1" {
		t.Fatalf("%s %s", e.Method, e.Path)
	}
	if err.Error() != "404 not_found: Not found. (GET /api_packages/p1)" {
		t.Fatal(err.Error())
	}
	if !errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		t.Fatal("class")
	}
}

func TestValidationFailedCarriesDetails(t *testing.T) {
	h := newHarness(t)
	details := map[string]any{"name": []any{"can't be blank"}}
	h.api.on("POST", "/environments", jsonReply(422, errorBody("validation_failed", "The request has invalid fields.", details)))
	_, err := h.client.CreateEnvironment(ctx(), CreateEnvironmentParams{Domain: "x.test"})
	e := asAPIError(t, err)
	if !errors.Is(err, ErrValidationFailed) || errors.Is(err, ErrRequestRefused) || !reflect.DeepEqual(e.Details, details) || e.Status != 422 {
		t.Fatalf("%+v", e)
	}
}

func TestPlanLimit(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients", jsonReply(402, errorBody("plan_limit", "upgrade", nil)))
	_, err := h.client.CreateClient(ctx(), CreateClientParams{Name: "Globex"})
	if e := asAPIError(t, err); !errors.Is(err, ErrPlanLimit) || e.Code != CodePlanLimit || e.Status != 402 {
		t.Fatal(err)
	}
}

func TestEachCodeMapsToItsClass(t *testing.T) {
	cases := []struct {
		status int
		code   string
		class  error
	}{
		{401, "missing_key", ErrAuthentication}, {401, "invalid_key", ErrAuthentication},
		{401, "runtime_credential_refused", ErrAuthentication}, {403, "insufficient_scope", ErrInsufficientScope},
		{400, "invalid_pagination", ErrBadRequest}, {409, "intake_credential", ErrConflict},
		{409, "grant_revoked_concurrently", ErrConflict}, {422, "has_dependents", ErrRequestRefused},
		{422, "delete_refused", ErrRequestRefused}, {422, "nothing_published_in_environment", ErrRequestRefused},
		{422, "return_to_not_registered", ErrRequestRefused}, {503, "audit_unavailable", ErrServiceUnavailable},
		{503, "audit_unavailable", ErrServer}, {500, "internal_server_error", ErrServer},
	}
	for _, tc := range cases {
		h := newHarness(t, WithMaxRetries(0))
		h.api.on("DELETE", "/applications/a1", jsonReply(tc.status, errorBody(tc.code, "no", nil)))
		_, err := h.client.DeleteApplication(ctx(), "a1")
		e := asAPIError(t, err)
		if !errors.Is(err, tc.class) || string(e.Code) != tc.code || e.Status != tc.status {
			t.Fatalf("%d %s: %v", tc.status, tc.code, err)
		}
	}
}

// The codes the API documents, with their HTTP statuses.
var documentedStatus = map[string]int{
	"missing_key": 401, "invalid_key": 401, "runtime_credential_refused": 401, "insufficient_scope": 403,
	"audit_unavailable": 503, "rate_limited": 429, "plan_limit": 402, "validation_failed": 422,
	"not_found": 404, "invalid_pagination": 400, "invalid_filter": 422, "invalid_idempotency_key": 400,
	"idempotency_key_reused": 422, "idempotency_request_in_progress": 409,
	"idempotency_replay_unavailable": 409, "bad_request": 400, "internal_server_error": 500,
	"has_dependents": 422, "protected": 422, "invalid_environment_base_urls": 422, "api_package_assigned": 422,
	"intake_sync_failed": 422, "delete_refused": 422, "intake_credential": 409, "intake_rejected": 422,
	"intake_unavailable": 503, "invalid_contacts": 422, "invalid_packages": 422, "invalid_grants": 422,
	"invalid_managed": 422, "client_not_accepted": 422, "client_accepted": 422, "client_not_managed": 422,
	"already_a_member": 422, "already_invited": 409, "invite_accepted": 422, "invite_not_open": 422,
	"invite_rate_limited": 429, "not_an_email_invite": 422, "client_being_removed": 422,
	"client_not_removable": 422, "managed_client_has_credentials": 422, "api_package_not_found": 422,
	"environment_not_found": 422, "already_assigned": 422, "nothing_published_in_environment": 422,
	"application_not_found": 422, "endpoint_not_found": 422, "environment_not_in_application": 422,
	"already_granted": 422, "grant_revoked_concurrently": 409, "return_to_not_registered": 422,
	"return_url_not_registered": 422, "owner_email_missing": 422,
}

var classByDocumentedStatus = map[int]error{
	400: ErrBadRequest, 401: ErrAuthentication, 402: ErrPlanLimit, 403: ErrInsufficientScope, 404: ErrNotFound,
	409: ErrConflict, 422: ErrRequestRefused, 429: ErrRateLimited, 500: ErrServer, 503: ErrServiceUnavailable,
}

func TestDocumentedCodesListsExactlyTheDocumentedCodes(t *testing.T) {
	got := map[string]bool{}
	for _, c := range DocumentedCodes {
		if c == CodeAssignmentDerivesNothing {
			continue // a warning code, not an error
		}
		got[string(c)] = true
	}
	for code := range documentedStatus {
		if !got[code] {
			t.Errorf("missing %s", code)
		}
		delete(got, code)
	}
	if len(got) != 0 {
		t.Errorf("extra %v", got)
	}
}

func TestEachDocumentedCodeIsAClassOfItsStatus(t *testing.T) {
	for code, status := range documentedStatus {
		h := newHarness(t, WithMaxRetries(0))
		h.api.on("GET", "/organization", jsonReply(status, errorBody(code, "no", nil)))
		_, err := h.client.GetOrganization(ctx())
		want := classByDocumentedStatus[status]
		if code == "validation_failed" {
			want = ErrValidationFailed
		}
		if e := asAPIError(t, err); !errors.Is(err, want) || string(e.Code) != code || e.Status != status {
			t.Errorf("%s: %v", code, err)
		}
	}
}

func TestAnUnknownCodeStillSurfaces(t *testing.T) {
	h := newHarness(t)
	h.api.on("POST", "/clients/c1/grants", jsonReply(422, errorBody("brand_new_refusal", "New.", nil)))
	_, err := h.client.CreateClientGrant(ctx(), "c1", CreateClientGrantParams{TargetApplicationID: "a1", EnvironmentID: "e1"})
	if e := asAPIError(t, err); !errors.Is(err, ErrRequestRefused) || e.Code != "brand_new_refusal" || e.Message != "New." {
		t.Fatal(err)
	}
}

func TestAnUnknownStatusHasNoClass(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", jsonReply(418, errorBody("teapot", "short and stout", nil)))
	_, err := h.client.GetOrganization(ctx())
	e := asAPIError(t, err)
	if e.Code != "teapot" {
		t.Fatal(err)
	}
	for _, class := range []error{ErrBadRequest, ErrNotFound, ErrConflict, ErrRequestRefused, ErrServer, ErrInvalidResponse} {
		if errors.Is(err, class) {
			t.Fatalf("418 matched %v", class)
		}
	}
}

func TestANonJSONErrorBody(t *testing.T) {
	h := newHarness(t, WithMaxRetries(0))
	h.api.on("GET", "/organization", reply{status: 502, body: "<html>Bad Gateway</html>", headers: map[string]string{"Content-Type": "text/html"}})
	_, err := h.client.GetOrganization(ctx())
	e := asAPIError(t, err)
	if !errors.Is(err, ErrServer) || e.Code != "http_502" || e.Status != 502 || !contains(e.Message, "text/html") {
		t.Fatal(err)
	}
}

func TestAJSONErrorBodyOfAnotherShape(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", jsonReply(404, map[string]any{"errors": map[string]any{"detail": "Not Found"}}))
	_, err := h.client.GetOrganization(ctx())
	if e := asAPIError(t, err); !errors.Is(err, ErrNotFound) || e.Code != "http_404" {
		t.Fatal(err)
	}
}

func TestASuccessBodyThatIsNotJSON(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization", reply{status: 200, body: "ok", headers: map[string]string{"Content-Type": "text/plain"}})
	if _, err := h.client.GetOrganization(ctx()); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal(err)
	}
}

func TestASuccessBodyWithoutData(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients", jsonReply(200, map[string]any{"items": []any{}}))
	h.api.on("GET", "/organization", jsonReply(200, map[string]any{"data": []any{}}))
	h.api.on("DELETE", "/clients/c1", reply{status: 204})
	if _, err := h.client.ListClients(ctx(), ListOptions{}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal(err)
	}
	if _, err := h.client.GetOrganization(ctx()); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal(err)
	}
	if _, err := h.client.DeleteClient(ctx(), "c1"); !errors.Is(err, ErrInvalidResponse) {
		t.Fatal(err)
	}
}

func TestErrorsAndLogsNeverCarryTheKeyOrASecret(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/organization",
		jsonReply(401, errorBody("invalid_key", "The key is invalid.", nil)))
	_, err := h.client.GetOrganization(ctx())
	if !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
	h.api.on("POST", "/credentials",
		jsonReply(503, errorBody("intake_unavailable", "later", nil)),
		jsonReply(201, map[string]any{"data": map[string]any{"id": "cr1", "client_secret": "s3cr3t-value"}}))
	h.api.on("GET", "/clients", reply{drop: true}, jsonReply(200, map[string]any{"data": []any{}}))
	if _, err := h.client.CreateCredential(ctx(), "ae1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.ListClients(ctx(), ListOptions{}); err != nil {
		t.Fatal(err)
	}
	logs := h.logs.String()
	if !contains(logs, "retry 1/2") {
		t.Fatalf("retries are not logged: %s", logs)
	}
	for _, text := range []string{err.Error(), fmt.Sprintf("%+v %#v", err, err), logs} {
		if contains(text, testKey) || contains(text, "s3cr3t-value") {
			t.Fatalf("leaked in %q", text)
		}
	}
}

func TestARequestThatCannotBeBuiltIsNamedByKindOnly(t *testing.T) {
	h := newHarness(t)
	h.client.t.baseURL = "http://bad host" // unreachable through New; forces a build error
	_, err := h.client.GetOrganization(ctx())
	e := asAPIError(t, err)
	if e.Code != CodeRequestError || contains(err.Error(), testKey) || len(h.api.requests()) != 0 {
		t.Fatal(err)
	}
}

func TestUserAgentNamesTheGoSDK(t *testing.T) {
	if !strings.HasPrefix(UserAgent(), "end-point-blank-go/") || !strings.HasSuffix(UserAgent(), " (management; go)") {
		t.Fatal(UserAgent())
	}
	_ = http.MethodGet
}
