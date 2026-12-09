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

package clickhouse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClickHouse has logins by name and password, and runs an admin's
// CREATE USER; refuse answers a statement with an error.
type fakeClickHouse struct {
	users     map[string]string
	address   string
	refuse    func(sql string) string
	statement []string
}

const badPassword = "Code: 516. DB::Exception: x: Authentication failed: password is incorrect, or there is no user with such name. (AUTHENTICATION_FAILED)"

// hashedUser is a CREATE USER's login and the hash of its password.
var hashedUser = regexp.MustCompile(`^CREATE USER (\w+) IDENTIFIED WITH sha256_hash BY '(\w+)'`)

func (f *fakeClickHouse) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, password, _ := r.BasicAuth()
	if p, ok := f.users[user]; !ok || (p != password && p != sha256Hex(password)) {
		http.Error(w, badPassword, http.StatusForbidden)
		return
	}
	body, _ := io.ReadAll(r.Body)
	sql := string(body)
	if sql == "SELECT 1" {
		return
	}
	f.statement = append(f.statement, sql)
	if f.refuse != nil {
		if msg := f.refuse(sql); msg != "" {
			http.Error(w, msg, http.StatusInternalServerError)
			return
		}
	}
	switch m := hashedUser.FindStringSubmatch(sql); {
	case m != nil:
		f.users[m[1]] = m[2]
	case strings.HasPrefix(sql, "DROP USER "):
		delete(f.users, strings.TrimPrefix(sql, "DROP USER "))
	case strings.Contains(sql, "system.users"):
		for name := range f.users {
			_, _ = io.WriteString(w, `{"name":"`+name+"\"}\n")
		}
	case strings.Contains(sql, "system.processes"):
		_, _ = io.WriteString(w, `{"address":"`+f.address+"\"}\n")
	}
}

// adminPassword has what a shell, YAML or an HTTP header might change.
const adminPassword = ` a'b"c $HOME \ é `

// newFake is a ClickHouse with only an admin login, and what CreateLogins
// needs to use it.
func newFake(t *testing.T) (*fakeClickHouse, LoginsConfig) {
	t.Helper()
	f := &fakeClickHouse{users: map[string]string{"root": adminPassword}, address: "::ffff:172.18.0.5"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, LoginsConfig{URL: srv.URL, Passwords: testPasswords(), AdminUser: "root", AdminPassword: adminPassword}
}

// TestCreateLoginsOnce: the first run creates every login, and later runs need
// no admin login and change nothing.
func TestCreateLoginsOnce(t *testing.T) {
	f, cfg := newFake(t)
	created, err := CreateLogins(context.Background(), cfg)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"amp_migrator", "amp_writer", "amp_reader", "amp_cleaner"}, created)
	all := strings.Join(f.statement, "\n")
	assert.NotContains(t, all, "REPLACE")
	assert.Contains(t, all, "CREATE SETTINGS PROFILE IF NOT EXISTS amp_reader_profile")
	assert.Contains(t, all, "GRANT INSERT ON otel.otel_traces TO amp_writer")
	assert.NotContains(t, all, "172.18.0.5")
	for _, p := range cfg.Passwords {
		assert.NotContains(t, all, p)
	}

	f.statement = nil
	cfg.AdminUser, cfg.AdminPassword = "", ""
	created, err = CreateLogins(context.Background(), cfg)
	require.NoError(t, err)
	assert.Empty(t, created)
	assert.Empty(t, f.statement)
}

// TestCreateLoginsFromAPublicAddress: the logins are also allowed from the
// public address ClickHouse sees us at.
func TestCreateLoginsFromAPublicAddress(t *testing.T) {
	f, cfg := newFake(t)
	f.address = "::ffff:203.0.113.7"
	_, err := CreateLogins(context.Background(), cfg)
	require.NoError(t, err)
	for _, sql := range f.statement {
		if strings.HasPrefix(sql, "CREATE USER") {
			assert.Contains(t, sql, ", IP '203.0.113.7' SETTINGS")
		}
	}
}

// TestCreateLoginsNeverReplacesOne: a login with another password stops it
// before it changes anything.
func TestCreateLoginsNeverReplacesOne(t *testing.T) {
	f, cfg := newFake(t)
	f.users["amp_writer"] = "another install's"
	_, err := CreateLogins(context.Background(), cfg)
	require.ErrorContains(t, err, "already has the logins amp_writer, but refuses our passwords for them")
	assert.ErrorContains(t, err, "this machine's address changed")
	assert.ErrorContains(t, err, "DROP USER amp_writer")
	assert.Equal(t, "another install's", f.users["amp_writer"])
	assert.Len(t, f.users, 2, "a login was created")
	assert.False(t, slices.ContainsFunc(f.statement, func(s string) bool { return !strings.HasPrefix(s, "SELECT") }), f.statement)
}

// TestCreateLoginsLeavesNoHalfLogin: a login whose grants fail is dropped, so
// the next run makes it again.
func TestCreateLoginsLeavesNoHalfLogin(t *testing.T) {
	f, cfg := newFake(t)
	f.refuse = func(sql string) string {
		if strings.HasPrefix(sql, "GRANT INSERT ON otel.otel_traces") {
			return "Code: 497. DB::Exception: root: Not enough privileges. (ACCESS_DENIED)"
		}
		return ""
	}
	_, err := CreateLogins(context.Background(), cfg)
	require.ErrorContains(t, err, "may not create our logins")
	assert.NotContains(t, f.users, "amp_writer")
	f.refuse = nil
	_, err = CreateLogins(context.Background(), cfg)
	require.NoError(t, err)
	assert.Len(t, f.users, 5)
}

func TestCreateLoginsErrors(t *testing.T) {
	denied := func(string) string { return "Code: 497. DB::Exception: Not enough privileges. (ACCESS_DENIED)" }
	for name, tc := range map[string]struct {
		change func(*fakeClickHouse, *LoginsConfig)
		want   string
	}{
		"no admin login": {
			func(_ *fakeClickHouse, c *LoginsConfig) { c.AdminUser = "" },
			"set MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER and MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD to an admin login",
		},
		"wrong admin password": {
			func(_ *fakeClickHouse, c *LoginsConfig) { c.AdminPassword = "s3cret-wrong" },
			"refused the admin login: check MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER",
		},
		"not an admin": {func(f *fakeClickHouse, _ *LoginsConfig) { f.refuse = denied }, "may not create our logins"},
		"unreachable": {
			func(_ *fakeClickHouse, c *LoginsConfig) { c.URL = "http://127.0.0.1:1" },
			"can't reach ClickHouse; check that it runs and that MODULE_OBSERVABILITY_CLICKHOUSE_URL is right",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, cfg := newFake(t)
			tc.change(f, &cfg)
			_, err := CreateLogins(context.Background(), cfg)
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "s3cret")
			assert.NotContains(t, err.Error(), adminPassword)
		})
	}
}

// sha256Hex is the hash CREATE USER gives a password as.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
