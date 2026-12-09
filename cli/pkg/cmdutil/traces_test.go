// Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
//
// Choreo Labs LLC licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package cmdutil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/agent-manager/cli/pkg/clients/observersvc"
	"github.com/wso2/agent-manager/cli/pkg/clierr"
	"github.com/wso2/agent-manager/cli/pkg/config"
	"github.com/wso2/agent-manager/cli/pkg/iostreams"
)

const (
	testProjectID = "11111111-1111-1111-1111-111111111111"
	testAgentID   = "22222222-2222-2222-2222-222222222222"
)

// answer is a status and body that replace a fake server's own.
type answer struct {
	status int
	body   string
}

// traceServers are a fake amp, which names the query URL and the IDs, and a
// fake observability-query.
type traceServers struct {
	amp, query *httptest.Server

	mu sync.Mutex
	// answers replace amp's own, by path.
	answers   map[string]answer
	ampAuth   []string
	queryAuth []string
	queries   []url.Values
}

func newTraceServers(t *testing.T) *traceServers {
	t.Helper()
	s := &traceServers{answers: map[string]answer{}}
	s.query = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.queryAuth = append(s.queryAuth, r.Header.Get("Authorization"))
		s.queries = append(s.queries, r.URL.Query())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"traces":[]}`))
	}))
	t.Cleanup(s.query.Close)
	s.amp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.ampAuth = append(s.ampAuth, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if a, ok := s.answers[r.URL.Path]; ok {
			w.WriteHeader(a.status)
			_, _ = w.Write([]byte(a.body))
			return
		}
		q := r.URL.Query()
		if r.URL.Path == "/m/observability/target" && q.Get("project") == "triage" && q.Get("agent") == "bot" {
			_, _ = w.Write([]byte(targetBody(s.query.URL)))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Not Found","message":"agent not found"}`))
	}))
	t.Cleanup(s.amp.Close)
	return s
}

// targetBody is the module's answer for the agent, with queryURL.
func targetBody(queryURL string) string {
	return fmt.Sprintf(`{"queryUrl":%q,"projectId":%q,"agentId":%q}`, queryURL, testProjectID, testAgentID)
}

// traceFactory is a Factory signed in to amp.
func traceFactory(t *testing.T, amp string) *Factory {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Path:            filepath.Join(dir, "config.yaml"),
		CurrentInstance: "work",
		Instances: map[string]config.Instance{"work": {
			URL: amp, CurrentOrg: "acme", Auth: config.AuthConfig{AccessToken: "sign-in-token"},
		}},
	}
	ios, _, _, _ := iostreams.Test()
	return NewFactory(cfg, ios)
}

func TestTracesReadsWithTheUserToken(t *testing.T) {
	s := newTraceServers(t)
	f := traceFactory(t, s.amp.URL)
	ctx := context.Background()
	client, err := f.Traces(ctx, "triage", "bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListTraces(ctx, &observersvc.ListTracesParams{}); err != nil {
		t.Fatal(err)
	}
	for _, auth := range append(s.ampAuth, s.queryAuth...) {
		if auth != "Bearer sign-in-token" {
			t.Errorf("Authorization = %q, want the sign-in token", auth)
		}
	}
	if len(s.queries) != 1 || s.queries[0].Get("projectId") != testProjectID || s.queries[0].Get("agentId") != testAgentID {
		t.Errorf("observability-query got %v, want the project and agent IDs", s.queries)
	}
}

func TestTracesExplainsARefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  answer
		code    string
		message string
	}{
		"module not enabled": {answer{http.StatusNotFound, `{"message":"Not found"}`}, clierr.FeatureUnavailable, "the observability module is not enabled on this server"},
		"a refused name":     {answer{http.StatusBadRequest, `{"error":"Bad Request","message":"project and agent names are required"}`}, clierr.Validation, "names are required"},
		"signed out":         {answer{http.StatusUnauthorized, `{"message":"sign in"}`}, clierr.Unauthorized, "sign in"},
		"no trace:read":      {answer{http.StatusForbidden, `{"message":"insufficient permissions"}`}, clierr.Forbidden, "insufficient permissions"},
		"a bodiless failure": {answer{http.StatusInternalServerError, ""}, clierr.ServerError, "the observability module returned 500"},
		"no URL":             {answer{http.StatusOK, `{}`}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a non-http URL":     {answer{http.StatusOK, targetBody("file:///etc/passwd")}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a URL with a login": {answer{http.StatusOK, targetBody("http://user:pw@localhost:9098")}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a URL with a query": {answer{http.StatusOK, targetBody("http://localhost:9098?x=1")}, clierr.ServerInvalid, "must be an http(s) URL"},
		"unknown project":    {answer{http.StatusNotFound, `{"error":"Not Found","message":"project not found"}`}, clierr.NotFound, "project not found"},
		"unknown agent":      {answer{http.StatusNotFound, `{"error":"Not Found","message":"agent not found"}`}, clierr.NotFound, "agent not found"},
		"no IDs":             {answer{http.StatusOK, `{"queryUrl":"http://localhost:9098"}`}, clierr.ServerInvalid, "no project or agent ID"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTraceServers(t)
			s.answers["/m/observability/target"] = tc.answer
			f := traceFactory(t, s.amp.URL)
			_, err := f.Traces(context.Background(), "triage", "bot")
			var cerr clierr.CLIError
			if !errors.As(err, &cerr) {
				t.Fatalf("err = %v, want a CLIError", err)
			}
			if cerr.Code != tc.code || !strings.Contains(cerr.Message, tc.message) {
				t.Errorf("err = %s %q, want %s %q", cerr.Code, cerr.Message, tc.code, tc.message)
			}
		})
	}
}

func TestTracesKeepsTheTokenFromAPlainHTTPRemoteQueryURL(t *testing.T) {
	for name, queryURL := range map[string]string{
		"a remote host": "http://traces.example.com:9098",
		"a private IP":  "http://10.0.0.5:9098",
		"a look-alike":  "http://localhost.example.com:9098",
	} {
		t.Run(name, func(t *testing.T) {
			s := newTraceServers(t)
			s.answers["/m/observability/target"] = answer{http.StatusOK, targetBody(queryURL)}
			f := traceFactory(t, s.amp.URL)
			// Anything sent to the named URL lands on the fake observability-query.
			transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr != s.amp.Listener.Addr().String() {
					addr = s.query.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}
			t.Cleanup(transport.CloseIdleConnections)
			f.HTTPClient = func() *http.Client { return &http.Client{Transport: transport} }

			ctx := context.Background()
			client, err := f.Traces(ctx, "triage", "bot")
			if err == nil {
				_, _ = client.ListTraces(ctx, &observersvc.ListTracesParams{})
			}
			var cerr clierr.CLIError
			if !errors.As(err, &cerr) || cerr.Code != clierr.ServerInvalid || !strings.Contains(cerr.Message, "token was not sent") {
				t.Errorf("err = %v, want a refusal saying the token was not sent", err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.queryAuth) != 0 {
				t.Errorf("the query URL got %d requests, with Authorization %q; want none", len(s.queryAuth), s.queryAuth)
			}
		})
	}
}

func TestTracesFollowsNoRedirect(t *testing.T) {
	var mu sync.Mutex
	var elsewhereAuth []string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		elsewhereAuth = append(elsewhereAuth, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"traces":[]}`))
	}))
	t.Cleanup(elsewhere.Close)
	// An https observability-query that redirects to plain http on the same host.
	query := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	t.Cleanup(query.Close)
	s := newTraceServers(t)
	s.answers["/m/observability/target"] = answer{http.StatusOK, targetBody(query.URL)}
	f := traceFactory(t, s.amp.URL)
	f.HTTPClient = query.Client

	ctx := context.Background()
	client, err := f.Traces(ctx, "triage", "bot")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ListTraces(ctx, &observersvc.ListTracesParams{})
	mu.Lock()
	if len(elsewhereAuth) != 0 {
		t.Errorf("the redirect's target got %d requests, with Authorization %q; want none", len(elsewhereAuth), elsewhereAuth)
	}
	mu.Unlock()
	if err == nil {
		t.Fatal("the redirect was followed; want the 302 as an error")
	}
	if got := TracesErrorFromResponse(err); got.Message != "observability-query returned 302" {
		t.Errorf("err = %s %q, want observability-query's 302", got.Code, got.Message)
	}
	if f.HTTPClient().CheckRedirect != nil {
		t.Error("the shared client's redirect policy changed")
	}
}

func TestHTTPSOrThisMachine(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://traces.example.com":        true,
		"http://localhost:9098":             true,
		"http://LOCALHOST:9098":             true,
		"http://traces.localhost:9098":      true,
		"http://127.0.0.1:9098":             true,
		"http://127.8.9.10":                 true,
		"http://[::1]:9098":                 true,
		"http://traces.example.com":         false,
		"http://10.0.0.5:9098":              false,
		"http://192.168.1.20:9098":          false,
		"http://0.0.0.0:9098":               false,
		"http://[2001:db8::1]:9098":         false,
		"http://localhost.example.com:9098": false,
		"http://notlocalhost:9098":          false,
		"http://:9098":                      false,
		"http://[::1":                       false,
	} {
		if got := httpsOrThisMachine(raw); got != want {
			t.Errorf("httpsOrThisMachine(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestTracesRefusesNamesThatArePaths(t *testing.T) {
	s := newTraceServers(t)
	f := traceFactory(t, s.amp.URL)
	for _, names := range [][2]string{{"", "bot"}, {"../x", "bot"}, {"triage", ""}, {"triage", "bot/../x"}} {
		if _, err := f.Traces(context.Background(), names[0], names[1]); err == nil {
			t.Errorf("project %q, agent %q: accepted", names[0], names[1])
		}
	}
	if len(s.ampAuth) != 0 {
		t.Errorf("the server got %d requests, want none", len(s.ampAuth))
	}
}

func TestTracesErrorFromResponse(t *testing.T) {
	s := newTraceServers(t)
	f := traceFactory(t, s.amp.URL)
	client, err := f.Traces(context.Background(), "triage", "bot")
	if err != nil {
		t.Fatal(err)
	}
	s.query.Close()
	_, err = client.ListTraces(context.Background(), &observersvc.ListTracesParams{})
	if got := TracesErrorFromResponse(err); got.Code != clierr.Transport || !strings.Contains(got.Message, "observability-query is not reachable") {
		t.Errorf("unreachable: %s %q", got.Code, got.Message)
	}
	got := TracesErrorFromResponse(&observersvc.HTTPError{StatusCode: http.StatusForbidden})
	if got.Code != clierr.Forbidden || got.Message != "observability-query returned 403" {
		t.Errorf("403 without a body: %s %q", got.Code, got.Message)
	}
	got = TracesErrorFromResponse(&observersvc.HTTPError{StatusCode: http.StatusForbidden, Body: &observersvc.ErrorResponse{Message: "the permission to read traces is required"}})
	if got.Message != "the permission to read traces is required" {
		t.Errorf("403 with a body: %q", got.Message)
	}
}
