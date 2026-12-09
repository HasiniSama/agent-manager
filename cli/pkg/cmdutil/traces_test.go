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
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wso2/agent-manager/cli/pkg/clients/observersvc"
	"github.com/wso2/agent-manager/cli/pkg/clierr"
	"github.com/wso2/agent-manager/cli/pkg/config"
	"github.com/wso2/agent-manager/cli/pkg/iostreams"
)

const (
	testProjectID = "11111111-1111-1111-1111-111111111111"
	testAgentID   = "22222222-2222-2222-2222-222222222222"
)

// answer is a status and body that replace a fake server's own; status 0 drops
// the connection.
type answer struct {
	status int
	body   string
}

// traceServers are a fake amp, which names the query URL and the IDs, and a
// fake amp-observer.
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
			if a.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(a.status)
			_, _ = w.Write([]byte(a.body))
			return
		}
		switch r.URL.Path {
		case "/m/observability/setup":
			_, _ = fmt.Fprintf(w, `{"otlpEndpoint":"http://localhost:4318","queryUrl":%q}`, s.query.URL)
		case "/api/v1/projects/triage":
			_, _ = fmt.Fprintf(w, `{"metadata":{"name":"triage","uid":%q}}`, testProjectID)
		case "/api/v1/agents/bot":
			_, _ = fmt.Fprintf(w, `{"metadata":{"name":"bot","uid":%q}}`, testAgentID)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"NOT_FOUND","message":"not found"}`))
		}
	}))
	t.Cleanup(s.amp.Close)
	return s
}

// traceFactory is a Factory signed in to amp, with its config in dir.
func traceFactory(t *testing.T, amp string) (f *Factory, dir string) {
	t.Helper()
	dir = t.TempDir()
	cfg := &config.Config{
		Path:            filepath.Join(dir, "config.yaml"),
		CurrentInstance: "work",
		Instances: map[string]config.Instance{"work": {
			URL: amp, CurrentOrg: "acme", Auth: config.AuthConfig{AccessToken: "sign-in-token"},
		}},
	}
	ios, _, _, _ := iostreams.Test()
	return NewFactory(cfg, ios), dir
}

func TestTracesReadsWithTheUserToken(t *testing.T) {
	s := newTraceServers(t)
	f, dir := traceFactory(t, s.amp.URL)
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
		t.Errorf("amp-observer got %v, want the project and agent IDs", s.queries)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "traces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "sign-in-token") {
		t.Errorf("the saved file holds the token: %s", saved)
	}
}

func TestTracesWhileTheServerIsDown(t *testing.T) {
	ctx := context.Background()
	for name, stop := range map[string]func(*traceServers){
		"unreachable": func(s *traceServers) { s.amp.Close() },
		"dropped": func(s *traceServers) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.answers["/api/v1/agents/bot"] = answer{}
		},
		"bad gateway": func(s *traceServers) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.answers["/m/observability/setup"] = answer{http.StatusBadGateway, "<html>"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTraceServers(t)
			f, _ := traceFactory(t, s.amp.URL)
			if _, err := f.Traces(ctx, "triage", "bot"); err != nil {
				t.Fatal(err)
			}
			stop(s)
			client, err := f.Traces(ctx, "triage", "bot")
			if err != nil {
				t.Fatalf("an agent read before: %v", err)
			}
			if _, err := client.GetSpanDetail(ctx, "t", "s"); err != nil {
				t.Fatal(err)
			}
			if q := s.queries[len(s.queries)-1]; q.Get("projectId") != testProjectID || q.Get("agentId") != testAgentID {
				t.Errorf("amp-observer got %v, want the saved IDs", q)
			}
			if _, err := f.Traces(ctx, "triage", "another"); err == nil {
				t.Error("an agent never read before worked while the server is down")
			}
		})
	}
}

// A server that takes the connection but never answers is down too.
func TestTracesWhileTheServerHangs(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	for scheme, client := range map[string]*http.Client{
		"http":  {Timeout: 100 * time.Millisecond},
		"https": {Transport: &http.Transport{TLSHandshakeTimeout: 100 * time.Millisecond}},
	} {
		t.Run(scheme, func(t *testing.T) {
			f, _ := traceFactory(t, scheme+"://"+silent.Addr().String())
			f.HTTPClient = func() *http.Client { return client }
			if _, err := f.Traces(context.Background(), "triage", "bot"); !strings.Contains(strings.ToLower(fmt.Sprint(err)), "timeout") {
				t.Fatalf("an agent never read before: err = %v, want a timeout", err)
			}
			file, key, err := f.savedTarget("triage", "bot")
			if err != nil {
				t.Fatal(err)
			}
			saveTarget(file, key, traceTarget{QueryURL: "http://localhost:9098", ProjectID: testProjectID, AgentID: testAgentID})
			if _, err := f.Traces(context.Background(), "triage", "bot"); err != nil {
				t.Errorf("an agent read before: %v", err)
			}
		})
	}
}

// What the server answers wins over what was saved.
func TestTracesUsesNothingSavedWhileTheServerAnswers(t *testing.T) {
	ctx := context.Background()
	s := newTraceServers(t)
	f, _ := traceFactory(t, s.amp.URL)
	if _, err := f.Traces(ctx, "triage", "bot"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		s.mu.Lock()
		s.answers["/api/v1/agents/bot"] = answer{status, `{"code":"NO","message":"no"}`}
		s.mu.Unlock()
		if _, err := f.Traces(ctx, "triage", "bot"); err == nil {
			t.Errorf("%d: the saved IDs were used", status)
		}
	}
}

// A certificate amctl refuses, or a cancelled command, doesn't mean the server
// is down, so the token goes nowhere.
func TestTracesUsesNothingSavedWithoutTrust(t *testing.T) {
	s := newTraceServers(t)
	f, _ := traceFactory(t, s.amp.URL)
	if _, err := f.Traces(context.Background(), "triage", "bot"); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Traces(cancelled, "triage", "bot"); !strings.Contains(fmt.Sprint(err), "canceled") {
		t.Errorf("a cancelled command: err = %v", err)
	}

	untrusted := httptest.NewUnstartedServer(s.amp.Config.Handler)
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	t.Cleanup(untrusted.Close)
	f, _ = traceFactory(t, untrusted.URL)
	file, key, err := f.savedTarget("triage", "bot")
	if err != nil {
		t.Fatal(err)
	}
	saveTarget(file, key, traceTarget{QueryURL: s.query.URL, ProjectID: testProjectID, AgentID: testAgentID})
	if _, err := f.Traces(context.Background(), "triage", "bot"); !strings.Contains(fmt.Sprint(err), "certificate") {
		t.Errorf("an untrusted certificate: err = %v", err)
	}
}

func TestTracesExplainsARefusal(t *testing.T) {
	const setup, project, agent = "/m/observability/setup", "/api/v1/projects/triage", "/api/v1/agents/bot"
	for name, tc := range map[string]struct {
		path    string
		answer  answer
		code    string
		message string
	}{
		"module not enabled":  {setup, answer{http.StatusNotFound, `{"message":"Not found"}`}, clierr.FeatureUnavailable, "the observability module is not enabled on this server"},
		"signed out":          {setup, answer{http.StatusUnauthorized, `{"message":"sign in"}`}, clierr.Unauthorized, "sign in"},
		"a bodiless failure":  {setup, answer{http.StatusInternalServerError, ""}, clierr.ServerError, "the observability module returned 500"},
		"no URL":              {setup, answer{http.StatusOK, `{}`}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a non-http URL":      {setup, answer{http.StatusOK, `{"queryUrl":"file:///etc/passwd"}`}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a URL with a login":  {setup, answer{http.StatusOK, `{"queryUrl":"http://user:pw@localhost:9098"}`}, clierr.ServerInvalid, "must be an http(s) URL"},
		"a URL with a query":  {setup, answer{http.StatusOK, `{"queryUrl":"http://localhost:9098?x=1"}`}, clierr.ServerInvalid, "must be an http(s) URL"},
		"unknown project":     {project, answer{http.StatusNotFound, `{"code":"PROJECT_NOT_FOUND","message":"project not found"}`}, "PROJECT_NOT_FOUND", "project not found"},
		"unknown agent":       {agent, answer{http.StatusNotFound, `{"code":"AGENT_NOT_FOUND","message":"agent not found"}`}, "AGENT_NOT_FOUND", "agent not found"},
		"an agent with no ID": {agent, answer{http.StatusOK, `{"metadata":{"name":"bot"}}`}, clierr.ServerInvalid, "no uid"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTraceServers(t)
			s.answers[tc.path] = tc.answer
			f, _ := traceFactory(t, s.amp.URL)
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

// The token goes to amp-observer only while observability is set up and on, or
// the server doesn't say.
func TestTracesFollowsTheStatus(t *testing.T) {
	ctx := context.Background()
	for status, want := range map[string]string{
		"": "", "on": "", "not_set_up": "observability isn't set up on this server", "off": "observability is turned off on this server",
	} {
		t.Run(status, func(t *testing.T) {
			s := newTraceServers(t)
			s.answers["/m/observability/setup"] = answer{http.StatusOK, fmt.Sprintf(`{"queryUrl":%q,"status":%q}`, s.query.URL, status)}
			f, _ := traceFactory(t, s.amp.URL)
			client, err := f.Traces(ctx, "triage", "bot")
			if err == nil {
				_, err = client.ListTraces(ctx, &observersvc.ListTracesParams{})
			}
			var cerr clierr.CLIError
			errors.As(err, &cerr)
			if (err == nil) != (want == "") || cerr.Message != want || (want != "" && cerr.Code != clierr.FeatureUnavailable) {
				t.Errorf("err = %v, want %q", err, want)
			}
			if sent := len(s.queryAuth) > 0; sent != (want == "") {
				t.Errorf("sent amp-observer the token: %v", sent)
			}
		})
	}
}

func TestTracesRefusesNamesThatArePaths(t *testing.T) {
	s := newTraceServers(t)
	f, _ := traceFactory(t, s.amp.URL)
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
	f, _ := traceFactory(t, s.amp.URL)
	client, err := f.Traces(context.Background(), "triage", "bot")
	if err != nil {
		t.Fatal(err)
	}
	s.query.Close()
	_, err = client.ListTraces(context.Background(), &observersvc.ListTracesParams{})
	if got := TracesErrorFromResponse(err); got.Code != clierr.Transport || !strings.Contains(got.Message, "amp-observer is not reachable") {
		t.Errorf("unreachable: %s %q", got.Code, got.Message)
	}
	got := TracesErrorFromResponse(&observersvc.HTTPError{StatusCode: http.StatusForbidden})
	if got.Code != clierr.Forbidden || got.Message != "amp-observer returned 403" {
		t.Errorf("403 without a body: %s %q", got.Code, got.Message)
	}
	got = TracesErrorFromResponse(&observersvc.HTTPError{StatusCode: http.StatusForbidden, Body: &observersvc.ErrorResponse{Message: "the permission to read traces is required"}})
	if got.Message != "the permission to read traces is required" {
		t.Errorf("403 with a body: %q", got.Message)
	}
}
