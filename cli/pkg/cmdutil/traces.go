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

	amsvc "github.com/wso2/agent-manager/cli/pkg/clients/amsvc/gen"
	"github.com/wso2/agent-manager/cli/pkg/clients/observersvc"
	"github.com/wso2/agent-manager/cli/pkg/clierr"
)

// maxSetupResponse caps the module's setup response amctl reads.
const maxSetupResponse = 64 << 10

// traceTarget is where one agent's traces are read, and the IDs that name it there.
type traceTarget struct {
	QueryURL, ProjectID, AgentID string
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

// traceTarget asks the server for an agent's target.
func (f *Factory) traceTarget(ctx context.Context, project, agent string) (traceTarget, error) {
	if err := ValidatePathParam("project", project); err != nil {
		return traceTarget{}, err
	}
	if err := ValidatePathParam("agent name", agent); err != nil {
		return traceTarget{}, err
	}
	queryURL, err := f.queryURL(ctx)
	if err != nil {
		return traceTarget{}, err
	}
	client, err := f.AgentManager(ctx)
	if err != nil {
		return traceTarget{}, err
	}
	proj, err := client.GetProjectWithResponse(ctx, project)
	if err != nil {
		return traceTarget{}, clierr.Newf(clierr.Transport, "%v", err)
	}
	if proj.JSON200 == nil {
		return traceTarget{}, ErrorFromServer(proj.HTTPResponse, FirstNonNil(proj.JSON404, proj.JSON500))
	}
	ag, err := client.GetAgentWithResponse(ctx, agent, &amsvc.GetAgentParams{Project: project})
	if err != nil {
		return traceTarget{}, clierr.Newf(clierr.Transport, "%v", err)
	}
	if ag.JSON200 == nil {
		return traceTarget{}, ErrorFromServer(ag.HTTPResponse, FirstNonNil(ag.JSON404, ag.JSON500))
	}
	projectID, agentID := proj.JSON200.Metadata.Uid, ag.JSON200.Metadata.Uid
	if projectID == nil || agentID == nil {
		return traceTarget{}, clierr.New(clierr.ServerInvalid, "the server's project or agent has no uid")
	}
	return traceTarget{QueryURL: queryURL, ProjectID: projectID.String(), AgentID: agentID.String()}, nil
}

// queryURL asks the observability module for observability-query's URL.
func (f *Factory) queryURL(ctx context.Context) (string, error) {
	base, edit, err := f.apiBase(ctx, ModuleBase("observability"))
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/setup", nil)
	if err != nil {
		return "", clierr.Newf(clierr.Internal, "build the observability setup request: %v", err)
	}
	if err := edit(ctx, req); err != nil {
		return "", err
	}
	resp, err := f.HTTPClient().Do(req)
	if err != nil {
		return "", clierr.Newf(clierr.Transport, "get the observability setup: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSetupResponse))
	if err != nil {
		return "", clierr.Newf(clierr.Transport, "get the observability setup: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", setupError(resp.StatusCode, raw)
	}
	var setup struct {
		QueryURL string `json:"queryUrl"`
	}
	if err := json.Unmarshal(raw, &setup); err != nil || !isQueryURL(setup.QueryURL) {
		return "", clierr.Newf(clierr.ServerInvalid,
			"the server named %q as observability-query's URL; it must be an http(s) URL with no login, query or fragment", setup.QueryURL)
	}
	if !httpsOrThisMachine(setup.QueryURL) {
		return "", clierr.Newf(clierr.ServerInvalid,
			"the server named %q as observability-query's URL; it must be https unless it is on this machine, so your token was not sent to it", setup.QueryURL)
	}
	return setup.QueryURL, nil
}

// setupError explains a refused setup request. A 404 means the observability
// module is not enabled.
func setupError(status int, body []byte) clierr.CLIError {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	code, msg := clierr.ServerError, e.Message
	switch status {
	case http.StatusUnauthorized:
		code = clierr.Unauthorized
	case http.StatusForbidden:
		code = clierr.Forbidden
	case http.StatusNotFound:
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
