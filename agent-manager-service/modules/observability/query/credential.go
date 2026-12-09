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
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/initfiles"
)

// errNoCredential is a heartbeat not sent, for want of a credential.
var errNoCredential = errors.New("amp-observer has no credential yet")

// Credential is amp-observer's workload credential: the one it was given, or
// one it gets from amp-api with the setup token that amp-api keeps on its own
// machine.
type Credential struct {
	// Given is the credential an admin was shown, if any.
	Given string
	// File is where amp-observer keeps one it got itself.
	File string
	// SetupTokenFile is where amp-api keeps the setup token.
	SetupTokenFile string
}

// now is the credential to use, or "".
func (c Credential) now() string {
	if c.Given != "" {
		return c.Given
	}
	return readSecret(c.File)
}

// setupToken is the setup token, or "" when amp-observer isn't to get a
// credential itself.
func (c Credential) setupToken() string {
	if c.Given != "" || c.File == "" {
		return ""
	}
	return readSecret(c.SetupTokenFile)
}

// readSecret is the secret in the file at path, or "".
func readSecret(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path) //nolint:gosec // the operator names the file
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// newCredential gets a credential from amp-api with the setup token and keeps
// it; "" when there is no setup token.
func (s *Session) newCredential(ctx context.Context) (string, error) {
	token := s.credential.setupToken()
	if token == "" {
		return "", nil
	}
	target, err := s.internalURL(obsproto.PathCredential)
	if err != nil {
		return "", err
	}
	var resp obsproto.CredentialResponse
	status, answer, err := s.post(ctx, target, token, []byte("{}"), &resp)
	switch {
	case err != nil:
		return "", err
	case status == http.StatusUnauthorized:
		return "", &refusal{code: answer.Error}
	case status/100 != 2 || resp.Credential == "":
		return "", fmt.Errorf("the core answered a credential request with %d", status)
	}
	if err := initfiles.WriteFile(s.credential.File, []byte(resp.Credential), 0o600, nil); err != nil {
		return "", fmt.Errorf("keeping amp-observer's credential: %w", err)
	}
	s.log.Info("amp-observer: got a credential from amp-api")
	return resp.Credential, nil
}

// moduleOff asks amp-api whether the module is off, which its internal routes
// tell anyone.
func (s *Session) moduleOff(ctx context.Context) bool {
	target, err := s.internalURL(obsproto.PathReport)
	if err != nil {
		return false
	}
	status, answer, err := s.post(ctx, target, "", []byte("{}"), nil)
	return err == nil && status == http.StatusUnauthorized && answer.Error == obsproto.ModuleInactive
}

// internalURL is the module's internal route at path, which the heartbeat's
// host serves.
func (s *Session) internalURL(path string) (string, error) {
	u, err := url.Parse(s.heartbeatURL)
	if err != nil || u.Scheme != "https" {
		return "", errors.New("the heartbeat URL is not https")
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: obsproto.InternalRoot + path}).String(), nil
}
