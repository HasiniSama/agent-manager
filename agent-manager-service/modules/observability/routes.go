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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
)

// The data plane's addresses unless configured: the development stack's
// ports on the host.
var (
	defaultOTLPEndpoint = "http://localhost:4318"
	defaultQueryURL     = "http://localhost:9098"
)

// The keys of the two addresses.
const (
	otlpEndpointKey = "otlp-endpoint"
	queryURLKey     = "query-url"
)

// controlSettings are the keys the control part reads.
var controlSettings = []modkit.Setting{
	{Key: otlpEndpointKey, Default: defaultOTLPEndpoint, Description: "The OTLP/HTTP base URL agents send traces to, without /v1/traces: the OTel collector's, as the Set up agent drawer shows it (GET /m/observability/setup). An http(s) URL with no login, query or fragment. Set, it wins over the public URL saved in the console."},
	{Key: queryURLKey, Default: defaultQueryURL, Description: "amp-observer's URL as browsers and amctl reach it, where they read traces (GET /m/observability/setup). An http(s) URL with no login, query or fragment. Set, it wins over the public URL saved in the console."},
	{Key: "image", Description: "The amp-observability image, as the console's setup commands name it."},
	{Key: "setup-token-file", Description: "The file this keeps a short-lived token in, for an amp-observer on this machine to get its credential with; only the two of them may read it. Unset, amp-observer is given its credential (POST /m/observability/connection/credential)."},
}

// baseURL is the URL the setting key holds, with no trailing slash, or "". An
// error names the setting, never the URL.
func baseURL(config func(string) string, key string) (string, error) {
	u, err := checkBaseURL(config(key))
	if err != nil {
		return "", fmt.Errorf("observability: %s %w", envName(key), err)
	}
	return u, nil
}

// checkBaseURL is raw with no trailing slash; "" stays "". Its error follows
// the URL's name.
func checkBaseURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || len(raw) > maxURL {
		return "", errors.New("must be an http(s) URL with no login, query or fragment")
	}
	if !plainURL.MatchString(raw) {
		return "", errors.New("may hold only letters, digits and . - _ ~ / : [ ] %")
	}
	if strings.HasSuffix(u.Path, "/v1/traces") {
		return "", errors.New("must be the base URL, without /v1/traces")
	}
	return u.String(), nil
}

// plainURL is a URL that neither a shell nor an .env file acts on, as the
// console prints it inside commands.
var plainURL = regexp.MustCompile(`^[A-Za-z0-9._~/:%\[\]-]+$`)

// maxURL is the longest URL that can be saved, and maxBody the longest body
// of a request to the module's routes.
const (
	maxURL  = 1024
	maxBody = 4 << 10
)

// envName is a module setting's environment variable.
func envName(key string) string {
	return "MODULE_OBSERVABILITY_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key))
}

// AgentSetup is where agents send traces and where traces are read, and
// whether observability is set up and on.
type AgentSetup struct {
	OTLPEndpoint string `json:"otlpEndpoint"`
	QueryURL     string `json:"queryUrl"`
	Status       string `json:"status"`
}

// observabilityControlRoutes mounts the module's routes for signed-in users.
func observabilityControlRoutes(rt modkit.Runtime, c connection) {
	// Any signed-in user of the organization, as the Set up agent drawer needs.
	rt.Handle(http.MethodGet, "/setup", "", c.getSetup)
	// Users' tokens go to the address saved here, whichever their organization,
	// so an admin of one organization can't change it for the others.
	rt.Handle(http.MethodGet, "/connection", PermSetup, c.get, modkit.PlatformAdmin())
	rt.Handle(http.MethodPatch, "/connection", PermSetup, c.update, modkit.PlatformAdmin())
	rt.Handle(http.MethodPost, "/connection/credential", PermSetup, c.newCredential, modkit.PlatformAdmin(), modkit.AuditFailClosed())
}

// writeJSON writes v with status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes an error body with status.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": http.StatusText(status), "message": msg})
}
