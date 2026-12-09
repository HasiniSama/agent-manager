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
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/wso2/agent-manager/cli/pkg/clients/observersvc"
	"github.com/wso2/agent-manager/cli/pkg/clierr"
)

// maxTargetResponse caps the module's target response amctl reads.
const maxTargetResponse = 64 << 10

// traceTarget is where one agent's traces are read, and the IDs that name it there.
type traceTarget struct {
	QueryURL  string `json:"queryUrl"`
	ProjectID string `json:"projectId"`
	AgentID   string `json:"agentId"`
}

// traces is a client for observability-query that reads one agent's traces
// with the signed-in user's token.
func (f *Factory) traces(ctx context.Context, project, agent string) (*observersvc.Client, error) {
	token, err := f.Token(ctx)
	if err != nil {
		return nil, err
	}
	target, err := f.traceTarget(ctx, project, agent)
	if err != nil {
		return nil, err
	}
	// It follows no redirect, so the token goes only to the query URL.
	hc := *f.HTTPClient()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return observersvc.NewClient(target.QueryURL,
		observersvc.WithHTTPClient(&hc),
		observersvc.WithAPIPrefix(""),
		observersvc.WithAgent(target.ProjectID, target.AgentID),
		observersvc.WithRequestEditor(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+token)
			return nil
		}),
	)
}

// traceTarget asks the observability module where an agent's traces are read, and their IDs.
func (f *Factory) traceTarget(ctx context.Context, project, agent string) (traceTarget, error) {
	if err := ValidatePathParam("project", project); err != nil {
		return traceTarget{}, err
	}
	if err := ValidatePathParam("agent name", agent); err != nil {
		return traceTarget{}, err
	}
	base, edit, err := f.apiBase(ctx, ModuleBase("observability"))
	if err != nil {
		return traceTarget{}, err
	}
	q := url.Values{"project": {project}, "agent": {agent}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/target?"+q.Encode(), nil)
	if err != nil {
		return traceTarget{}, clierr.Newf(clierr.Internal, "build the trace target request: %v", err)
	}
	if err := edit(ctx, req); err != nil {
		return traceTarget{}, err
	}
	resp, err := f.HTTPClient().Do(req)
	if err != nil {
		return traceTarget{}, clierr.Newf(clierr.Transport, "find the agent's traces: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTargetResponse))
	if err != nil {
		return traceTarget{}, clierr.Newf(clierr.Transport, "find the agent's traces: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		return traceTarget{}, targetError(resp.StatusCode, raw)
	}
	var target traceTarget
	if err := json.Unmarshal(raw, &target); err != nil || !isQueryURL(target.QueryURL) {
		return traceTarget{}, clierr.Newf(clierr.ServerInvalid,
			"the server named %q as observability-query's URL; it must be an http(s) URL with no login, query or fragment", target.QueryURL)
	}
	if !httpsOrThisMachine(target.QueryURL) {
		return traceTarget{}, clierr.Newf(clierr.ServerInvalid,
			"the server named %q as observability-query's URL; it must be https unless it is on this machine, so your token was not sent to it", target.QueryURL)
	}
	if target.ProjectID == "" || target.AgentID == "" {
		return traceTarget{}, clierr.New(clierr.ServerInvalid, "the server gave no project or agent ID")
	}
	return target, nil
}

// targetError explains a refused target request. A 404 without the module's
// error field is the server's own: the observability module is not enabled.
func targetError(status int, body []byte) clierr.CLIError {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	code, msg := clierr.ServerError, e.Message
	switch {
	case status == http.StatusBadRequest:
		code = clierr.Validation
	case status == http.StatusUnauthorized:
		code = clierr.Unauthorized
	case status == http.StatusForbidden:
		code = clierr.Forbidden
	case status == http.StatusNotFound && e.Error != "":
		code = clierr.NotFound
	case status == http.StatusNotFound:
		code, msg = clierr.FeatureUnavailable, "the observability module is not enabled on this server"
	}
	if msg == "" {
		msg = fmt.Sprintf("the observability module returned %d", status)
	}
	return clierr.CLIError{Status: status, Code: code, Message: msg, AdditionalData: map[string]any{}}
}

// isQueryURL reports whether raw is an http(s) URL with a host and no login,
// query or fragment.
func isQueryURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// httpsOrThisMachine reports whether raw is https, or its host is localhost,
// a .localhost name or a loopback IP.
func httpsOrThisMachine(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "https" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
