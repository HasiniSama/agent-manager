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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// LoginsConfig is a ClickHouse, the passwords of users.xml's logins on it by
// name (migrator, writer, reader, cleaner), and an admin login that may create
// them, if any.
type LoginsConfig struct {
	URL, Database            string
	Passwords                map[string]string
	AdminUser, AdminPassword string
}

// Where the operator sets what the errors below are about.
const (
	urlSetting   = "MODULE_OBSERVABILITY_CLICKHOUSE_URL"
	adminSetting = "MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER and MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD"
)

// CreateLogins creates the logins ClickHouse doesn't have yet, as the admin
// login, and returns their names. It never changes a login that is there, and
// needs no admin login once every password works.
func CreateLogins(ctx context.Context, cfg LoginsConfig) ([]string, error) {
	file, err := UsersFile(cfg.Database, cfg.Passwords)
	if err != nil {
		return nil, err
	}
	return createLogins(ctx, cfg, file)
}

// createLogins is CreateLogins of the logins in the users file file.
func createLogins(ctx context.Context, cfg LoginsConfig, file []byte) ([]string, error) {
	setup, err := readUsers(file)
	if err != nil {
		return nil, err
	}
	var refused []loginSetup
	for _, l := range setup.logins {
		_, name, _ := strings.Cut(l.name, "_")
		ok, err := works(ctx, cfg.URL, l.name, cfg.Passwords[name])
		if err != nil {
			return nil, err
		}
		if !ok {
			refused = append(refused, l)
		}
	}
	if len(refused) == 0 {
		return nil, nil
	}
	if cfg.AdminUser == "" {
		return nil, fmt.Errorf("clickhouse: ClickHouse refuses our logins %s: to have them created, set %s to an admin login, needed only the first time; or run the SQL `docker compose run --rm observability-init sql` prints on ClickHouse yourself",
			loginNames(refused), adminSetting)
	}
	admin, err := newClient(cfg.URL, "", cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		return nil, err
	}
	taken, err := existing(ctx, admin, refused)
	if err != nil {
		return nil, adminError(err)
	}
	if len(taken) > 0 {
		return nil, fmt.Errorf("clickhouse: ClickHouse already has the logins %s, but refuses our passwords for them, so they were left as they are. If another Agent Manager uses them, use another ClickHouse. If nothing else does, or if this machine's address changed (they work only from the one they were created at and private networks), drop them there (DROP USER %s) and try again",
			loginNames(taken), loginNames(taken))
	}
	for _, p := range setup.profiles {
		if err := admin.exec(ctx, "CREATE SETTINGS PROFILE IF NOT EXISTS "+p.name+" SETTINGS "+p.settings, nil); err != nil {
			return nil, adminError(err)
		}
	}
	from := publicAddress(ctx, admin)
	var created []string
	for _, l := range refused {
		if from != "" {
			l.hosts = append(l.hosts, ipHost(from))
		}
		if err := createLogin(ctx, admin, l); err != nil {
			return created, adminError(err)
		}
		created = append(created, l.name)
	}
	return created, nil
}

// createLogin creates login l with its grants, or not at all.
func createLogin(ctx context.Context, admin *client, l loginSetup) error {
	if err := admin.exec(ctx, l.createUser("CREATE USER"), nil); err != nil {
		return err
	}
	for _, g := range l.grants {
		if err := admin.exec(ctx, g+" TO "+l.name, nil); err != nil {
			_ = admin.exec(context.WithoutCancel(ctx), "DROP USER "+l.name, nil)
			return err
		}
	}
	return nil
}

// works reports whether ClickHouse takes the login.
func works(ctx context.Context, url, user, password string) (bool, error) {
	c, err := newClient(url, "", user, password)
	if err != nil {
		return false, err
	}
	err = c.exec(ctx, "SELECT 1", nil)
	var ce *Error
	switch {
	case err == nil:
		return true, nil
	case badLogin(err):
		return false, nil
	case errors.As(err, &ce):
		return false, err
	default:
		return false, fmt.Errorf("can't reach ClickHouse; check that it runs and that %s is right: %w", urlSetting, err)
	}
}

// existing are the logins ClickHouse has.
func existing(ctx context.Context, admin *client, logins []loginSetup) ([]loginSetup, error) {
	var have []string
	err := admin.query(ctx, "SELECT name FROM system.users", nil, func(line []byte) error {
		var row struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return err
		}
		have = append(have, row.Name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []loginSetup
	for _, l := range logins {
		if slices.Contains(have, l.name) {
			out = append(out, l)
		}
	}
	return out, nil
}

// publicAddress is the address ClickHouse sees us at when it is outside the
// private networks users.xml lists, or "".
func publicAddress(ctx context.Context, admin *client) string {
	var from string
	_ = admin.query(ctx, "SELECT toString(address) AS address FROM system.processes WHERE query_id = queryID()", nil, func(line []byte) error {
		var row struct {
			Address string `json:"address"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return err
		}
		from = row.Address
		return nil
	})
	addr, err := netip.ParseAddr(from)
	if err != nil {
		return ""
	}
	if addr = addr.Unmap(); addr.IsPrivate() || addr.IsLoopback() {
		return ""
	}
	return addr.String()
}

// badLogin reports whether err is ClickHouse refusing a user name and password.
func badLogin(err error) bool {
	var ce *Error
	return errors.As(err, &ce) && (ce.Status == http.StatusUnauthorized ||
		strings.Contains(ce.Message, "AUTHENTICATION_FAILED") || strings.Contains(ce.Message, "REQUIRED_PASSWORD"))
}

// adminError says what is wrong with the admin login when err is about it.
func adminError(err error) error {
	var ce *Error
	switch {
	case badLogin(err):
		return fmt.Errorf("clickhouse: ClickHouse refused the admin login: check %s", adminSetting)
	case errors.As(err, &ce) && strings.Contains(ce.Message, "ACCESS_DENIED"):
		return fmt.Errorf("clickhouse: the admin login may not create our logins; use one that may create users and grant them access: %w", err)
	}
	return err
}

// loginNames lists the logins' names.
func loginNames(logins []loginSetup) string {
	names := make([]string, len(logins))
	for i, l := range logins {
		names[i] = l.name
	}
	return strings.Join(names, ", ")
}
