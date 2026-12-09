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
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/agent-manager/agent-manager-service/config"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/query"
)

// asPlatformAdmin makes o the platform organization for the test.
func asPlatformAdmin(t *testing.T, o obsOrg) {
	t.Helper()
	cfg := config.GetConfig()
	old := cfg.PlatformAdminOUID
	cfg.PlatformAdminOUID = o.id
	t.Cleanup(func() { cfg.PlatformAdminOUID = old })
}

// TestObservabilityConnectionIsThePlatformAdmins: every organization's users
// send their tokens to the address saved here, so only the platform
// organization's admins see it, change it, make a credential or turn
// observability off.
func TestObservabilityConnectionIsThePlatformAdmins(t *testing.T) {
	w := newObsWorld(t)
	asPlatformAdmin(t, w.a)
	_, err := w.host.Install(context.Background(), observability.Name, false)
	require.NoError(t, err)
	const path = "/m/observability/connection"
	calls := []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, path, nil, http.StatusOK},
		{http.MethodPatch, path, map[string]any{"publicUrl": "https://observability.example.com"}, http.StatusOK},
		{http.MethodPatch, path, map[string]any{"enabled": false}, http.StatusOK},
		{http.MethodPost, path + "/credential", nil, http.StatusCreated},
	}
	setup := func(h http.Handler) string {
		code, body := w.call(t, h, http.MethodGet, "/m/observability/setup", nil)
		require.Equal(t, http.StatusOK, code)
		return string(body)
	}
	code, _ := w.call(t, w.internal, http.MethodPost, "/m/observability/internal"+obsproto.PathReport, obsproto.Report{Store: "memory"}, "Authorization", "Bearer "+w.heartbeat(t))
	require.Equal(t, http.StatusOK, code)
	before := setup(w.a.full)
	for name, h := range map[string]http.Handler{
		"another organization's admin": w.b.admin, "a user of the platform organization": w.a.full,
		"another organization's user": w.b.full, "a user with no permission": w.a.limited,
	} {
		for _, c := range calls {
			code, body := w.call(t, h, c.method, c.path, c.body)
			assert.Equal(t, http.StatusForbidden, code, "%s: %s %s: %s", name, c.method, c.path, body)
		}
	}
	assert.Equal(t, before, setup(w.a.full), "something was changed")
	for _, c := range calls {
		code, body := w.call(t, w.a.admin, c.method, c.path, c.body)
		assert.Equal(t, c.want, code, "%s %s: %s", c.method, c.path, body)
	}
	want := `{"otlpEndpoint":"https://observability.example.com","queryUrl":"https://observability.example.com","status":"off"}`
	assert.JSONEq(t, want, setup(w.a.limited))
	assert.JSONEq(t, want, setup(w.b.limited), "one observability serves every organization")
}

// TestObservabilityCredentials: the amp-observer on Agent Manager's machine
// gets its own credential with the setup token; Reconfigure ends it at once,
// the tokens it already has included, and it gets another, without ending the
// one the admin was shown; and it reconnects after the database is reset.
func TestObservabilityCredentials(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "setup-token")
	t.Setenv("MODULE_OBSERVABILITY_SETUP_TOKEN_FILE", tokenFile)
	w := newObsWorld(t)
	asPlatformAdmin(t, w.a)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	_, err := w.host.Install(ctx, observability.Name, false)
	require.NoError(t, err)
	eventually(t, "the setup token", func() bool { _, err := os.Stat(tokenFile); return err == nil })

	core := httptest.NewTLSServer(w.internal)
	t.Cleanup(core.Close)
	var logs syncedLog
	session := func(c query.Credential) *query.Session {
		s := query.NewSession(core.URL+"/api/internal/v1/workloads/heartbeat", c, "q-0", "test", core.Client(), slog.New(slog.NewJSONHandler(&logs, nil)))
		go s.Run(ctx, query.NewSwitch(slog.New(slog.DiscardHandler)))
		return s
	}
	connected := func(s *query.Session) func() bool {
		return func() bool {
			return s.Call(ctx, obsproto.EndpointReport, obsproto.Report{Store: "memory"}, nil) == nil
		}
	}
	const wait, tick = 30 * time.Second, 50 * time.Millisecond
	own := query.Credential{File: filepath.Join(dir, "credential"), SetupTokenFile: tokenFile}
	local := session(own)
	require.Eventually(t, connected(local), wait, tick, "on Agent Manager's machine")

	// The setup token gets a credential and nothing else, and no other token does.
	bearer := func(path, token string, body any) int {
		code, _ := w.call(t, w.internal, http.MethodPost, "/m/observability/internal"+path, body, "Authorization", "Bearer "+token)
		return code
	}
	setupToken, err := os.ReadFile(tokenFile)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, bearer(obsproto.PathReport, string(setupToken), obsproto.Report{Store: "memory"}))
	assert.Equal(t, http.StatusForbidden, bearer(obsproto.PathLease, string(setupToken), obsproto.LeaseRequest{Max: 1}))
	assert.Equal(t, http.StatusForbidden, bearer(obsproto.PathCredential, w.heartbeat(t), struct{}{}))
	assert.Equal(t, http.StatusUnauthorized, bearer(obsproto.PathCredential, signIn(t, w.a), struct{}{}))

	// Someone copies the credential and gets a token with it.
	stolen, err := os.ReadFile(own.File)
	require.NoError(t, err)
	beat := func(credential string) (int, string) {
		code, body := w.call(t, w.internal, http.MethodPost, "/api/internal/v1/workloads/heartbeat",
			map[string]string{"credential": credential, "protocol": obsproto.Protocol, "instance": "thief", "version": "test"})
		var resp struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(body, &resp)
		return code, resp.Token
	}
	code, stolenToken := beat(string(stolen))
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, http.StatusOK, bearer(obsproto.PathReport, stolenToken, obsproto.Report{Store: "memory"}))

	reconfigure := func() string {
		code, body := w.call(t, w.a.admin, http.MethodPost, "/m/observability/connection/credential", nil)
		require.Equal(t, http.StatusCreated, code, string(body))
		var resp obsproto.CredentialResponse
		require.NoError(t, json.Unmarshal(body, &resp))
		return resp.Credential
	}
	shown := reconfigure()
	code, _ = beat(string(stolen))
	assert.Equal(t, http.StatusUnauthorized, code, "the stolen credential")
	for _, path := range []string{obsproto.PathReport, obsproto.PathLease, obsproto.PathDone} {
		assert.Equal(t, http.StatusUnauthorized, bearer(path, stolenToken, obsproto.Report{Store: "memory"}), "the stolen token: "+path)
	}
	assert.Equal(t, http.StatusForbidden, bearer(obsproto.PathCredential, stolenToken, struct{}{}))

	// Both work: neither knocks the other out.
	remote := session(query.Credential{Given: shown})
	require.Eventually(t, connected(remote), wait, tick, "on another machine")
	require.Eventually(t, connected(local), wait, tick, "on Agent Manager's machine, reconfigured")
	for range 5 {
		assert.True(t, connected(remote)() && connected(local)())
		time.Sleep(tick)
	}

	// Reconfigured again, the machine that was shown the old one is out.
	shownAgain := reconfigure()
	assert.NotEqual(t, shown, shownAgain)
	code, _ = beat(shown)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.False(t, connected(remote)())
	require.Eventually(t, connected(local), wait, tick)

	// The database is reset: no credential is known any more.
	require.NoError(t, w.db.Exec("DELETE FROM workload_instances WHERE module = ?", observability.Name).Error)
	require.NoError(t, w.db.Exec("DELETE FROM workload_credentials WHERE module = ?", observability.Name).Error)
	for _, table := range []string{"mod_observability_credentials", "mod_observability_reports"} {
		require.NoError(t, w.db.Exec("DELETE FROM "+table).Error)
	}
	_, body := w.call(t, w.a.full, http.MethodGet, "/m/observability/setup", nil)
	assert.Contains(t, string(body), `"not_set_up"`)
	require.Eventually(t, connected(local), wait, tick, "by itself, after the reset")
	remote = session(query.Credential{Given: reconfigure()})
	require.Eventually(t, connected(remote), wait, tick, "set up again, after the reset")

	// Upgraded: the credential was made under amp-observer's old name.
	old, err := os.ReadFile(own.File)
	require.NoError(t, err)
	require.NoError(t, w.db.Exec("UPDATE workload_credentials SET workload = 'observability-query' WHERE module = ?", observability.Name).Error)
	require.Eventually(t, func() bool { b, err := os.ReadFile(own.File); return err == nil && string(b) != string(old) }, wait, tick, "gets a new one")
	require.Eventually(t, connected(local), wait, tick, "upgraded")

	out := logs.String()
	for _, secret := range []string{string(setupToken), string(stolen), shown, shownAgain} {
		_, half, _ := strings.Cut(secret, ".")
		assert.NotContains(t, out, half)
	}
}

// syncedLog collects logs from several goroutines.
type syncedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
