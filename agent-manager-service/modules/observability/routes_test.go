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

package observability

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestAddresses: each address is the configuration's, else the public URL an
// admin saved, else the default.
func TestAddresses(t *testing.T) {
	saved := state{publicURL: "https://observability.example.com"}
	for name, tc := range map[string]struct {
		config map[string]string
		state  state
		want   AgentSetup
	}{
		"neither": {want: AgentSetup{OTLPEndpoint: defaultOTLPEndpoint, QueryURL: defaultQueryURL}},
		"saved":   {state: saved, want: AgentSetup{OTLPEndpoint: saved.publicURL, QueryURL: saved.publicURL}},
		"both": {
			config: map[string]string{"otlp-endpoint": "https://otel.example.com/", "query-url": "https://traces.example.com:8443/q/"}, state: saved,
			want: AgentSetup{OTLPEndpoint: "https://otel.example.com", QueryURL: "https://traces.example.com:8443/q"},
		},
		"one": {
			config: map[string]string{"query-url": "https://traces.example.com"}, state: saved,
			want: AgentSetup{OTLPEndpoint: saved.publicURL, QueryURL: "https://traces.example.com"},
		},
		"one is wrong": {
			config: map[string]string{"otlp-endpoint": "https://otel.example.com", "query-url": "traces.example.com"}, state: saved,
			want: AgentSetup{OTLPEndpoint: "https://otel.example.com", QueryURL: saved.publicURL},
		},
	} {
		var logs bytes.Buffer
		got := configuredAddresses(func(k string) string { return tc.config[k] }, slog.New(slog.NewTextHandler(&logs, nil)))
		tc.want.Status = statusNotSetUp
		if got.setup(tc.state) != tc.want {
			t.Errorf("%s = %+v; want %+v", name, got.setup(tc.state), tc.want)
		}
		if strings.Contains(logs.String(), envName("query-url")) != (name == "one is wrong") {
			t.Errorf("%s logged %q", name, logs.String())
		}
	}
}

func TestBaseURLRefusals(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"query-url", "traces.example.com"},
		{"query-url", "ftp://traces.example.com"},
		{"query-url", "https://user:s3cret@traces.example.com"},
		{"query-url", "https://traces.example.com/?token=s3cret"},
		{"query-url", "https://traces.example.com/#s3cret"},
		{"otlp-endpoint", "http://localhost:4318/v1/traces"},
	} {
		_, err := baseURL(func(string) string { return tc.value }, tc.key)
		if err == nil || !strings.Contains(err.Error(), envName(tc.key)) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s=%q: %v, want a refusal naming the setting and not the URL", tc.key, tc.value, err)
		}
	}
}
