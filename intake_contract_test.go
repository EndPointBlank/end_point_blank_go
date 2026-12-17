package endpointblank

// The names every command that POSTs to intake's /api/authorize must send
// its request under, asserted against both commands from one list (a port of
// the Python SDK's test_intake_param_contract.py). Authenticate and Authorize
// post to the same URL and intake reads one set of keys from both bodies; a
// command that spells a key its own way is silently refused (a body without
// http_method is answered 401 invalid_params whatever credential it carries).

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What intake reads on POST /api/authorize. Every other key is ignored.
var readByIntake = []string{"client_auth", "path", "http_method", "endpoint_version", "source_ip"}

// Spellings intake has never read.
var ignoredByIntake = []string{"action", "version", "ip_address"}

type authCommand struct {
	name string
	run  func(*http.Request) (*http.Request, error)
}

var authCommands = []authCommand{
	{"basic_authenticate", Authenticate},
	{"endpoint_authorize", Authorize},
}

type sendOpts struct {
	pattern string
	version string
	method  string
	remote  string
}

func sendAuth(t *testing.T, f *fakeIntake, cmd authCommand, o sendOpts) recordedCall {
	t.Helper()
	f.reset()
	AuthCache().Clear()
	if o.method == "" {
		o.method = http.MethodGet
	}
	if o.pattern == "" {
		o.pattern = "/students/{id}"
	}
	if o.version == "" {
		o.version = "1"
	}
	r := httptest.NewRequest(o.method, "http://students.test/students/5", nil)
	r.Header.Set("Authorization", "Basic Y2xpZW50")
	r.RemoteAddr = "10.0.0.1:5555"
	if o.remote != "" {
		r.RemoteAddr = o.remote + ":5555"
	}
	r.Header.Set("X-Api-Version", "v"+o.version)
	r = WithRoutePattern(r, o.pattern)
	if _, err := cmd.run(r); err != nil {
		t.Fatalf("%s refused: %v", cmd.name, err)
	}
	calls := f.callsTo("/api/authorize")
	if len(calls) != 1 {
		t.Fatalf("%s made %d authorize calls", cmd.name, len(calls))
	}
	return calls[0]
}

func TestTheNamesIntakeReads(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	for _, cmd := range authCommands {
		t.Run(cmd.name, func(t *testing.T) {
			body := sendAuth(t, f, cmd, sendOpts{}).Body
			for _, key := range readByIntake {
				if _, ok := body[key]; !ok {
					t.Errorf("sends no %q; intake reads it", key)
				}
			}
			for _, key := range ignoredByIntake {
				if _, ok := body[key]; ok {
					t.Errorf("sends %q; intake never reads it", key)
				}
			}
			if got := sendAuth(t, f, cmd, sendOpts{method: http.MethodDelete}).Body["http_method"]; got != "DELETE" {
				t.Errorf("http_method = %v", got)
			}
			if got := sendAuth(t, f, cmd, sendOpts{version: "3"}).Body["endpoint_version"]; got != "3" {
				t.Errorf("endpoint_version = %v", got)
			}
			if got := sendAuth(t, f, cmd, sendOpts{remote: "203.0.113.7"}).Body["source_ip"]; got != "203.0.113.7" {
				t.Errorf("source_ip = %v", got)
			}
			if got := sendAuth(t, f, cmd, sendOpts{pattern: "/classes/{class_id}/students"}).Body["path"]; got != "/classes/{class_id}/students" {
				t.Errorf("path = %v", got)
			}
			call := sendAuth(t, f, cmd, sendOpts{})
			if call.Body["client_auth"] != "Basic Y2xpZW50" {
				t.Errorf("client_auth = %v", call.Body["client_auth"])
			}
			// This service's credential travels in the header, not the body.
			if call.Header.Get("Authorization") == call.Body["client_auth"] ||
				call.Header.Get("Authorization") != "Basic cHJvdmlkZXItaWQ6cHJvdmlkZXItc2VjcmV0" {
				t.Errorf("Authorization = %q", call.Header.Get("Authorization"))
			}
			if call.Header.Get("x-epb-sdk") != "go/0.1.0" {
				t.Errorf("x-epb-sdk = %q", call.Header.Get("x-epb-sdk"))
			}
		})
	}
}

func TestTheTwoCommandsAgree(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	authn := sendAuth(t, f, authCommands[0], sendOpts{})
	authz := sendAuth(t, f, authCommands[1], sendOpts{})
	if authn.Path != "/api/authorize" || authz.Path != "/api/authorize" || authn.Method != "POST" || authz.Method != "POST" {
		t.Fatalf("%s %s / %s %s", authn.Method, authn.Path, authz.Method, authz.Path)
	}
	for _, key := range readByIntake {
		if authn.Body[key] != authz.Body[key] {
			t.Errorf("%s: %v vs %v", key, authn.Body[key], authz.Body[key])
		}
	}
	// Authorize also names the target hostname and the request id.
	if authz.Body["target_hostname"] != "students.test" || authz.Body["application"] != "students-api" {
		t.Errorf("authorize body = %v", authz.Body)
	}
	if !strings.Contains(authz.Body["uuid"].(string), "-") {
		t.Errorf("uuid = %v", authz.Body["uuid"])
	}
}

// A real request, over a socket, through the real middleware, into a stub
// that refuses a body without http_method the way intake does. What proves
// the names are the right ones is not a shared list (a shared list can be
// shared and wrong) but a stub that behaves like intake.
func TestAuthenticateOverHTTP(t *testing.T) {
	intake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = decodeJSONBody(r, &body)
		if _, ok := body["http_method"]; !ok || r.URL.Path != "/api/authorize" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"invalid_params"}`))
			return
		}
		if body["path"] != "/students/{student_id}" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"no grant"}`))
			return
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"data":[{"source_application_environment_id":"src"}]}`))
	}))
	defer intake.Close()
	clearEnv(t)
	Reset()
	t.Cleanup(Reset)
	must(t, Configure(WithBaseURL(intake.URL), WithLogBaseURL(intake.URL), WithClientID("id"), WithClientSecret("s")))

	mux := http.NewServeMux()
	mux.Handle("GET /students/{student_id}", Authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello " + SourceApplicationEnvironmentID(r.Context())))
	})))
	mux.HandleFunc("GET /students/{student_id}/pattern", func(w http.ResponseWriter, r *http.Request) {
		// Go 1.22 has no Request.Pattern; set it the portable way.
		r = WithRoutePattern(r, "/students/{student_id}")
		if _, err := Authenticate(r); err != nil {
			http.Error(w, err.Error(), err.(*UnauthorizedError).StatusCode)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	app := httptest.NewServer(mux)
	defer app.Close()

	for _, path := range []string{"/students/42/pattern"} {
		resp, err := http.Get(app.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
	if !supportsRequestPattern {
		t.Skip("Request.Pattern needs Go 1.23")
	}
	resp, err := http.Get(app.URL + "/students/42")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: the route pattern was not sent", resp.StatusCode)
	}
}

// The x-epb-sdk header goes on the wire spelled exactly as the other SDKs
// send it.
func TestSDKHeaderIsSentVerbatimOnTheWire(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	lines := make(chan []string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		var got []string
		for {
			line, err := reader.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
			got = append(got, strings.TrimRight(line, "\r\n"))
		}
		_, _ = conn.Write([]byte("HTTP/1.1 201 Created\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"))
		lines <- got
	}()
	clearEnv(t)
	Reset()
	t.Cleanup(Reset)
	must(t, Configure(WithBaseURL("http://"+ln.Addr().String()), WithClientID("id"), WithClientSecret("s")))
	if err := RegisterEndpoints(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got := <-lines
	found := false
	for _, l := range got {
		if l == "x-epb-sdk: go/0.1.0" {
			found = true
		}
	}
	if !found {
		t.Fatalf("header lines: %v", got)
	}
}
