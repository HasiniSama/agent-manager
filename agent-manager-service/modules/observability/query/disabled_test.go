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
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/query/querytest"
)

// answer sets what the fake core answers next.
type answer func(f *fakeCore)

// answers sets the heartbeat's and the internal routes' status and code.
func answers(beat int, beatCode string, call int, callCode string) answer {
	return func(f *fakeCore) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.beatStatus, f.beatError, f.callStatus, f.callError = beat, beatCode, call, callCode
	}
}

// beatRefused refuses the heartbeat with code.
func beatRefused(code string) answer {
	return answers(http.StatusUnauthorized, code, http.StatusOK, "")
}

// keysRefused accepts the heartbeat and refuses the keys fetch with code.
func keysRefused(code string) answer {
	return answers(http.StatusOK, "", http.StatusUnauthorized, code)
}

// accepted accepts the heartbeat and the keys fetch.
var accepted = answers(http.StatusOK, "", http.StatusOK, "")

// offCase is a key fetcher whose keys file holds core's key, as the fake core
// serves it.
type offCase struct {
	f      *fakeCore
	s      *Session
	logs   *lockedBuffer
	kf     *KeyFetcher
	keys   *Keys
	path   string
	core   querytest.Signer
	served []byte
}

func newOffCase(t *testing.T) *offCase {
	t.Helper()
	c := &offCase{core: querytest.NewSigner(t, "k1")}
	c.f, c.s, c.logs = keysSession(t)
	c.keys, c.path = loadKeys(t, c.core)
	c.served = querytest.KeySet(t, c.core)
	c.f.serve(c.served, nil)
	c.kf = newKeyFetcher(t, c.s, c.keys)
	return c
}

// step heartbeats once and hands the answer to the key fetcher, as Run does.
func (c *offCase) step(a answer) {
	if a != nil {
		a(c.f)
	}
	ctx := context.Background()
	c.kf.AfterBeat(ctx, c.s.beat(ctx))
}

// disabled reports whether the keys file holds the disabled key set and the
// keys in use refuse a read token signed by the core's key.
func (c *offCase) disabled(t *testing.T) bool {
	t.Helper()
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(readFile(t, c.path), &set); err != nil {
		t.Fatal(err)
	}
	inFile := len(set.Keys) == 1 && set.Keys[0].Kid == disabledKid
	if inFile == verifies(t, c.keys, c.core) {
		t.Fatalf("the keys file (disabled set: %v) and the keys in use (core's key accepted: %v) disagree", inFile, !inFile)
	}
	return inFile
}

// TestTwoRefusalsInARowSwitchToTheDisabledKeySet: two module_inactive or
// invalid_credential answers in a row, from the heartbeat or the keys route,
// switch the keys file and the keys in use to the disabled key set; one, or
// two with anything else between them, or other codes, don't.
func TestTwoRefusalsInARowSwitchToTheDisabledKeySet(t *testing.T) {
	const inactive, unknown = obsproto.ModuleInactive, obsproto.CredentialRefused
	for name, tc := range map[string]struct {
		answers []answer
		off     bool
	}{
		"one refusal":                          {[]answer{beatRefused(inactive)}, false},
		"two heartbeats, module inactive":      {[]answer{beatRefused(inactive), beatRefused(inactive)}, true},
		"two heartbeats, credential unknown":   {[]answer{beatRefused(unknown), beatRefused(unknown)}, true},
		"a mix of codes":                       {[]answer{beatRefused(unknown), beatRefused(inactive)}, true},
		"the keys route, then the heartbeat":   {[]answer{keysRefused(inactive), beatRefused(inactive)}, true},
		"the keys route's credential refusal":  {[]answer{keysRefused(unknown), beatRefused(unknown)}, true},
		"a refusal, a failure, a refusal":      {[]answer{beatRefused(inactive), answers(http.StatusInternalServerError, "unavailable", http.StatusOK, ""), beatRefused(inactive)}, false},
		"a refusal, a good fetch, a refusal":   {[]answer{beatRefused(inactive), accepted, beatRefused(inactive)}, false},
		"another 401 code":                     {[]answer{beatRefused("invalid_token"), beatRefused("invalid_token")}, false},
		"a 401 with no code":                   {[]answer{beatRefused(""), beatRefused("")}, false},
		"the keys route's other 401, then one": {[]answer{keysRefused("invalid_token"), beatRefused(inactive)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newOffCase(t)
			c.step(accepted)
			checked := c.keys.checkedAt()
			for _, a := range tc.answers {
				c.step(a)
			}
			if got := c.disabled(t); got != tc.off {
				t.Errorf("disabled key set in use = %v, want %v", got, tc.off)
			}
			if tc.off && !c.keys.checkedAt().Equal(checked) {
				t.Error("the disabled key set counted as a good fetch")
			}
		})
	}
}

// TestFailuresKeepTheKeysFile: no failure, at the heartbeat or the keys
// route, counts as a refusal or changes the keys file, whether it holds the
// core's keys or the disabled key set; the first good fetch writes the core's
// keys back.
func TestFailuresKeepTheKeysFile(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	slow := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	status := func(beat int, beatCode string, call int, callCode string) func(*offCase) func() {
		return func(c *offCase) func() { answers(beat, beatCode, call, callCode)(c.f); return func() {} }
	}
	heartbeatAt := func(url string) func(*offCase) func() {
		return func(c *offCase) func() {
			hb := c.s.heartbeatURL
			c.s.heartbeatURL = url
			return func() { c.s.heartbeatURL = hb }
		}
	}
	keysAt := func(endpoints func(*offCase) map[string]string) func(*offCase) func() {
		return func(c *offCase) func() {
			accepted(c.f)
			c.f.serve(c.served, endpoints(c))
			return func() { c.f.serve(c.served, nil) }
		}
	}
	for name, fail := range map[string]func(*offCase) func(){
		"amp-api unreachable": heartbeatAt("https://127.0.0.1:1/hb"),
		"a TLS error":         heartbeatAt(strings.Replace(plain.URL, "http://", "https://", 1) + "/hb"),
		"a timeout": func(c *offCase) func() {
			undo := heartbeatAt(slow.URL + "/hb")(c)
			c.s.client.Timeout = 100 * time.Millisecond
			return func() { undo(); c.s.client.Timeout = coreTimeout }
		},
		"heartbeat 500 unavailable":         status(http.StatusInternalServerError, "unavailable", http.StatusOK, ""),
		"heartbeat 503":                     status(http.StatusServiceUnavailable, "unavailable", http.StatusOK, ""),
		"heartbeat 400":                     status(http.StatusBadRequest, "invalid_request", http.StatusOK, ""),
		"heartbeat 403":                     status(http.StatusForbidden, "insufficient_scope", http.StatusOK, ""),
		"heartbeat 409":                     status(http.StatusConflict, "unsupported_protocol", http.StatusOK, ""),
		"heartbeat 401 invalid_token":       status(http.StatusUnauthorized, "invalid_token", http.StatusOK, ""),
		"heartbeat 503 module_inactive":     status(http.StatusServiceUnavailable, obsproto.ModuleInactive, http.StatusOK, ""),
		"keys route 500 module_inactive":    status(http.StatusOK, "", http.StatusInternalServerError, obsproto.ModuleInactive),
		"keys route 403 invalid_credential": status(http.StatusOK, "", http.StatusForbidden, obsproto.CredentialRefused),
		"keys route 500":                    status(http.StatusOK, "", http.StatusInternalServerError, "unavailable"),
		"keys route 401 invalid_token":      status(http.StatusOK, "", http.StatusUnauthorized, "invalid_token"),
		"keys route 403 insufficient_scope": status(http.StatusOK, "", http.StatusForbidden, "insufficient_scope"),
		"no keys endpoint": keysAt(func(c *offCase) map[string]string {
			return map[string]string{obsproto.EndpointReport: c.f.srv.URL + "/report"}
		}),
		"keys endpoint unreachable": keysAt(func(*offCase) map[string]string {
			return map[string]string{obsproto.EndpointKeys: "https://127.0.0.1:1/keys"}
		}),
		"an invalid key set": func(c *offCase) func() {
			accepted(c.f)
			c.f.serve([]byte(`{"keys":[]}`), nil)
			return func() { c.f.serve(c.served, nil) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newOffCase(t)
			c.step(accepted)

			c.step(beatRefused(obsproto.ModuleInactive))
			undo := fail(c)
			c.step(nil)
			undo()
			c.step(beatRefused(obsproto.ModuleInactive))
			if c.disabled(t) || !bytes.Equal(readFile(t, c.path), c.served) {
				t.Fatal("a refusal, the failure and a refusal changed the core's keys")
			}

			c.step(beatRefused(obsproto.ModuleInactive))
			if !c.disabled(t) {
				t.Fatal("two refusals in a row didn't switch to the disabled key set")
			}
			off := readFile(t, c.path)
			undo = fail(c)
			c.step(nil)
			c.step(nil)
			undo()
			if !c.disabled(t) || !bytes.Equal(readFile(t, c.path), off) {
				t.Fatal("the failure changed the disabled key set")
			}

			c.step(accepted)
			if c.disabled(t) || !bytes.Equal(readFile(t, c.path), c.served) {
				t.Error("the first good fetch didn't write the core's keys back")
			}
		})
	}
}

// TestDisabledKeySetHoldsOnlyAPublicKey: the disabled key set is one new RSA
// public key of at least 2048 bits, exponent 65537, with no private part,
// that parseKeySet accepts.
func TestDisabledKeySetHoldsOnlyAPublicKey(t *testing.T) {
	a, err := newDisabledKeySet()
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(a.raw, &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("%s: want a JWK Set of one key (%v)", a.raw, err)
	}
	k := set.Keys[0]
	names := make([]string, 0, len(k))
	for name := range k {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"alg", "e", "kid", "kty", "n", "use"}; !slices.Equal(names, want) {
		t.Errorf("the key holds %v, want only %v", names, want)
	}
	if k["kty"] != "RSA" || k["kid"] != disabledKid || k["use"] != "sig" || k["alg"] != "RS256" || k["e"] != "AQAB" {
		t.Errorf("key = %v", k)
	}
	n, err := base64.RawURLEncoding.DecodeString(k["n"])
	if err != nil || new(big.Int).SetBytes(n).BitLen() < minKeyBits {
		t.Errorf("n is not a modulus of at least %d bits (%v)", minKeyBits, err)
	}
	parsed, err := parseKeySet(a.raw)
	if err != nil || len(parsed) != 1 || parsed[disabledKid] == nil || len(a.keys) != 1 || a.keys[disabledKid] == nil {
		t.Errorf("parseKeySet = %v, %v; want the one key", parsed, err)
	}
	b, err := newDisabledKeySet()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a.raw, b.raw) {
		t.Error("two disabled key sets share a key")
	}
}

// TestStartWritesTheDisabledKeySetAfterTwoRefusals: with no keys file, two
// refused heartbeats write the disabled key set, mode 0644, and Start
// returns it, so the service listens, reporting the keys' age from start; the
// module back on brings the core's keys.
func TestStartWritesTheDisabledKeySetAfterTwoRefusals(t *testing.T) {
	core := querytest.NewSigner(t, "k1")
	f, s, logs := keysSession(t)
	beatRefused(obsproto.ModuleInactive)(f)
	served := querytest.KeySet(t, core)
	f.serve(served, nil)
	path := filepath.Join(t.TempDir(), "jwks.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	done := make(chan *Keys, 1)
	go func() {
		keys, _ := s.Start(ctx, path)
		done <- keys
	}()
	var keys *Keys
	select {
	case keys = <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("Start didn't return after refused heartbeats:\n%s", logs.String())
	}
	if keys == nil || verifies(t, keys, core) {
		t.Fatal("Start returned no keys, or keys that accept the core's")
	}
	if _, ok := keys.key(disabledKid); !ok {
		t.Error("the keys in use aren't the disabled key set")
	}
	if age := NewReporter(s, "memory", nil, keys, s.log).report(ctx).KeysFileAgeSeconds; age > int64(time.Since(started).Seconds())+1 {
		t.Errorf("the report's keys age = %d s, want no more than since start", age)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("keys file: %v, %v; want mode 0644", info, err)
	}
	if _, err := parseKeySet(readFile(t, path)); err != nil || !strings.Contains(string(readFile(t, path)), disabledKid) {
		t.Errorf("keys file = %s, want the disabled key set (%v)", readFile(t, path), err)
	}

	accepted(f)
	deadline := time.Now().Add(15 * time.Second)
	for !bytes.Equal(readFile(t, path), served) {
		if time.Now().After(deadline) {
			t.Fatalf("the core's keys weren't written back:\n%s", logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !verifies(t, keys, core) {
		t.Error("the core's keys aren't in use")
	}
}

// TestSwitchingLogsOncePerChange: switching to the disabled key set is
// logged once, naming the code, and again only when the code changes, with
// the fix for an unknown credential; switching back is logged once. No line
// holds the credential or the token.
func TestSwitchingLogsOncePerChange(t *testing.T) {
	const (
		switched = "switched to the disabled key set"
		back     = "amp-api accepts observability-query again"
	)
	c := newOffCase(t)
	c.step(accepted)
	lines := func(s string) []string {
		var out []string
		for _, l := range strings.Split(c.logs.String(), "\n") {
			if strings.Contains(l, s) {
				out = append(out, l)
			}
		}
		return out
	}

	c.step(keysRefused(obsproto.ModuleInactive))
	for range 4 {
		c.step(beatRefused(obsproto.ModuleInactive))
	}
	got := lines(switched)
	if len(got) != 1 || !strings.Contains(got[0], `"code":"module_inactive"`) || strings.Contains(got[0], credentialFix) {
		t.Fatalf("module inactive: logged %q, want one line naming module_inactive", got)
	}

	for range 3 {
		c.step(beatRefused(obsproto.CredentialRefused))
	}
	got = lines(switched)
	if len(got) != 2 || !strings.Contains(got[1], `"code":"invalid_credential"`) || !strings.Contains(got[1], credentialFix) {
		t.Fatalf("credential unknown: logged %q, want a second line naming invalid_credential and the fix", got)
	}

	for range 3 {
		c.step(accepted)
	}
	if n := len(lines(back)); n != 1 {
		t.Errorf("switching back logged %d times, want once:\n%s", n, c.logs.String())
	}
	for _, other := range []string{"wrote amp-api's public keys to the keys file", "fetching amp-api's public keys again"} {
		if n := len(lines(other)); n != 0 {
			t.Errorf("switching back also logged %q %d times", other, n)
		}
	}
	if strings.Contains(c.logs.String(), testCredential) || strings.Contains(c.logs.String(), "workload-token") {
		t.Errorf("logged the credential or the token:\n%s", c.logs.String())
	}
}
