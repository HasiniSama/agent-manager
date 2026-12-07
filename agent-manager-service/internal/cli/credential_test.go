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

package cli

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wso2/agent-manager/agent-manager-service/audit"
	"github.com/wso2/agent-manager/agent-manager-service/config"
	dbmigrations "github.com/wso2/agent-manager/agent-manager-service/db_migrations"
	"github.com/wso2/agent-manager/agent-manager-service/internal/modhost"
	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/sqlitedialect"
)

// credModule exists only in this test: an installable module with two
// service workloads.
type credModule struct{}

func (credModule) Manifest() modkit.Manifest {
	return modkit.Manifest{
		Name: "t-cred", Version: "1.0.0", CoreAPI: modkit.CoreAPIVersion,
		Workloads: []modkit.WorkloadSpec{
			{Name: "svc", Kind: modkit.WorkloadService, Scopes: []string{"s"}, Protocols: []string{"t-cred/v1"}},
			{Name: "other", Kind: modkit.WorkloadService, Scopes: []string{"s"}, Protocols: []string{"t-cred/v1"}},
		},
	}
}
func (credModule) Migrations() fs.FS                              { return nil }
func (credModule) UI() fs.FS                                      { return nil }
func (credModule) Activate(context.Context, modkit.Runtime) error { return nil }

// credHost is a host on a fresh SQLite database with credModule installed.
func credHost(t *testing.T) *modhost.Host {
	t.Helper()
	h := newCredHost(t)
	_, err := h.Install(context.Background(), "t-cred", false)
	require.NoError(t, err)
	return h
}

// newCredHost is a host on a fresh SQLite database with credModule never
// installed.
func newCredHost(t *testing.T) *modhost.Host {
	t.Helper()
	// Not t.TempDir: the host's pollers may still touch the database as the
	// test ends, which would fail its removal.
	dir, err := os.MkdirTemp("", "cli-credential-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	g, err := gorm.Open(sqlitedialect.Open("file:"+filepath.Join(dir, "amp.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_time_format=sqlite"),
		&gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := g.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, dbmigrations.MigrateBaseline(g, "sqlite"))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := modhost.NewWith(g, "sqlite", slog.New(slog.DiscardHandler), []modkit.Module{credModule{}})
	_, err = h.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, h.Boot(ctx))
	return h
}

// TestKeptCredentialIsOnlyOneTheDatabaseHolds: an --out file is kept only
// while the database holds its credential for that workload, so one left
// from a reset database or a revoked credential is replaced.
func TestKeptCredentialIsOnlyOneTheDatabaseHolds(t *testing.T) {
	h := credHost(t)
	ctx := audit.WithRecorder(context.Background(), audit.NewNoopRecorder())
	cred, err := h.IssueCredential(ctx, "t-cred", "svc", "svc")
	require.NoError(t, err)
	dir := t.TempDir()
	file := func(body string) string {
		p := filepath.Join(dir, "credential")
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}

	kept, err := keptCredential(ctx, h, "t-cred", "svc", filepath.Join(dir, "missing"))
	require.NoError(t, err)
	assert.False(t, kept, "a missing file")
	for body, want := range map[string]bool{cred.Secret + "\n": true, "\n": false, "garbage\n": false, cred.ID + ".wrong\n": false} {
		kept, err := keptCredential(ctx, h, "t-cred", "svc", file(body))
		require.NoError(t, err)
		assert.Equal(t, want, kept, "%q", body)
	}
	kept, err = keptCredential(ctx, h, "t-cred", "other", file(cred.Secret))
	require.NoError(t, err)
	assert.False(t, kept, "another workload's credential")

	require.NoError(t, h.RevokeCredential(ctx, "t-cred", cred.ID))
	kept, err = keptCredential(ctx, h, "t-cred", "svc", file(cred.Secret))
	require.NoError(t, err)
	assert.False(t, kept, "a revoked credential")
}

// loadConfig loads the settings afresh, whatever an earlier test left, with
// modules as the declared modules list.
func loadConfig(t *testing.T, modules string) {
	t.Helper()
	firstRunEnv(t, "file")
	t.Setenv("ENCRYPTION_KEY", strings.Repeat("0123456789abcdef", 4))
	t.Setenv("AMP_MODULES", modules)
	require.NoError(t, config.LoadUnchecked(""))
}

// moduleState is credModule's state.
func moduleState(h *modhost.Host) string {
	for _, m := range h.List() {
		if m.Name == "t-cred" {
			return m.State
		}
	}
	return ""
}

// captureStderr returns what fn writes to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	old := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = old }()
	fn()
	require.NoError(t, f.Close())
	out, err := os.ReadFile(f.Name())
	require.NoError(t, err)
	return string(out)
}

// TestCredentialInstall: --install installs a module only when it was never
// installed or was purged and no modules list is declared, and without it
// nothing is installed.
func TestCredentialInstall(t *testing.T) {
	ctx := context.Background()
	install := func(t *testing.T, h *modhost.Host) {
		t.Helper()
		_, err := h.Install(ctx, "t-cred", false)
		require.NoError(t, err)
	}
	for name, tc := range map[string]struct {
		setup     func(t *testing.T, h *modhost.Host)
		modules   string
		noFlag    bool
		installs  bool
		wantState string
		wantErr   string
	}{
		"never installed": {installs: true, wantState: modhost.StateActive},
		"purged": {setup: func(t *testing.T, h *modhost.Host) {
			install(t, h)
			require.NoError(t, h.Uninstall(ctx, "t-cred", true))
		}, installs: true, wantState: modhost.StateActive},
		"active": {setup: install, wantState: modhost.StateActive},
		"disabled": {setup: func(t *testing.T, h *modhost.Host) {
			install(t, h)
			require.NoError(t, h.Disable(ctx, "t-cred"))
		}, wantState: modhost.StateDisabled, wantErr: "t-cred is disabled, not active"},
		"uninstalled": {setup: func(t *testing.T, h *modhost.Host) {
			install(t, h)
			require.NoError(t, h.Uninstall(ctx, "t-cred", false))
		}, wantState: modhost.StateUninstalled, wantErr: "t-cred is uninstalled, not active"},
		"a modules list without it": {modules: "none", wantState: modhost.StateAvailable, wantErr: "t-cred is available, not active"},
		"a modules list with it":    {modules: "t-cred", wantState: modhost.StateAvailable, wantErr: "t-cred is available, not active"},
		"a bad modules list":        {modules: "t-cred=maybe", wantState: modhost.StateAvailable, wantErr: "AMP_MODULES"},
		"no flag":                   {noFlag: true, wantState: modhost.StateAvailable, wantErr: "t-cred is available, not active"},
	} {
		t.Run(name, func(t *testing.T) {
			loadConfig(t, tc.modules)
			h := newCredHost(t)
			if tc.setup != nil {
				tc.setup(t, h)
			}
			out := filepath.Join(t.TempDir(), "credential")
			var err error
			stderr := captureStderr(t, func() {
				err = credential(ctx, h, "t-cred", "svc", moduleArgs{out: out, install: !tc.noFlag})
			})
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.FileExists(t, out)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
				assert.NoFileExists(t, out)
			}
			assert.Equal(t, tc.wantState, moduleState(h))
			want := 0
			if tc.installs {
				want = 1
			}
			assert.Equal(t, want, strings.Count(stderr, "installed module t-cred\n"), stderr)
		})
	}
}

// TestCredentialInstallKeepsACredential: a kept credential leaves a module
// someone disabled as it is.
func TestCredentialInstallKeepsACredential(t *testing.T) {
	loadConfig(t, "")
	ctx := context.Background()
	h := newCredHost(t)
	out := filepath.Join(t.TempDir(), "credential")
	args := moduleArgs{out: out, install: true}
	require.NoError(t, credential(ctx, h, "t-cred", "svc", args))
	before, err := os.ReadFile(out)
	require.NoError(t, err)

	require.NoError(t, h.Disable(ctx, "t-cred"))
	require.NoError(t, credential(ctx, h, "t-cred", "svc", args))
	after, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, modhost.StateDisabled, moduleState(h))
}

// TestCredentialInstallAfterADatabaseReset: with a credential left from before
// the database was reset, --install installs the module again and replaces the
// credential; without it, neither happens.
func TestCredentialInstallAfterADatabaseReset(t *testing.T) {
	loadConfig(t, "")
	ctx := context.Background()
	out := filepath.Join(t.TempDir(), "credential")
	require.NoError(t, credential(ctx, newCredHost(t), "t-cred", "svc", moduleArgs{out: out, install: true}))
	before, err := os.ReadFile(out)
	require.NoError(t, err)

	reset := newCredHost(t)
	require.ErrorContains(t, credential(ctx, reset, "t-cred", "svc", moduleArgs{out: out}), "t-cred is available, not active")
	require.NoError(t, credential(ctx, reset, "t-cred", "svc", moduleArgs{out: out, install: true}))
	after, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
	assert.Equal(t, modhost.StateActive, moduleState(reset))
	kept, err := keptCredential(ctx, reset, "t-cred", "svc", out)
	require.NoError(t, err)
	assert.True(t, kept, "the new credential is the reset database's")
}
