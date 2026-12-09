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
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/internal/modhost"
	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

// fakeIssuer keeps the live credentials' subjects by ID.
type fakeIssuer struct {
	live   map[string]string
	tokens []modkit.TokenRequest
	err    error
}

func (f *fakeIssuer) IssueCredential(_ context.Context, req modkit.CredentialRequest) (modkit.Credential, error) {
	id := uuid.NewString()
	f.live[id] = req.Subject
	return modkit.Credential{ID: id, Secret: id + ".secret"}, f.err
}

func (f *fakeIssuer) RevokeCredential(_ context.Context, id string) error {
	if _, ok := f.live[id]; !ok {
		return modkit.ErrNotFound
	}
	delete(f.live, id)
	return nil
}

func (f *fakeIssuer) IssueToken(_ context.Context, req modkit.TokenRequest) (string, error) {
	f.tokens = append(f.tokens, req)
	return "setup-token", f.err
}

func newCredentials(t *testing.T) (credentials, *fakeIssuer) {
	db := queueDB(t)
	f := &fakeIssuer{live: map[string]string{}}
	return credentials{db: func() *gorm.DB { return db }, log: slog.New(slog.DiscardHandler), issuer: f}, f
}

// id is the ID of the credential secret.
func id(secret string) string { return secret[:36] }

// TestCredentialsDontFight: an admin's new credential replaces every other
// one, and one amp-observer asked for replaces only those it asked for.
func TestCredentialsDontFight(t *testing.T) {
	c, f := newCredentials(t)
	ctx := context.Background()
	issue := func(selfMade bool) string {
		secret, err := c.issue(ctx, selfMade)
		require.NoError(t, err)
		return id(secret)
	}
	live := func() []string {
		var ids []string
		for id := range f.live {
			ids = append(ids, id)
		}
		return ids
	}
	own := issue(true)
	own2 := issue(true)
	assert.ElementsMatch(t, []string{own2}, live(), "asked for again: %s", own)

	shown := issue(false)
	assert.ElementsMatch(t, []string{shown}, live(), "set up by an admin")
	own3 := issue(true)
	assert.ElementsMatch(t, []string{shown, own3}, live(), "the admin's keeps working")
	own4 := issue(true)
	assert.ElementsMatch(t, []string{shown, own4}, live())

	shown2 := issue(false)
	assert.ElementsMatch(t, []string{shown2}, live(), "reconfigured")

	// One the core already dropped is no reason to fail.
	delete(f.live, shown2)
	shown3 := issue(false)
	assert.ElementsMatch(t, []string{shown3}, live())

	f.err = errors.New("no audit trail")
	_, err := c.issue(ctx, false)
	assert.ErrorIs(t, err, f.err)
}

// asWorkload calls h with the token wl.
func asWorkload(h http.HandlerFunc, wl *modkit.Workload) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if wl != nil {
		r = r.WithContext(modkit.WithWorkload(r.Context(), *wl))
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// TestObserverOnly: only amp-observer's heartbeat tokens get in, and none of a
// replaced credential's, though it has minutes left to live.
func TestObserverOnly(t *testing.T) {
	c, f := newCredentials(t)
	h := c.observerOnly(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for name, wl := range map[string]*modkit.Workload{
		"no token": nil, "a token from IssueToken": {Module: Name, Subject: setupSubject}, "another workload": {Module: Name, Name: "other"},
	} {
		assert.Equal(t, http.StatusForbidden, asWorkload(h, wl).Code, name)
	}
	assert.Equal(t, http.StatusNoContent, asWorkload(h, &modkit.Workload{Module: Name, Name: QueryWorkload, Subject: QueryWorkload}).Code, "from the CLI")

	secret, err := c.issue(context.Background(), false)
	require.NoError(t, err)
	wl := &modkit.Workload{Module: Name, Name: QueryWorkload, Subject: f.live[id(secret)]}
	assert.Equal(t, http.StatusNoContent, asWorkload(h, wl).Code)
	_, err = c.issue(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, asWorkload(h, wl).Code, "replaced")
}

// TestSelfIssue: only the setup token gets a credential.
func TestSelfIssue(t *testing.T) {
	c, f := newCredentials(t)
	for name, wl := range map[string]*modkit.Workload{
		"no token": nil, "amp-observer": {Module: Name, Name: QueryWorkload, Subject: setupSubject}, "another token": {Module: Name, Subject: "run:1"},
	} {
		assert.Equal(t, http.StatusForbidden, asWorkload(c.selfIssue, wl).Code, name)
	}
	assert.Empty(t, f.live)
	w := asWorkload(c.selfIssue, &modkit.Workload{Module: Name, Subject: setupSubject})
	require.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Len(t, f.live, 1)
	for id := range f.live {
		assert.JSONEq(t, `{"credential":"`+id+`.secret"}`, w.Body.String())
	}
	f.err = errors.New("no audit trail")
	assert.Equal(t, http.StatusInternalServerError, asWorkload(c.selfIssue, &modkit.Workload{Module: Name, Subject: setupSubject}).Code)
}

// TestKeepSetupToken: the token is good only for getting a credential, and is
// in a file only its owner can read.
func TestKeepSetupToken(t *testing.T) {
	c, f := newCredentials(t)
	path := filepath.Join(t.TempDir(), "setup-token")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.keepSetupToken(ctx, path) }()
	require.Eventually(t, func() bool { _, err := os.Stat(path); return err == nil }, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	require.Len(t, f.tokens, 1)
	assert.Equal(t, []string{obsproto.ScopeCredentialIssue}, f.tokens[0].Scopes)
	assert.Equal(t, setupTokenTTL, f.tokens[0].TTL)
	for _, wl := range (module{}).Manifest().Workloads {
		assert.NotContains(t, wl.Scopes, obsproto.ScopeCredentialIssue)
	}
}

// TestNoSetupTokenWhereItCantBeWritten: none is signed for a file that can't
// be written, here in a folder that is a file.
func TestNoSetupTokenWhereItCantBeWritten(t *testing.T) {
	c, f := newCredentials(t)
	folder := filepath.Join(t.TempDir(), "folder")
	require.NoError(t, os.WriteFile(folder, nil, 0o600))
	require.Error(t, c.writeSetupToken(context.Background(), filepath.Join(folder, "setup-token")))
	assert.Empty(t, f.tokens)
}

// TestInternalRoot: amp-observer builds its first call's URL from the path the
// core mounts the module's internal routes at.
func TestInternalRoot(t *testing.T) {
	assert.Equal(t, modhost.InternalRoot(Name), obsproto.InternalRoot)
}
