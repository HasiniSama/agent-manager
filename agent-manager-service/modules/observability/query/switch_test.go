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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/query/querytest"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/store/memory"
)

// within bounds what the tests wait for.
const within = 5 * time.Second

// eventually waits for ok.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

// disabledFile reports whether the keys file at path is the disabled key set.
func disabledFile(t *testing.T, path string) bool {
	t.Helper()
	keys, err := parseKeySet(readFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return len(keys) == 1 && keys[disabledKid] != nil
}

// TestTwoRefusalsInARowTurnItOff: two heartbeats in a row the core refuses
// with module_inactive turn the switch off; one, two with anything between
// them, or any other failure, a refused credential among them, don't.
func TestTwoRefusalsInARowTurnItOff(t *testing.T) {
	inactive, unknown := &refusal{code: obsproto.ModuleInactive}, &refusal{code: obsproto.CredentialRefused}
	down := errors.New("calling the core: connection refused")
	for name, tc := range map[string]struct {
		beats []error
		off   bool
	}{
		"one refusal":                  {[]error{inactive}, false},
		"module inactive twice":        {[]error{inactive, inactive}, true},
		"credential unknown":           {[]error{unknown, unknown, unknown}, false},
		"a credential unknown between": {[]error{inactive, unknown, inactive}, false},
		"credential unknown once off":  {[]error{inactive, inactive, unknown}, true},
		"a failure between":            {[]error{inactive, down, inactive}, false},
		"a good heartbeat between":     {[]error{inactive, nil, inactive}, false},
		"amp-api down":                 {[]error{down, down, down}, false},
		"another 401":                  {[]error{&refusal{code: "invalid_token"}, &refusal{code: "invalid_token"}}, false},
		"a 401 with no code":           {[]error{&refusal{}, &refusal{}}, false},
		"amp-api down once it is off":  {[]error{inactive, inactive, down, down}, true},
		"a heartbeat alone":            {[]error{inactive, inactive, nil}, true},
	} {
		t.Run(name, func(t *testing.T) {
			sw := NewSwitch(slog.New(slog.DiscardHandler))
			for _, err := range tc.beats {
				sw.heard(err)
			}
			if sw.Off() != tc.off {
				t.Errorf("off = %v, want %v", sw.Off(), tc.off)
			}
			sw.told(false)
			if sw.Off() {
				t.Error("still off once the core took a report")
			}
		})
	}
}

// TestTheSessionTurnsItOffAndTheReporterOn: heartbeats refused with the module
// off turn the switch off, and the first report the core takes turns it on.
func TestTheSessionTurnsItOffAndTheReporterOn(t *testing.T) {
	f, s, _ := newFakeCore(t)
	f.set(http.StatusUnauthorized, http.StatusOK)
	sw := NewSwitch(slog.New(slog.DiscardHandler))
	keys, _ := loadKeys(t, querytest.NewSigner(t, "k1"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, sw)
	go NewReporter(s, "memory", memory.New(), keys, sw, slog.New(slog.DiscardHandler)).Run(ctx)
	eventually(t, "off after refused heartbeats", sw.Off)
	f.set(http.StatusOK, http.StatusOK)
	eventually(t, "on once the core answers", func() bool { return !sw.Off() })
}

// TestTheReporterTurnsItAsAnAdminDid: the core's answer to a report turns the
// switch off and on, and it stays as it is while the core doesn't answer.
func TestTheReporterTurnsItAsAnAdminDid(t *testing.T) {
	f, s, _ := newFakeCore(t)
	f.off = true
	log, logs := jsonLog()
	sw := NewSwitch(log)
	keys, _ := loadKeys(t, querytest.NewSigner(t, "k1"))
	if err := s.beat(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := NewReporter(s, "memory", memory.New(), keys, sw, log)
	report := func() {
		ctx, cancel := context.WithCancel(context.Background())
		f.mu.Lock()
		n := len(f.reports)
		f.mu.Unlock()
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		eventually(t, "a report", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.reports) > n })
		time.Sleep(50 * time.Millisecond)
		cancel()
		<-done
	}
	report()
	if !sw.Off() || !strings.Contains(logs.String(), "an admin turned observability off") {
		t.Fatalf("not off, though the core said so:\n%s", logs.String())
	}
	// amp-api is down: no heartbeat or report gets an answer.
	f.set(http.StatusInternalServerError, http.StatusInternalServerError)
	for range 3 {
		sw.heard(s.beat(context.Background()))
	}
	if !sw.Off() {
		t.Error("on, though amp-api is down")
	}
	f.set(http.StatusOK, http.StatusOK)
	f.mu.Lock()
	f.off = false
	f.mu.Unlock()
	if err := s.beat(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !sw.Off() {
		t.Error("a heartbeat alone turned it on")
	}
	report()
	if sw.Off() {
		t.Error("still off, though the core says it is on")
	}
}

// TestTheKeysFileFollowsTheSwitch: turning the switch off replaces the keys
// file and the keys in use with the disabled key set at once, and downloads
// don't bring the core's keys back until it is turned on.
func TestTheKeysFileFollowsTheSwitch(t *testing.T) {
	signer := querytest.NewSigner(t, "k1")
	core := newKeyServer(t, querytest.KeySet(t, signer))
	log, logs := jsonLog()
	sw := NewSwitch(log)
	path := filepath.Join(t.TempDir(), "jwks.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	keys, ok := StartKeys(ctx, core.URL, path, sw, log)
	if !ok || disabledFile(t, path) || !verifies(t, keys, signer) {
		t.Fatal("the core's keys aren't in use at start")
	}

	refuse := &refusal{code: obsproto.ModuleInactive}
	sw.heard(refuse)
	sw.heard(refuse)
	eventually(t, "the disabled key set", func() bool { return disabledFile(t, path) })
	eventually(t, "the core's key refused", func() bool { return !verifies(t, keys, signer) })
	off := readFile(t, path)
	f := newKeyFetcher("amp-api", core.URL, keysInterval, keys, log)
	f.sw = sw
	for range 3 {
		f.Fetch(ctx)
	}
	if !bytes.Equal(readFile(t, path), off) {
		t.Error("a download while off changed the keys file")
	}

	sw.told(false)
	eventually(t, "the core's keys back", func() bool { return !disabledFile(t, path) })
	eventually(t, "the core's key accepted", func() bool { return verifies(t, keys, signer) })
	for line, want := range map[string]int{"the observability module is off": 1, "observability is on": 1} {
		if n := strings.Count(logs.String(), line); n != want {
			t.Errorf("logged %q %d times, want %d:\n%s", line, n, want, logs.String())
		}
	}
}

// TestTurnedOffDuringADownload: keys whose download started before the switch
// was turned off aren't stored.
func TestTurnedOffDuringADownload(t *testing.T) {
	old, rotated := querytest.NewSigner(t, "k1"), querytest.NewSigner(t, "k2")
	log, _ := jsonLog()
	sw := NewSwitch(log)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sw.wasOff()
		_, _ = w.Write(querytest.KeySet(t, rotated))
	}))
	t.Cleanup(core.Close)
	keys, _ := loadKeys(t, old)
	f := newKeyFetcher("amp-api", core.URL, keysInterval, keys, log)
	f.sw = sw
	f.Fetch(context.Background())
	if verifies(t, keys, rotated) {
		t.Error("the keys downloaded while it was turned off are in use")
	}
	f.Fetch(context.Background())
	if verifies(t, keys, old) {
		t.Error("the old keys are still in use")
	}
}

// TestOffLastsThroughARestart: a keys file that holds the disabled key set
// keeps observability off from the start, whether or not amp-api's keys can be
// downloaded, until amp-api says it is on.
func TestOffLastsThroughARestart(t *testing.T) {
	signer := querytest.NewSigner(t, "k1")
	core := newKeyServer(t, querytest.KeySet(t, signer))
	disabled, err := newDisabledKeys()
	if err != nil {
		t.Fatal(err)
	}
	for name, url := range map[string]string{"amp-api up": core.URL, "amp-api down": "http://127.0.0.1:1/jwks.json"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "jwks.json")
			if _, err := NewKeys(path).store(disabled, time.Now()); err != nil {
				t.Fatal(err)
			}
			log, _ := jsonLog()
			sw := NewSwitch(log)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			keys, ok := StartKeys(ctx, url, path, sw, log)
			if !ok || !sw.Off() {
				t.Fatal("not off at start, or waiting for amp-api")
			}
			time.Sleep(100 * time.Millisecond)
			sw.heard(nil)
			if !sw.Off() || !disabledFile(t, path) || verifies(t, keys, signer) {
				t.Fatal("on before amp-api said so")
			}
		})
	}
}

// TestOffWithNoKeysFileServes: with no keys file, off writes the disabled key
// set, mode 0644, so amp-observer listens and refuses.
func TestOffWithNoKeysFileServes(t *testing.T) {
	log, _ := jsonLog()
	sw := NewSwitch(log)
	sw.wasOff()
	path := filepath.Join(t.TempDir(), "jwks.json")
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	if _, ok := StartKeys(ctx, "http://127.0.0.1:1/jwks.json", path, sw, log); !ok || !disabledFile(t, path) {
		t.Error("StartKeys waited for amp-api, or wrote no disabled key set")
	}
}

// TestOffRefusesReads: while off a good token reads nothing and gets 503, also
// when an identity provider's keys, which stay as they are, check it.
func TestOffRefusesReads(t *testing.T) {
	signer := querytest.NewSigner(t, "idp-1")
	keys, _ := loadKeys(t, signer)
	sw := NewSwitch(slog.New(slog.DiscardHandler))
	srv := NewServer(memory.New(), fileLogin(keys), nil, sw, slog.New(slog.DiscardHandler))
	srv.now = func() time.Time { return testNow }
	read := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet,
			"/traces?projectId=p&agentId=a&startTime=2026-11-02T11:00:00Z&endTime=2026-11-02T12:00:00Z", nil)
		req.Header.Set("Authorization", "Bearer "+userToken(t, signer, "acme"))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	if rec := read(); rec.Code != http.StatusOK {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	sw.wasOff()
	if rec := read(); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "observability is off") {
		t.Errorf("off: %d %s, want 503", rec.Code, rec.Body)
	}
	sw.told(false)
	if rec := read(); rec.Code != http.StatusOK {
		t.Errorf("on again: %d %s", rec.Code, rec.Body)
	}
}

// TestDisabledKeysHoldOnlyAPublicKey: the disabled key set is one new RSA
// public key of at least 2048 bits, with no private part.
func TestDisabledKeysHoldOnlyAPublicKey(t *testing.T) {
	var raws [2][]byte
	for i := range raws {
		keys, err := newDisabledKeys()
		if err != nil {
			t.Fatal(err)
		}
		if raws[i], err = encodeKeySet(keys); err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Equal(raws[0], raws[1]) {
		t.Error("two disabled key sets share a key")
	}
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(raws[0], &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("%s: want a JWK Set of one key (%v)", raws[0], err)
	}
	var names []string
	for name := range set.Keys[0] {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"alg", "e", "kid", "kty", "n", "use"}; !slices.Equal(names, want) {
		t.Errorf("the key holds %v, want only %v", names, want)
	}
	if keys, err := parseKeySet(raws[0]); err != nil || len(keys) != 1 || keys[disabledKid] == nil {
		t.Errorf("parseKeySet = %v, %v; want the one key", keys, err)
	}
}
