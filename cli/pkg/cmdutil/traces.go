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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	amsvc "github.com/wso2/agent-manager/cli/pkg/clients/amsvc/gen"
	"github.com/wso2/agent-manager/cli/pkg/clients/observersvc"
	"github.com/wso2/agent-manager/cli/pkg/clierr"
)

// maxSetupResponse caps the module's setup response amctl reads.
const maxSetupResponse = 64 << 10

// traceTarget is where one agent's traces are read, and the IDs that name it there.
type traceTarget struct {
	QueryURL  string `json:"queryUrl"`
	ProjectID string `json:"projectId"`
	AgentID   string `json:"agentId"`
}

// traces is a client for amp-observer that reads one agent's traces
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
	return observersvc.NewClient(target.QueryURL,
		observersvc.WithHTTPClient(f.HTTPClient()),
		observersvc.WithAPIPrefix(""),
		observersvc.WithAgent(target.ProjectID, target.AgentID),
		observersvc.WithRequestEditor(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+token)
			return nil
		}),
	)
}

// traceTarget asks the server for an agent's target and saves it; while the
// server is down it gives the saved one.
func (f *Factory) traceTarget(ctx context.Context, project, agent string) (traceTarget, error) {
	file, key, err := f.savedTarget(project, agent)
	if err != nil {
		return traceTarget{}, err
	}
	target, err := f.findTraceTarget(ctx, project, agent)
	if err == nil {
		saveTarget(file, key, target)
		return target, nil
	}
	if saved, ok := readTargets(file)[key]; ok && serverDown(err) && isQueryURL(saved.QueryURL) {
		fmt.Fprintln(f.IOStreams.ErrOut, "The server is not reachable; using the trace URL and IDs it last gave.")
		return saved, nil
	}
	return traceTarget{}, err
}

// findTraceTarget asks the server for an agent's target.
func (f *Factory) findTraceTarget(ctx context.Context, project, agent string) (traceTarget, error) {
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
		return traceTarget{}, transportError(err)
	}
	if proj.JSON200 == nil {
		return traceTarget{}, ErrorFromServer(proj.HTTPResponse, FirstNonNil(proj.JSON404, proj.JSON500))
	}
	ag, err := client.GetAgentWithResponse(ctx, agent, &amsvc.GetAgentParams{Project: project})
	if err != nil {
		return traceTarget{}, transportError(err)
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

// queryURL asks the observability module for amp-observer's URL, which it has
// only while observability is set up and on.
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
		return "", transportError(fmt.Errorf("get the observability setup: %w", err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSetupResponse))
	if err != nil {
		return "", transportError(fmt.Errorf("get the observability setup: %w", err))
	}
	if resp.StatusCode != http.StatusOK {
		return "", setupError(resp.StatusCode, raw)
	}
	var setup struct {
		QueryURL string `json:"queryUrl"`
		Status   string `json:"status"`
	}
	err = json.Unmarshal(raw, &setup)
	switch setup.Status {
	case "not_set_up":
		return "", clierr.New(clierr.FeatureUnavailable, "observability isn't set up on this server")
	case "off":
		return "", clierr.New(clierr.FeatureUnavailable, "observability is turned off on this server")
	}
	if err != nil || !isQueryURL(setup.QueryURL) {
		return "", clierr.Newf(clierr.ServerInvalid,
			"the server named %q as amp-observer's URL; it must be an http(s) URL with no login, query or fragment", setup.QueryURL)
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

// unreachable is the error of a server that can't be reached.
type unreachable struct{ clierr.CLIError }

func (e unreachable) Unwrap() error { return e.CLIError }

// transportError is err as a CLIError, unreachable when no server answered, or
// not in time. A refused certificate or a cancelled command doesn't mean that.
func transportError(err error) error {
	cerr := clierr.Newf(clierr.Transport, "%v", err)
	var op *net.OpError
	dial := errors.As(err, &op) && op.Op == "dial"
	dropped := errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)
	var nerr net.Error
	timeout := errors.As(err, &nerr) && nerr.Timeout()
	if (dial || dropped || timeout) && !errors.Is(err, context.Canceled) {
		return unreachable{cerr}
	}
	return cerr
}

// serverDown reports whether err means the server, or the one behind a proxy,
// can't be reached.
func serverDown(err error) bool {
	var down unreachable
	if errors.As(err, &down) {
		return true
	}
	var cerr clierr.CLIError
	if !errors.As(err, &cerr) {
		return false
	}
	switch cerr.Status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// savedTarget is the file that holds saved targets, beside amctl's config, and
// an agent's key in it.
func (f *Factory) savedTarget(project, agent string) (file, key string, err error) {
	cfg, err := f.Config()
	if err != nil {
		return "", "", clierr.Newf(clierr.ConfigNotLoaded, "%v", err)
	}
	inst, err := cfg.Current()
	if err != nil {
		return "", "", clierr.New(clierr.NoInstance, err.Error())
	}
	return filepath.Join(filepath.Dir(cfg.Path), "traces.json"),
		strings.Join([]string{inst.URL, inst.CurrentOrg, project, agent}, " "), nil
}

// readTargets reads the saved targets; an unreadable file holds none.
func readTargets(file string) map[string]traceTarget {
	var targets map[string]traceTarget
	raw, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(raw, &targets) != nil || targets == nil {
		return map[string]traceTarget{}
	}
	return targets
}

// saveTarget saves an agent's target if it changed. A failure only costs reads
// while the server is down.
func saveTarget(file, key string, target traceTarget) {
	targets := readTargets(file)
	if targets[key] == target {
		return
	}
	targets[key] = target
	raw, err := json.MarshalIndent(targets, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(file, raw, 0o600)
}
