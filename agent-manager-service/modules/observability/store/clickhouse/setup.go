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
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
)

const setupSQLHeader = `-- Written by ` + "`amp-observability init`" + ` from users.xml, for your own ClickHouse:
-- the logins, hosts, profile and grants of the bundled users file, with each
-- password as its SHA-256 hash. Apply it as an admin; it is safe to rerun.
-- Each login is left on no quota, as users.xml's default quota limits nothing.
`

// xmlElement is any element of a users file.
type xmlElement struct {
	XMLName  xml.Name
	Text     string       `xml:",chardata"`
	Elements []xmlElement `xml:",any"`
}

// sqlWord is a value written into the SQL as is: a number, an address or a hash.
var sqlWord = regexp.MustCompile(`^[0-9A-Za-z_.:/-]+$`)

// sqlName is a profile, login or setting name.
var sqlName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sqlNumber is a setting value written unquoted.
var sqlNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// usersSetup is a users file's profiles and logins, as SQL.
type usersSetup struct {
	profiles []profileSetup
	logins   []loginSetup
}

// profileSetup is a profile's name and its settings as SQL.
type profileSetup struct{ name, settings string }

// loginSetup is one login: its password's hash, its hosts as SQL, its profile
// and its grants without their TO.
type loginSetup struct {
	name, hash, profile string
	hosts, grants       []string
}

// createUser is the login's CREATE USER, which create starts.
func (l loginSetup) createUser(create string) string {
	return fmt.Sprintf("%s %s IDENTIFIED WITH sha256_hash BY '%s' HOST %s SETTINGS PROFILE '%s'",
		create, l.name, l.hash, strings.Join(l.hosts, ", "), l.profile)
}

// SetupSQL is SQL that creates UsersFile's profiles and logins on a ClickHouse
// the operator runs, with the same password hashes, hosts, profiles and grants.
func SetupSQL(database string, passwords map[string]string) ([]byte, error) {
	file, err := UsersFile(database, passwords)
	if err != nil {
		return nil, err
	}
	return setupSQL(file)
}

// setupSQL is the SQL for the users file file.
func setupSQL(file []byte) ([]byte, error) {
	setup, err := readUsers(file)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(setupSQLHeader)
	for _, p := range setup.profiles {
		fmt.Fprintf(&out, "CREATE SETTINGS PROFILE OR REPLACE %s SETTINGS %s;\n", p.name, p.settings)
	}
	for _, l := range setup.logins {
		fmt.Fprintf(&out, "%s;\n", l.createUser("CREATE USER OR REPLACE"))
		for _, g := range l.grants {
			fmt.Fprintf(&out, "%s TO %s;\n", g, l.name)
		}
	}
	return out.Bytes(), nil
}

// readUsers reads the users file file.
func readUsers(file []byte) (usersSetup, error) {
	var setup usersSetup
	var root xmlElement
	if err := xml.Unmarshal(file, &root); err != nil {
		return setup, fmt.Errorf("clickhouse: users file: %w", err)
	}
	for _, section := range root.Elements {
		for _, el := range section.Elements {
			switch section.XMLName.Local {
			case "profiles":
				p, err := parseProfile(el)
				if err != nil {
					return setup, fmt.Errorf("clickhouse: %w", err)
				}
				setup.profiles = append(setup.profiles, p)
			case "users":
				l, err := parseLogin(el)
				if err != nil {
					return setup, fmt.Errorf("clickhouse: %w", err)
				}
				setup.logins = append(setup.logins, l)
			default:
				return setup, fmt.Errorf("clickhouse: users.xml's <%s> has no SQL form", section.XMLName.Local)
			}
		}
	}
	return setup, nil
}

// parseProfile reads profile p.
func parseProfile(p xmlElement) (profileSetup, error) {
	var none profileSetup
	if !sqlName.MatchString(p.XMLName.Local) {
		return none, fmt.Errorf("profile name %q has no SQL form", p.XMLName.Local)
	}
	limits := map[string]string{}
	var limited, settings []string
	for _, s := range p.Elements {
		if s.XMLName.Local != "constraints" {
			continue
		}
		for _, c := range s.Elements {
			if !sqlName.MatchString(c.XMLName.Local) {
				return none, fmt.Errorf("profile %s: constraint %q has no SQL form", p.XMLName.Local, c.XMLName.Local)
			}
			var limit []string
			for _, b := range c.Elements {
				if b.XMLName.Local != "min" && b.XMLName.Local != "max" {
					return none, fmt.Errorf("profile %s: constraint <%s> has no SQL form", p.XMLName.Local, b.XMLName.Local)
				}
				v, err := settingValue(b.Text)
				if err != nil {
					return none, err
				}
				limit = append(limit, strings.ToUpper(b.XMLName.Local)+" "+v)
			}
			limits[c.XMLName.Local] = strings.Join(limit, " ")
			limited = append(limited, c.XMLName.Local)
		}
	}
	for _, s := range p.Elements {
		name := s.XMLName.Local
		if name == "constraints" {
			continue
		}
		if !sqlName.MatchString(name) {
			return none, fmt.Errorf("profile %s: setting %q has no SQL form", p.XMLName.Local, name)
		}
		v, err := settingValue(s.Text)
		if err != nil {
			return none, err
		}
		setting := name + " = " + v
		if l, ok := limits[name]; ok {
			setting += " " + l
			delete(limits, name)
		}
		settings = append(settings, setting)
	}
	for _, name := range limited {
		if l, ok := limits[name]; ok {
			settings = append(settings, name+" "+l)
		}
	}
	return profileSetup{name: p.XMLName.Local, settings: strings.Join(settings, ", ")}, nil
}

// parseLogin reads login u.
func parseLogin(u xmlElement) (loginSetup, error) {
	l := loginSetup{name: u.XMLName.Local}
	if !sqlName.MatchString(l.name) {
		return l, fmt.Errorf("user name %q has no SQL form", l.name)
	}
	for _, el := range u.Elements {
		text := strings.TrimSpace(el.Text)
		switch el.XMLName.Local {
		case "password_sha256_hex":
			l.hash = text
		case "profile":
			l.profile = text
		case "quota":
			if text != "default" {
				return l, fmt.Errorf("user %s: quota %q has no SQL form", l.name, text)
			}
		case "networks":
			for _, n := range el.Elements {
				ip := strings.TrimSpace(n.Text)
				if n.XMLName.Local != "ip" || !sqlWord.MatchString(ip) {
					return l, fmt.Errorf("user %s: network <%s>%s has no SQL form", l.name, n.XMLName.Local, ip)
				}
				l.hosts = append(l.hosts, ipHost(ip))
			}
		case "grants":
			for _, q := range el.Elements {
				g := strings.TrimSpace(q.Text)
				if q.XMLName.Local != "query" || !strings.HasPrefix(g, "GRANT ") || strings.ContainsAny(g, ";'\"`") || strings.Contains(g, " TO ") {
					return l, fmt.Errorf("user %s: grant %q has no SQL form", l.name, g)
				}
				l.grants = append(l.grants, g)
			}
		default:
			return l, fmt.Errorf("user %s: <%s> has no SQL form", l.name, el.XMLName.Local)
		}
	}
	if !sqlWord.MatchString(l.hash) || !sqlName.MatchString(l.profile) || len(l.hosts) == 0 {
		return l, fmt.Errorf("user %s needs a password hash, a profile and networks", l.name)
	}
	return l, nil
}

// ipHost is an address or network a login is allowed from, as SQL.
func ipHost(ip string) string { return "IP '" + ip + "'" }

// settingValue is a profile setting's value as SQL.
func settingValue(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if sqlNumber.MatchString(v) {
		return v, nil
	}
	if !sqlWord.MatchString(v) {
		return "", fmt.Errorf("setting value %q has no SQL form", v)
	}
	return "'" + v + "'", nil
}
