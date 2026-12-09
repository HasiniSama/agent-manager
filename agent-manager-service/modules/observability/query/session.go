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
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

const (
	// heartbeatInterval is how often a connected session heartbeats.
	heartbeatInterval = 10 * time.Second
	// minRetry and maxRetry bound the wait after a failed heartbeat.
	minRetry = 2 * time.Second
	maxRetry = time.Minute
	// maxResponseBytes caps a body read from the core.
	maxResponseBytes = 64 << 10
)

// errStandBy is a call the core refused because the session has no live
// token, the module is disabled, or the token was refused.
var errStandBy = errors.New("standing by: the core refused the call")

// Session keeps amp-observer registered with the core: it heartbeats
// with its credential and keeps the short-lived token and the endpoint URLs
// it gets back. While the core refuses heartbeats (the module disabled, the
// credential revoked) it stands by with no token; spans and reads need none.
type Session struct {
	heartbeatURL string
	credential   Credential
	instance     string
	version      string
	client       *http.Client
	log          *slog.Logger

	mu        sync.Mutex
	token     string
	endpoints map[string]string
	connected bool
	warned    string // why it can't connect, as last logged
	kick      chan struct{}
}

// NewSession heartbeats to heartbeatURL with credential through client.
func NewSession(heartbeatURL string, credential Credential, instance, version string, client *http.Client, log *slog.Logger) *Session {
	return &Session{
		heartbeatURL: heartbeatURL, credential: credential, instance: instance, version: version,
		client: client, log: log, kick: make(chan struct{}, 1),
	}
}

// Run heartbeats until ctx ends, telling sw each outcome.
func (s *Session) Run(ctx context.Context, sw *Switch) {
	failures := 0
	for {
		wait := heartbeatInterval
		err := s.beat(ctx)
		if err != nil {
			failures++
			wait = retryAfter(failures, err)
		} else {
			failures = 0
		}
		if ctx.Err() == nil {
			sw.heard(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-time.After(wait):
		}
	}
}

// retryAfter is the wait after n failed heartbeats in a row, the last failing
// with err: backoff, but no longer than heartbeatInterval while the module is
// off or there is no credential the core knows, so a change is seen within a
// heartbeat.
func retryAfter(n int, err error) time.Duration {
	if refusedWith(err, obsproto.ModuleInactive) || refusedWith(err, obsproto.CredentialRefused) || errors.Is(err, errNoCredential) {
		return min(backoff(n), heartbeatInterval)
	}
	return backoff(n)
}

// backoff is the wait after n failed heartbeats in a row: doubling from
// minRetry up to maxRetry, with jitter, so instances don't retry together.
func backoff(n int) time.Duration {
	d := minRetry << min(n-1, 5)
	d = min(d, maxRetry)
	return d/2 + rand.N(d/2+1) //nolint:gosec // jitter, not a secret
}

// beat sends one heartbeat. With no credential, or one the core doesn't know,
// it first gets a new one, if it can. A credential the core doesn't know may
// have gone with the module, so it then asks whether the module is off.
func (s *Session) beat(ctx context.Context) error {
	err := errNoCredential
	if c := s.credential.now(); c != "" {
		err = s.heartbeat(ctx, c)
	}
	if errors.Is(err, errNoCredential) || refusedWith(err, obsproto.CredentialRefused) {
		switch c, newErr := s.newCredential(ctx); {
		case c != "":
			err = s.heartbeat(ctx, c)
		case newErr != nil && errors.Is(err, errNoCredential):
			err = newErr
		}
	}
	if refusedWith(err, obsproto.CredentialRefused) && s.moduleOff(ctx) {
		err = &refusal{code: obsproto.ModuleInactive}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.warned = ""
		return nil
	}
	if why := cause(err); s.warned != why && ctx.Err() == nil {
		s.warned = why
		switch {
		case refusedWith(err, obsproto.CredentialRefused):
			s.log.Warn("amp-observer: amp-api doesn't accept amp-observer's credential; in the console, open Observability and select Reconfigure. Spans and reads carry on")
		case errors.Is(err, errNoCredential):
			s.log.Warn("amp-observer: waiting for a credential; on a machine other than Agent Manager's, set MODULE_OBSERVABILITY_CREDENTIAL to the one the console shows")
		default:
			s.log.Warn("amp-observer: can't connect to amp-api, trying again", "error", err)
		}
	}
	s.token, s.endpoints, s.connected = "", nil, false
	return err
}

// heartbeat sends one heartbeat with credential and keeps the token and
// endpoints it gets. A 401 is a refusal.
func (s *Session) heartbeat(ctx context.Context, credential string) error {
	body, err := json.Marshal(map[string]string{
		"credential": credential, "instance": s.instance, "protocol": obsproto.Protocol, "version": s.version,
	})
	if err != nil {
		return err
	}
	var resp struct {
		Token     string            `json:"token"`
		Endpoints map[string]string `json:"endpoints"`
	}
	status, answer, err := s.post(ctx, s.heartbeatURL, "", body, &resp)
	switch {
	case err != nil:
		return err
	case status == http.StatusUnauthorized:
		return &refusal{code: answer.Error}
	case status == http.StatusConflict:
		return fmt.Errorf("the core answered the heartbeat with 409: %s", answer.Message)
	case status != http.StatusOK || resp.Token == "":
		return fmt.Errorf("the core answered the heartbeat with %d", status)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected {
		s.log.Info("amp-observer: connected to the core", "instance", s.instance)
	}
	s.token, s.endpoints, s.connected = resp.Token, resp.Endpoints, true
	return nil
}

// Call posts in to the named endpoint with the session's token and decodes
// the answer into out. A call the core refuses with 401 (the module disabled,
// the token revoked) drops the token and asks for a heartbeat at once, so the
// loops go quiet. Any other failure, a 404 for a route this core lacks among
// them, keeps the token and is returned. The token is sent only to an https
// endpoint with no login in its URL.
func (s *Session) Call(ctx context.Context, endpoint string, in, out any) error {
	s.mu.Lock()
	token, target := s.token, s.endpoints[endpoint]
	s.mu.Unlock()
	if token == "" || target == "" {
		return errStandBy
	}
	if u, err := url.Parse(target); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("the core's %s endpoint is not an https URL with no login; the token was not sent", endpoint)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	status, _, err := s.post(ctx, target, token, body, out)
	switch {
	case err != nil:
		return err
	case status == http.StatusUnauthorized:
		s.standBy()
		return errStandBy
	case status/100 != 2:
		return fmt.Errorf("the core answered %s with %d", endpoint, status)
	}
	return nil
}

// ready reports whether the session holds a token.
func (s *Session) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token != ""
}

// standBy drops the token and asks for a heartbeat.
func (s *Session) standBy() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// coreAnswer is the core's answer when it refuses: a code and why.
type coreAnswer struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// post sends a JSON body, with token as a bearer if any, decodes a 2xx JSON
// answer into out, and returns what any other answer says. Errors name no
// token, credential or body.
func (s *Session) post(ctx context.Context, target, token string, body []byte, out any) (int, coreAnswer, error) {
	var answer coreAnswer
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, answer, errors.New("invalid core URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, answer, fmt.Errorf("calling the core: %w", redact(err))
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, answer, fmt.Errorf("reading the core's answer: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		_ = json.Unmarshal(b, &answer)
		return resp.StatusCode, answer, nil
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, answer, errors.New("the core's answer is not the expected JSON")
		}
	}
	return resp.StatusCode, answer, nil
}

// cause is why err happened, without the port it happened on, which changes
// with every call.
func cause(err error) string {
	for {
		inner := errors.Unwrap(err)
		if inner == nil {
			return err.Error()
		}
		err = inner
	}
}

// redact keeps a transport error's cause without the URL it was for.
func redact(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
