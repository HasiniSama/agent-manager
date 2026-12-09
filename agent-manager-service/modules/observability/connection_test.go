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
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

func newConnection(t *testing.T) (connection, *gorm.DB) {
	db := queueDB(t)
	get := func() *gorm.DB { return db }
	log := slog.New(slog.DiscardHandler)
	return connection{
		db: get, log: log, image: "amp-observability:1.2.3",
		creds: credentials{db: get, log: log, issuer: &fakeIssuer{live: map[string]string{}}},
	}, db
}

// send sends body to h and decodes its answer.
func send[T any](t *testing.T, h http.HandlerFunc, body string) (int, T) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body)))
	var out T
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return w.Code, out
}

// TestConnectionFromSetUpToOff: not set up, then waiting for amp-observer,
// connected, gone quiet, off, and set up anew.
func TestConnectionFromSetUpToOff(t *testing.T) {
	c, db := newConnection(t)
	code, v := send[Connection](t, c.get, "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, Connection{
		Status: statusNotSetUp, Image: "amp-observability:1.2.3",
		OTLPEndpoint: Address{URL: defaultOTLPEndpoint}, QueryURL: Address{URL: defaultQueryURL},
	}, v)

	code, cred := send[obsproto.CredentialResponse](t, c.newCredential, "")
	require.Equal(t, http.StatusCreated, code)
	assert.NotEmpty(t, cred.Credential)
	_, v = send[Connection](t, c.get, "")
	assert.Equal(t, statusNotSetUp, v.Status, "nothing has connected with the credential")

	yes := true
	span := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, db.Save(&healthReport{Instance: "q-0", Store: "clickhouse", StoreReachable: &yes, NewestSpan: &span, ReportedAt: time.Now().UTC()}).Error)
	_, v = send[Connection](t, c.get, "")
	assert.Equal(t, statusOn, v.Status)
	assert.True(t, v.Connected)
	assert.True(t, *v.StoreReachable)
	assert.Equal(t, span, *v.NewestSpan)

	require.NoError(t, db.Save(&healthReport{Instance: "q-0", Store: "clickhouse", StoreReachable: &yes, ReportedAt: time.Now().UTC().Add(-staleReport - time.Second)}).Error)
	_, v = send[Connection](t, c.get, "")
	assert.False(t, v.Connected, "no report for over 90 seconds")
	require.NotNil(t, v.LastReportAt)

	code, v = send[Connection](t, c.update, `{"enabled":false}`)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, statusOff, v.Status)
	off, err := c.off(context.Background())
	require.NoError(t, err)
	assert.True(t, off)
	_, v = send[Connection](t, c.update, `{"enabled":true}`)
	assert.Equal(t, statusOn, v.Status)

	report := func() {
		require.NoError(t, db.Save(&healthReport{Instance: "q-0", Store: "clickhouse", StoreReachable: &yes, ReportedAt: time.Now().UTC()}).Error)
	}
	report()
	_, _ = send[obsproto.CredentialResponse](t, c.newCredential, "")
	_, v = send[Connection](t, c.get, "")
	assert.Equal(t, statusOn, v.Status, "reconfigured, it is still set up")
	assert.False(t, v.Connected, "the old credential's reports say nothing of the new one")
	report()
	_, err = c.creds.issue(context.Background(), true)
	require.NoError(t, err)
	_, v = send[Connection](t, c.get, "")
	assert.True(t, v.Connected, "a credential amp-observer gets itself replaces no admin's")
}

func TestConnectionPublicURL(t *testing.T) {
	c, _ := newConnection(t)
	_, v := send[Connection](t, c.update, `{"publicUrl":"https://observability.example.com/"}`)
	assert.Equal(t, "https://observability.example.com", v.PublicURL)
	assert.Equal(t, Address{URL: "https://observability.example.com"}, v.QueryURL)
	_, v = send[Connection](t, c.update, `{"publicUrl":"https://other.example.com"}`)
	assert.Equal(t, "https://other.example.com", v.OTLPEndpoint.URL)
	_, setup := send[AgentSetup](t, c.getSetup, "")
	assert.Equal(t, AgentSetup{OTLPEndpoint: "https://other.example.com", QueryURL: "https://other.example.com", Status: statusNotSetUp}, setup)

	for _, body := range []string{
		`{"publicUrl":"observability.example.com"}`, `{"publicUrl":"https://u:p@observability.example.com"}`,
		`{"publicUrl":"javascript:alert(1)"}`, `{"publicUrl":"https://a.example.com/$(id)"}`, `{"publicUrl":"https://a.example.com/;id"}`,
		"{\"publicUrl\":\"https://a.example.com/`id`\"}", `{"publicUrl":"https://a.example.com/'x"}`, `{"publicUrl":"https://a.example.com/x y"}`,
		`{"publicUrl":"https://a.example.com/&x"}`, `{"publicUrl":"https://a.example.com/!x"}`, `{"publicUrl":"https://a.example.com/\nX=1"}`,
		`{"publicUrl":"https://` + strings.Repeat("a", maxURL) + `"}`, `{}`, `x`,
	} {
		code, _ := send[map[string]string](t, c.update, body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	for _, u := range []string{"http://[2001:db8::1]:9098", "https://a-b.example.com:8443/obs_1/~x/a%20b"} {
		_, v = send[Connection](t, c.update, `{"publicUrl":"`+u+`"}`)
		assert.Equal(t, u, v.PublicURL)
	}
	_, v = send[Connection](t, c.update, `{"publicUrl":""}`)
	assert.Equal(t, defaultQueryURL, v.QueryURL.URL)

	// An address the configuration sets is shown, with where, and wins.
	c.configured = addresses{query: "https://traces.example.com"}
	code, refused := send[map[string]string](t, c.update, `{"publicUrl":"https://observability.example.com"}`)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, refused["message"], "MODULE_OBSERVABILITY_QUERY_URL")
	_, v = send[Connection](t, c.update, `{"enabled":true}`)
	assert.Equal(t, Address{URL: "https://traces.example.com", Setting: "MODULE_OBSERVABILITY_QUERY_URL"}, v.QueryURL)
	assert.Equal(t, Address{URL: defaultOTLPEndpoint}, v.OTLPEndpoint)
}

// TestReportSaysWhetherItIsOff: amp-observer hears that an admin turned
// observability off in the answer to its report.
func TestReportSaysWhetherItIsOff(t *testing.T) {
	c, db := newConnection(t)
	h := reports{db: c.db, log: c.log, off: c.off}
	report := func() *httptest.ResponseRecorder {
		return call(h.report, QueryWorkload, obsproto.Report{Store: "clickhouse"})
	}
	assert.JSONEq(t, `{"off":false}`, report().Body.String())
	require.NoError(t, save(db, savedOff, "true"))
	assert.JSONEq(t, `{"off":true}`, report().Body.String())
	require.NoError(t, save(db, savedOff, ""))
	assert.JSONEq(t, `{"off":false}`, report().Body.String())

	h.off = func(context.Context) (bool, error) { return false, gorm.ErrInvalidDB }
	assert.Equal(t, http.StatusInternalServerError, report().Code, "unknown, so amp-observer stays as it is")
}
