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
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

// fetchState is where the key fetches stand; the fetcher logs each change.
type fetchState int

const (
	fetchGood fetchState = iota
	fetchNoEndpoint
	fetchRefused
	fetchFailed
	fetchInvalid
	fetchUnwritable
)

const (
	// refusalsToSwitch is how many module_inactive or invalid_credential
	// answers in a row switch to the disabled key set.
	refusalsToSwitch = 2
	// disabledKid is the disabled key set's one key.
	disabledKid = "observability-disabled"
	// credentialFix mints observability-query's credential again.
	credentialFix = "docker compose up -d observability-credential && docker compose restart observability-query"
)

// KeyFetcher keeps the keys file the collector and observability-query read
// current with the core's public keys. While the core says the module is
// off, or doesn't know observability-query's credential, it puts the disabled
// key set in their place, so every token is refused.
type KeyFetcher struct {
	session  *Session
	keys     *Keys
	disabled keySet
	log      *slog.Logger
	now      func() time.Time
	state    fetchState
	// refusals counts the core's module_inactive and invalid_credential
	// answers in a row.
	refusals int
	// off is the code that switched to the disabled key set, while in use.
	off string
}

// keySet is a JWK Set as written and as read.
type keySet struct {
	raw  []byte
	keys map[string]*rsa.PublicKey
}

// NewKeyFetcher fetches the core's public keys through session into keys,
// with a disabled key set made for it.
func NewKeyFetcher(session *Session, keys *Keys, log *slog.Logger) (*KeyFetcher, error) {
	disabled, err := newDisabledKeySet()
	if err != nil {
		return nil, err
	}
	return &KeyFetcher{session: session, keys: keys, disabled: disabled, log: log, now: time.Now}, nil
}

// newDisabledKeySet is a JWK Set of one new RSA public key whose private key
// is dropped at once, so it verifies no token.
func newDisabledKeySet() (keySet, error) {
	k, err := rsa.GenerateKey(rand.Reader, minKeyBits)
	if err != nil {
		return keySet{}, fmt.Errorf("the disabled key set: %w", err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	raw, err := json.Marshal(map[string][]map[string]string{"keys": {{
		"kty": "RSA", "kid": disabledKid, "use": "sig", "alg": "RS256",
		"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes()),
	}}})
	if err != nil {
		return keySet{}, fmt.Errorf("the disabled key set: %w", err)
	}
	keys, err := parseKeySet(raw)
	if err != nil {
		return keySet{}, fmt.Errorf("the disabled key set: %w", err)
	}
	return keySet{raw: raw, keys: keys}, nil
}

// Start runs the session until ctx ends, fetching the core's public keys
// into the keys file at path after each heartbeat. It returns the keys once
// they hold a set: at once from a good file, otherwise after the first good
// fetch or the switch to the disabled key set, so a service with no keys
// never listens. It fails when ctx ends first.
func (s *Session) Start(ctx context.Context, path string) (*Keys, error) {
	keys, err := LoadKeys(path)
	if err != nil {
		s.log.Warn("observability-query: no good keys file yet; waiting for amp-api's public keys before serving", "error", err)
		keys = NewKeys(path)
	}
	f, err := NewKeyFetcher(s, keys, s.log)
	if err != nil {
		return nil, err
	}
	go s.Run(ctx, f.AfterBeat)
	select {
	case <-keys.Ready():
		return keys, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// AfterBeat counts a heartbeat's answer and, when the core answered with a
// token, fetches its public keys. Run it from one goroutine.
func (f *KeyFetcher) AfterBeat(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	f.tally(err)
	if err == nil {
		f.Fetch(ctx)
	}
}

// Fetch fetches the core's public keys once and, when they are a good set,
// makes them the keys file and the keys in use. A refusal counts toward the
// disabled key set; any other failure keeps the keys file as it is. Run it
// after each heartbeat the core answers, from one goroutine.
func (f *KeyFetcher) Fetch(ctx context.Context) {
	var raw json.RawMessage
	err := f.session.Call(ctx, obsproto.EndpointKeys, struct{}{}, &raw)
	if ctx.Err() != nil {
		return
	}
	f.tally(err)
	switch {
	case errors.Is(err, errNoEndpoint):
		f.enter(fetchNoEndpoint, nil)
		return
	case errors.Is(err, errStandBy):
		f.enter(fetchRefused, nil)
		return
	case err != nil:
		f.enter(fetchFailed, err)
		return
	}
	keys, err := parseKeySet(raw)
	if err != nil {
		f.enter(fetchInvalid, err)
		return
	}
	changed, err := f.keys.store(raw, keys, f.now())
	if err != nil {
		f.enter(fetchUnwritable, err)
		return
	}
	switch {
	case f.off != "":
		f.off, f.state = "", fetchGood
		f.log.Info("observability-query: amp-api accepts observability-query again; wrote its public keys back to the keys file", "keys", len(keys))
	case changed:
		f.log.Info("observability-query: wrote amp-api's public keys to the keys file", "keys", len(keys))
	}
	f.enter(fetchGood, nil)
}

// tally counts an answer toward the disabled key set: the core's
// module_inactive or invalid_credential adds one and anything else starts
// over. The second in a row switches to it.
func (f *KeyFetcher) tally(err error) {
	code := offCode(err)
	if code == "" {
		f.refusals = 0
		return
	}
	f.refusals++
	if f.refusals >= refusalsToSwitch && code != f.off {
		f.switchOff(code)
	}
}

// switchOff makes the disabled key set the keys file and the keys in use, so
// the collector and observability-query refuse every token, and says why.
func (f *KeyFetcher) switchOff(code string) {
	if _, err := f.keys.store(f.disabled.raw, f.disabled.keys, time.Time{}); err != nil {
		f.enter(fetchUnwritable, err)
		return
	}
	f.off = code
	const refusing = "; switched to the disabled key set, refusing every agent key and read token"
	if code == obsproto.CredentialRefused {
		f.log.Warn("observability-query: amp-api doesn't know observability-query's credential"+refusing+
			" until it does. Mint it again: "+credentialFix, "code", code)
		return
	}
	f.log.Warn("observability-query: amp-api says the observability module is off"+refusing+" until it is on", "code", code)
}

// enter moves to state s, logging the move; staying put logs nothing.
func (f *KeyFetcher) enter(s fetchState, err error) {
	if s == f.state {
		return
	}
	f.state = s
	const kept = "; kept the keys file as it is"
	switch s {
	case fetchGood:
		f.log.Info("observability-query: fetching amp-api's public keys again")
	case fetchNoEndpoint:
		f.log.Warn("observability-query: amp-api doesn't serve its public keys to observability-query: upgrade amp-api" + kept)
	case fetchRefused:
		f.log.Warn("observability-query: amp-api refused the public key fetch" + kept)
	case fetchFailed:
		f.log.Warn("observability-query: fetching amp-api's public keys failed"+kept, "error", err)
	case fetchInvalid:
		f.log.Warn("observability-query: amp-api's public keys hold no good key set"+kept, "error", err)
	case fetchUnwritable:
		f.log.Error("observability-query: writing the keys file failed"+kept, "error", err)
	}
}

// store makes raw, a good key set, the keys file and the keys in use, good as
// of at (a zero at keeps the last). The file is replaced only when its bytes
// differ; changed says whether they did.
func (k *Keys) store(raw []byte, keys map[string]*rsa.PublicKey, at time.Time) (changed bool, err error) {
	if cur, err := os.ReadFile(k.path); err != nil || !bytes.Equal(cur, raw) {
		if err := replaceFile(k.path, raw); err != nil {
			return false, fmt.Errorf("keys file: %w", err)
		}
		changed = true
	}
	k.set(keys, at)
	return changed, nil
}

// replaceFile replaces path with data, mode 0644, by renaming a synced file
// from the same folder over it, so a reader sees the old file or the new one.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
