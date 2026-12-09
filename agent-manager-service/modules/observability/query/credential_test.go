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

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

// setupCore is a core that knows one credential and gives a new one for its
// setup token.
type setupCore struct {
	known, token string
	inactive     bool
	made         int
	beats        []string
}

func (f *setupCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refuse := func(code string) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	switch {
	case strings.HasPrefix(r.URL.Path, obsproto.InternalRoot):
		switch {
		case f.inactive:
			refuse(obsproto.ModuleInactive)
		case r.Header.Get("Authorization") != "Bearer "+f.token:
			refuse("invalid_token")
		default:
			f.made++
			f.known = "own-" + string(rune('0'+f.made))
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(obsproto.CredentialResponse{Credential: f.known})
		}
	default:
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.beats = append(f.beats, body["credential"])
		if body["credential"] != f.known {
			refuse(obsproto.CredentialRefused)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "t"})
	}
}

// setupSession is a session of f with credential, and its logs.
func setupSession(t *testing.T, f *setupCore, credential Credential) (*Session, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	return NewSession(srv.URL+"/hb", credential, "q-1", "test", srv.Client(), slog.New(slog.NewJSONHandler(&logs, nil))), &logs
}

// TestSessionGetsItsOwnCredential: on Agent Manager's machine it gets a
// credential with the setup token, keeps it in a file only it can read, and
// gets another once the core no longer knows it.
func TestSessionGetsItsOwnCredential(t *testing.T) {
	dir := t.TempDir()
	c := Credential{File: filepath.Join(dir, "credential"), SetupTokenFile: filepath.Join(dir, "setup-token")}
	f := &setupCore{token: "setup-1"}
	s, logs := setupSession(t, f, c)
	ctx := context.Background()

	require.ErrorIs(t, s.beat(ctx), errNoCredential, "before amp-api wrote the setup token")
	assert.LessOrEqual(t, retryAfter(10, errNoCredential), heartbeatInterval)
	assert.Empty(t, f.beats)

	require.NoError(t, os.WriteFile(c.SetupTokenFile, []byte("setup-1\n"), 0o600))
	require.NoError(t, s.beat(ctx))
	require.NoError(t, s.beat(ctx))
	assert.Equal(t, []string{"own-1", "own-1"}, f.beats)
	info, err := os.Stat(c.File)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// The database was reset, or an admin replaced every credential.
	f.known = "someone-else's"
	require.NoError(t, s.beat(ctx))
	assert.Equal(t, 2, f.made)
	assert.Equal(t, "own-2", c.now())
	for _, secret := range []string{"setup-1", "own-1", "own-2"} {
		assert.NotContains(t, logs.String(), secret)
	}

	// Without amp-api's new token, the refusal stands.
	f.known, f.token = "someone-else's", "setup-2"
	assert.True(t, refusedWith(s.beat(ctx), obsproto.CredentialRefused))
}

// TestSessionHearsTheModuleIsOffWithNoCredential: the core's answer to the
// setup token counts as its answer to a heartbeat.
func TestSessionHearsTheModuleIsOffWithNoCredential(t *testing.T) {
	dir := t.TempDir()
	c := Credential{File: filepath.Join(dir, "credential"), SetupTokenFile: filepath.Join(dir, "setup-token")}
	require.NoError(t, os.WriteFile(c.SetupTokenFile, []byte("setup-1"), 0o600))
	s, _ := setupSession(t, &setupCore{inactive: true}, c)
	assert.True(t, refusedWith(s.beat(context.Background()), obsproto.ModuleInactive))
}

// TestARefusedCredentialStopsNothing: spans and reads carry on while the core
// doesn't know the credential, unless it says that the module is off, as when
// it was uninstalled with its credentials.
func TestARefusedCredentialStopsNothing(t *testing.T) {
	f := &setupCore{known: "another"}
	s, logs := setupSession(t, f, Credential{Given: "replaced"})
	sw := NewSwitch(slog.New(slog.DiscardHandler))
	beat := func(n int) {
		for range n {
			sw.heard(s.beat(context.Background()))
		}
	}
	beat(5)
	assert.Len(t, f.beats, 5)
	assert.False(t, sw.Off())
	assert.Contains(t, logs.String(), "Spans and reads carry on")

	f.inactive = true
	beat(1)
	assert.False(t, sw.Off(), "after one refusal")
	beat(1)
	assert.True(t, sw.Off())
	f.inactive = false
	beat(5)
	assert.True(t, sw.Off(), "on, though amp-api took no report")
}

// TestSessionKeepsTheCredentialItWasGiven: one an admin was shown is used as
// it is, and nothing replaces it but a Reconfigure.
func TestSessionKeepsTheCredentialItWasGiven(t *testing.T) {
	dir := t.TempDir()
	c := Credential{Given: "shown-once", File: filepath.Join(dir, "credential"), SetupTokenFile: filepath.Join(dir, "setup-token")}
	require.NoError(t, os.WriteFile(c.SetupTokenFile, []byte("setup-1"), 0o600))
	f := &setupCore{token: "setup-1", known: "shown-once"}
	s, logs := setupSession(t, f, c)
	require.NoError(t, s.beat(context.Background()))
	f.known = "another"
	err := s.beat(context.Background())
	assert.True(t, refusedWith(err, obsproto.CredentialRefused))
	assert.Zero(t, f.made)
	assert.False(t, errors.Is(err, errNoCredential))
	assert.Contains(t, logs.String(), "make a new one on the console")
	assert.Equal(t, 1, strings.Count(logs.String(), "doesn't accept"))
	assert.NotContains(t, logs.String(), "shown-once")
}
