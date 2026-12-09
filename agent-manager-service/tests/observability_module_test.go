//go:build integration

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

package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/api"
	"github.com/wso2/agent-manager/agent-manager-service/app"
	"github.com/wso2/agent-manager/agent-manager-service/audit"
	"github.com/wso2/agent-manager/agent-manager-service/config"
	"github.com/wso2/agent-manager/agent-manager-service/coreext"
	"github.com/wso2/agent-manager/agent-manager-service/db"
	"github.com/wso2/agent-manager/agent-manager-service/db/dbtest"
	"github.com/wso2/agent-manager/agent-manager-service/fileauth"
	"github.com/wso2/agent-manager/agent-manager-service/internal/modhost"
	"github.com/wso2/agent-manager/agent-manager-service/middleware/jwtassertion"
	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/query"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/store"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/store/memory"
	"github.com/wso2/agent-manager/agent-manager-service/rbac"
	"github.com/wso2/agent-manager/agent-manager-service/repositories"
	"github.com/wso2/agent-manager/agent-manager-service/services"
	"github.com/wso2/agent-manager/agent-manager-service/wiring"
)

const tracesReadScope = obsproto.UserTracesScope

// setupScope is the scope of the permission to set up observability.
var setupScope = rbac.Permission(observability.SetupUpdate).Scope()

// obsOrg is an organization signed in with the module's permission to read
// traces (full), to set observability up too (admin) and without either
// (limited), with the project and agent withAgents gives it.
type obsOrg struct {
	id, handle           string
	projectID, agentID   string
	full, admin, limited http.Handler
}

// obsWorld is the observability module on the integration database, not yet
// installed, with two organizations.
type obsWorld struct {
	host     *modhost.Host
	db       *gorm.DB
	a, b     obsOrg
	internal http.Handler
	signer   services.WorkloadTokenSigner
}

func newObsWorld(t *testing.T) obsWorld {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	database := db.DB(context.Background())
	mods := []modkit.Module{observability.New()}
	host := modhost.NewWith(database, config.GetConfig().Database.Driver, slog.New(slog.DiscardHandler), mods)
	host.PollInterval = 50 * time.Millisecond
	host.EventRetryBase = 200 * time.Millisecond
	_, err := modhost.NewWith(dbtest.AdminDB(t), config.GetConfig().Database.Driver, slog.New(slog.DiscardHandler), mods).Migrate(ctx)
	require.NoError(t, err)

	params := func(auth jwtassertion.Middleware) *wiring.AppParams {
		p, err := wiring.InitializeTestAppParamsWithClientMocks(config.GetConfig(), database, auth,
			wiring.TestClients{PlatformRepository: repositories.NewPlatformRepo(database)})
		require.NoError(t, err)
		return p
	}
	newOrg := func() obsOrg {
		id := uuid.Must(uuid.NewV7()).String()
		o := obsOrg{id: id, handle: "obs-" + id[len(id)-8:]}
		o.full = api.MakeHTTPHandlerWithModules(params(moduleAuth(o.id, o.handle, tracesReadScope)), nil, nil, host)
		o.admin = api.MakeHTTPHandlerWithModules(params(moduleAuth(o.id, o.handle, tracesReadScope, setupScope)), nil, nil, host)
		o.limited = api.MakeHTTPHandlerWithModules(params(moduleAuth(o.id, o.handle)), nil, nil, host)
		return o
	}
	w := obsWorld{host: host, db: database, a: newOrg(), b: newOrg()}
	full := params(moduleAuth(w.a.id, w.a.handle, tracesReadScope))
	w.internal = api.MakeInternalHTTPHandlerWithModules(full, host)
	w.signer = full.AgentTokenManagerService.(services.WorkloadTokenSigner)
	stop, err := app.StartModules(ctx, host, database, full)
	require.NoError(t, err)
	t.Cleanup(func() {
		stop()
		cancel()
		coreext.Set(nil)
		rbac.SetCurrent(rbac.NewRegistry())
		// Purged, so the next test finds no queued deletes, reports or
		// live credentials of this one.
		_ = host.Uninstall(audit.WithRecorder(context.Background(), audit.NewNoopRecorder()), observability.Name, true)
	})
	return w
}

// The project and agent both organizations hold, by the same names.
const obsProject, obsAgent = "obsproj", "obsagent"

// withAgents gives both organizations the project and agent, and records
// their IDs.
func (w *obsWorld) withAgents(t *testing.T) {
	t.Helper()
	for _, o := range []*obsOrg{&w.a, &w.b} {
		code, body := w.call(t, o.full, http.MethodPost, "/api/v1/projects", projectDocument(obsProject, obsProject, nil))
		require.Equal(t, http.StatusAccepted, code, string(body))
		code, body = w.call(t, o.full, http.MethodPost, "/api/v1/agents", map[string]any{
			"apiVersion": "ai-control-plane.choreolabs.com/v1", "kind": "Agent",
			"metadata": map[string]any{"name": obsAgent, "annotations": map[string]any{"ai-control-plane.choreolabs.com/project-id": obsProject}},
			"spec": map[string]any{
				"displayName":  obsAgent,
				"provisioning": map[string]any{"type": "external"},
				"agentType":    map[string]any{"type": "external-agent-api"},
			},
		})
		require.Equal(t, http.StatusAccepted, code, string(body))
		o.projectID, o.agentID = resolveIDs(t, w.db, o.id, obsProject, obsAgent)
	}
}

// resolveIDs returns the IDs of the named project and agent in an organization.
func resolveIDs(t *testing.T, database *gorm.DB, orgID, project, agent string) (string, string) {
	t.Helper()
	ctx := modkit.WithOrgID(context.Background(), orgID)
	core := repositories.NewCoreReadAPI(database)
	p, err := core.GetProjectByName(ctx, orgID, project)
	require.NoError(t, err)
	a, err := core.GetAgentByName(ctx, orgID, project, agent)
	require.NoError(t, err)
	return p.ID, a.ID
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// call sends a request to h.
func (w obsWorld) call(t *testing.T, h http.Handler, method, path string, body any, header ...string) (int, []byte) {
	t.Helper()
	return moduleWorld{}.call(t, h, method, path, body, header...)
}

// TestObservabilitySetup: GET /setup answers any signed-in user of the
// organization with the trace endpoint and the query URL, only while the
// module is active.
func TestObservabilitySetup(t *testing.T) {
	t.Setenv("MODULE_OBSERVABILITY_OTLP_ENDPOINT", "https://otel.example.com/")
	t.Setenv("MODULE_OBSERVABILITY_QUERY_URL", "https://traces.example.com")
	w := newObsWorld(t)
	ctx := context.Background()

	code, _ := w.call(t, w.a.full, http.MethodGet, "/m/observability/setup", nil)
	assert.Equal(t, http.StatusNotFound, code, "before install")

	_, err := w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)
	for _, h := range []http.Handler{w.a.full, w.a.limited, w.b.limited} {
		code, body := w.call(t, h, http.MethodGet, "/m/observability/setup", nil)
		require.Equal(t, http.StatusOK, code, string(body))
		var setup map[string]string
		require.NoError(t, json.Unmarshal(body, &setup))
		assert.Equal(t, map[string]string{"otlpEndpoint": "https://otel.example.com", "queryUrl": "https://traces.example.com", "status": "not_set_up"}, setup)
	}

	require.NoError(t, w.host.Disable(ctx, observability.Name))
	code, _ = w.call(t, w.a.full, http.MethodGet, "/m/observability/setup", nil)
	assert.Equal(t, http.StatusNotFound, code, "after disable")
}

// signIn signs an admin of o in with file login and returns their token.
func signIn(t *testing.T, o obsOrg) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	require.NoError(t, err)
	users, err := yaml.Marshal(fileauth.UserFile{
		Organization: fileauth.Organization{Handle: o.handle, UUID: o.id},
		Users:        []fileauth.User{{Username: "jane", PasswordHash: string(hash), Roles: []string{rbac.RoleAdmin}}},
	})
	require.NoError(t, err)
	cfg := *config.GetConfig()
	cfg.AuthMode = config.AuthModeFile
	cfg.DefaultOrg.OUID, cfg.DefaultOrg.Handle = o.id, o.handle
	cfg.FileAuth.UsersPath = filepath.Join(t.TempDir(), "users.yaml")
	require.NoError(t, os.WriteFile(cfg.FileAuth.UsersPath, users, 0o600))
	svc, err := fileauth.NewService(&cfg, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	token, _, err := svc.Login(audit.WithRecorder(context.Background(), audit.NewNoopRecorder()), "jane", "pw")
	require.NoError(t, err)
	return token
}

// TestObservabilityUserTokens: amp-observer, holding one trace of each
// organization's agent and the core's public keys, reads the token file login
// gives a user: each reads only their own organization's traces, with the
// permission to. The core's agent keys and heartbeat tokens, signed with the
// same key, are refused.
func TestObservabilityUserTokens(t *testing.T) {
	w := newObsWorld(t)
	tooEarly := signIn(t, w.a)
	_, err := w.host.Install(context.Background(), observability.Name, false)
	require.NoError(t, err)
	w.withAgents(t)

	code, jwks := w.call(t, w.a.full, http.MethodGet, "/auth/external/jwks.json", nil)
	require.Equal(t, http.StatusOK, code, string(jwks))
	keysFile := filepath.Join(t.TempDir(), "jwks.json")
	require.NoError(t, os.WriteFile(keysFile, jwks, 0o600))
	keys, err := query.LoadKeys(keysFile)
	require.NoError(t, err)
	traces := memory.New()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for _, o := range []obsOrg{w.a, w.b} {
		traces.Add(store.Scope{OrgID: o.id, ProjectID: o.projectID, AgentID: o.agentID},
			store.Trace{TraceID: "trace-" + o.handle, StartTime: at}, store.SpanDetails{SpanID: "root", StartTime: at})
	}
	users := query.UserTokens{Keys: keys, Issuers: []string{"amp-file-auth"}, Audiences: []string{"urn:wso2:amp"}}
	srv := query.NewServer(traces, users, nil, nil, slog.New(slog.DiscardHandler)).Handler()
	list := func(o obsOrg, token string) (int, string) {
		q := url.Values{
			"projectId": {o.projectID}, "agentId": {o.agentID},
			"startTime": {at.Add(-time.Minute).Format(time.RFC3339)}, "endTime": {at.Add(time.Minute).Format(time.RFC3339)},
		}
		code, body := w.call(t, srv, http.MethodGet, "/traces?"+q.Encode(), nil, "Authorization", "Bearer "+token)
		return code, string(body)
	}

	for _, pair := range [][2]obsOrg{{w.a, w.b}, {w.b, w.a}} {
		own, other := pair[0], pair[1]
		token := signIn(t, own)
		code, body := list(own, token)
		assert.Equal(t, http.StatusOK, code, body)
		assert.Contains(t, body, "trace-"+own.handle)
		code, body = list(other, token)
		assert.Equal(t, http.StatusOK, code, body)
		assert.NotContains(t, body, "trace-", "another organization's agent")
	}
	code, body := list(w.a, tooEarly)
	assert.Equal(t, http.StatusForbidden, code, "signed in before the module's permission existed: "+body)

	code, body = list(w.a, w.heartbeat(t))
	assert.Equal(t, http.StatusUnauthorized, code, "a heartbeat token: "+body)
	code, raw := w.call(t, w.a.full, http.MethodPost, "/api/v1/agents/"+obsAgent+"/token?project="+obsProject, map[string]any{})
	require.Equal(t, http.StatusOK, code, string(raw))
	var key struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(raw, &key))
	code, body = list(w.a, key.Token)
	assert.Equal(t, http.StatusUnauthorized, code, "an agent key: "+body)
}

// heartbeat signs amp-observer in and returns its workload token.
func (w obsWorld) heartbeat(t *testing.T) string {
	t.Helper()
	cred, err := w.host.IssueCredential(audit.WithRecorder(context.Background(), audit.NewNoopRecorder()),
		observability.Name, observability.QueryWorkload, observability.QueryWorkload)
	require.NoError(t, err)
	code, body := w.call(t, w.internal, http.MethodPost, "/api/internal/v1/workloads/heartbeat",
		map[string]string{"credential": cred.Secret, "protocol": obsproto.Protocol, "instance": "q-0", "version": "test"})
	require.Equal(t, http.StatusOK, code, string(body))
	var beat struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(body, &beat))
	return beat.Token
}

// TestObservabilityQueryWorkload: the module is well without amp-observer, as
// observability may not be set up; an instance that heartbeats with its
// credential gets a token with its scopes, never traces.read.
func TestObservabilityQueryWorkload(t *testing.T) {
	w := newObsWorld(t)
	ctx := context.Background()
	_, err := w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)

	h, err := w.host.Health(ctx, observability.Name)
	require.NoError(t, err)
	assert.Equal(t, "ok", h.Status, h.Reasons)
	names := map[string]bool{}
	for _, wl := range h.Workloads {
		names[wl.Name] = wl.Required
	}
	assert.Equal(t, map[string]bool{observability.QueryWorkload: false}, names)

	token := w.heartbeat(t)
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	require.NoError(t, err)
	var claims struct {
		Scope string `json:"scope"`
		Wl    string `json:"wl"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims))
	assert.Equal(t, obsproto.ScopeTracesDelete+" "+obsproto.ScopeHealthReport, claims.Scope)
	assert.Equal(t, observability.QueryWorkload, claims.Wl)

	h, err = w.host.Health(ctx, observability.Name)
	require.NoError(t, err)
	assert.Equal(t, "ok", h.Status, h.Reasons)
	assert.Equal(t, "amp-observer has not reported yet", h.Detail["report"])
	assert.Equal(t, "unknown: amp-observer has not reported yet", h.Detail["otel-collector"])
	assert.Equal(t, "unknown: amp-observer has not reported yet", h.Detail["keys"])

	// Its report is the module's health detail; only its token may send one.
	reachable := true
	report := obsproto.Report{Store: "clickhouse", StoreReachable: &reachable, KeysFileAgeSeconds: 12}
	code, _ := w.call(t, w.internal, http.MethodPost, "/m/observability/internal/report", report)
	assert.Equal(t, http.StatusUnauthorized, code, "no token")
	code, _ = w.call(t, w.internal, http.MethodPost, "/m/observability/internal/report", report, "Authorization", "Bearer "+signIn(t, w.a))
	assert.Equal(t, http.StatusUnauthorized, code, "a user token")
	code, body := w.call(t, w.internal, http.MethodPost, "/m/observability/internal/report", report, "Authorization", "Bearer "+token)
	require.Equal(t, http.StatusOK, code, string(body))
	assert.JSONEq(t, `{"off":false}`, string(body))
	h, err = w.host.Health(ctx, observability.Name)
	require.NoError(t, err)
	assert.Equal(t, "clickhouse", h.Detail["store"])
	assert.Equal(t, true, h.Detail["storeReachable"])
	assert.Contains(t, h.Detail["notes"], "no spans in the last day: the collector may be down, or no agent is sending")
	assert.Equal(t, "no spans in the last day", h.Detail["otel-collector"])
	assert.Equal(t, "fetched 12 s ago", h.Detail["keys"])
}

// TestObservabilityFollowsTheModule: amp-observer's session, against the core's
// internal port, refuses reads and writes the disabled key set while the module
// is disabled, and serves with the core's keys once it is enabled; amp-api
// answering 500, or not knowing its credential, changes nothing; uninstalling
// with --purge refuses again.
func TestObservabilityFollowsTheModule(t *testing.T) {
	w := newObsWorld(t)
	ctx := context.Background()
	_, err := w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)
	w.withAgents(t)
	token := signIn(t, w.a)

	// amp-api's internal port, answering 500 while failing is set.
	var failing atomic.Bool
	var failed, refused atomic.Int32
	core := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			failed.Add(1)
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rec := httptest.NewRecorder()
		w.internal.ServeHTTP(rec, r)
		if strings.Contains(rec.Body.String(), obsproto.CredentialRefused) {
			refused.Add(1)
		}
		rw.WriteHeader(rec.Code)
		_, _ = rw.Write(rec.Body.Bytes())
	}))
	t.Cleanup(core.Close)
	public := httptest.NewServer(w.a.full)
	t.Cleanup(public.Close)
	heartbeat := core.URL + "/api/internal/v1/workloads/heartbeat"
	client, err := query.CoreClient(heartbeat, true)
	require.NoError(t, err)
	cred, err := w.host.IssueCredential(audit.WithRecorder(ctx, audit.NewNoopRecorder()),
		observability.Name, observability.QueryWorkload, observability.QueryWorkload)
	require.NoError(t, err)
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	log := slog.New(slog.DiscardHandler)
	sw := query.NewSwitch(log)
	keysFile := filepath.Join(t.TempDir(), "jwks.json")
	keys, ok := query.StartKeys(runCtx, public.URL+"/auth/external/jwks.json", keysFile, sw, log)
	require.True(t, ok)
	session := query.NewSession(heartbeat, query.Credential{Given: cred.Secret}, "q-0", "test", client, log)
	go session.Run(runCtx, sw)
	go query.NewReporter(session, "memory", memory.New(), keys, sw, log).Run(runCtx)

	users := query.UserTokens{Keys: keys, Issuers: []string{"amp-file-auth"}, Audiences: []string{"urn:wso2:amp"}}
	srv := query.NewServer(memory.New(), users, nil, sw, log).Handler()
	q := url.Values{
		"projectId": {w.a.projectID}, "agentId": {w.a.agentID},
		"startTime": {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, "endTime": {time.Now().UTC().Format(time.RFC3339)},
	}
	read := func() int {
		code, _ := w.call(t, srv, http.MethodGet, "/traces?"+q.Encode(), nil, "Authorization", "Bearer "+token)
		return code
	}
	disabled := func() bool {
		b, err := os.ReadFile(keysFile)
		require.NoError(t, err)
		return strings.Contains(string(b), "observability-disabled")
	}
	on := func() bool { return !disabled() && read() == http.StatusOK }
	off := func() bool { return disabled() && read() == http.StatusServiceUnavailable }
	// connected heartbeats at once, as any call the core refuses makes it.
	connected := func() bool {
		return session.Call(runCtx, obsproto.EndpointReport, obsproto.Report{Store: "memory"}, nil) == nil
	}
	const wait, tick = 30 * time.Second, 50 * time.Millisecond

	require.Eventually(t, connected, wait, tick)
	assert.True(t, on(), "with the module on")

	require.NoError(t, w.host.Disable(ctx, observability.Name))
	require.False(t, connected())
	require.Eventually(t, off, wait, tick, "with the module disabled")
	require.NoError(t, w.host.Enable(ctx, observability.Name))
	require.Eventually(t, on, wait, tick, "with the module enabled again")

	failing.Store(true)
	require.Eventually(t, func() bool { _ = connected(); return failed.Load() >= 4 }, wait, tick)
	assert.True(t, on(), "while amp-api answers 500")
	failing.Store(false)

	require.Eventually(t, connected, 2*wait, tick, "connected again")
	require.NoError(t, w.host.RevokeCredential(audit.WithRecorder(ctx, audit.NewNoopRecorder()), observability.Name, cred.ID))
	require.Eventually(t, func() bool { return refused.Load() >= 4 }, 2*wait, tick, "heartbeats refused")
	assert.True(t, on(), "while amp-api doesn't know the credential")
	require.NoError(t, w.host.Uninstall(audit.WithRecorder(ctx, audit.NewNoopRecorder()), observability.Name, true))
	require.Eventually(t, off, 2*wait, tick, "with the module purged")
	_, err = w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)
	_, body := w.call(t, w.a.full, http.MethodGet, "/m/observability/setup", nil)
	assert.Contains(t, string(body), `"not_set_up"`, "installed again")
}

// TestObservabilitySpanDeletes: deleting an agent queues its span delete,
// which only amp-observer's heartbeat token leases and completes; a
// user token, or another token for the module, is refused there.
func TestObservabilitySpanDeletes(t *testing.T) {
	w := newObsWorld(t)
	ctx := context.Background()
	_, err := w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)
	w.withAgents(t)
	for _, o := range []obsOrg{w.a, w.b} {
		code, body := w.call(t, o.full, http.MethodDelete, "/api/v1/agents/"+obsAgent+"?project="+obsProject, nil)
		require.Equal(t, http.StatusNoContent, code, string(body))
	}
	queued := func() map[string]string {
		var rows []struct{ OrgID, AgentID string }
		require.NoError(t, w.db.Table("mod_observability_span_deletes").Select("org_id, agent_id").
			Where("org_id IN ?", []string{w.a.id, w.b.id}).Scan(&rows).Error)
		out := map[string]string{}
		for _, r := range rows {
			out[r.OrgID] = r.AgentID
		}
		return out
	}
	eventually(t, "both agents' span deletes queued", func() bool { return len(queued()) == 2 })
	assert.Equal(t, map[string]string{w.a.id: w.a.agentID, w.b.id: w.b.agentID}, queued())

	lease := func(token string) (int, obsproto.LeaseResponse) {
		code, body := w.call(t, w.internal, http.MethodPost, "/m/observability/internal/deletes/lease",
			obsproto.LeaseRequest{Max: 10}, "Authorization", "Bearer "+token)
		var resp obsproto.LeaseResponse
		if code == http.StatusOK {
			require.NoError(t, json.Unmarshal(body, &resp))
		}
		return code, resp
	}
	code, _ := lease(signIn(t, w.a))
	assert.Equal(t, http.StatusUnauthorized, code, "a user token")
	issued, _, err := w.signer.IssueWorkload(modkit.Workload{Module: observability.Name, Subject: "run:x", Scopes: []string{obsproto.ScopeTracesDelete}}, time.Minute)
	require.NoError(t, err)
	code, _ = lease(issued)
	assert.Equal(t, http.StatusForbidden, code, "a token with the scope that names no workload")
	code, _ = lease("")
	assert.Equal(t, http.StatusUnauthorized, code)

	code, resp := lease(w.heartbeat(t))
	require.Equal(t, http.StatusOK, code)
	require.Len(t, resp.Tasks, 2)
	token := w.heartbeat(t)
	for _, task := range resp.Tasks {
		assert.Equal(t, queued()[task.OrgID], task.AgentID)
		code, body := w.call(t, w.internal, http.MethodPost, "/m/observability/internal/deletes/done",
			obsproto.DoneRequest{ID: task.ID, LeaseID: task.LeaseID}, "Authorization", "Bearer "+token)
		assert.Equal(t, http.StatusNoContent, code, string(body))
	}
	assert.Empty(t, queued())

	require.NoError(t, w.host.Disable(ctx, observability.Name))
	code, _ = lease(token)
	assert.Equal(t, http.StatusUnauthorized, code, "the module disabled")
}
