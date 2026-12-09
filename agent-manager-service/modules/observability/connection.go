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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/dbx"
)

// The settings an admin saves.
const (
	savedPublicURL = "public-url"
	savedOff       = "off"
)

// savedSetting is one setting an admin saved.
type savedSetting struct {
	Name  string `gorm:"column:name;primaryKey"`
	Value string `gorm:"column:value"`
}

func (savedSetting) TableName() string { return "mod_observability_settings" }

// Whether observability is set up, and on.
const (
	statusNotSetUp = "not_set_up"
	statusOn       = "on"
	statusOff      = "off"
)

// connection is how the installation's observability is set up, and whether
// it is on. Every organization shares it, so only a platform admin sees or
// changes it.
type connection struct {
	db    func() *gorm.DB
	log   *slog.Logger
	creds credentials
	// configured are the addresses the configuration sets.
	configured addresses
	// image is amp-observability's image, for the setup commands.
	image string
}

// state is what is known of the connection now.
type state struct {
	publicURL string
	off       bool
	setUp     bool
	report    *healthReport
}

func (c connection) state(ctx context.Context) (state, error) {
	var st state
	db := c.db().WithContext(ctx)
	var rows []savedSetting
	if err := db.Find(&rows).Error; err != nil {
		return st, err
	}
	for _, r := range rows {
		switch r.Name {
		case savedPublicURL:
			st.publicURL = r.Value
		case savedOff:
			st.off = r.Value != ""
		}
	}
	var last []healthReport
	if err := db.Order("reported_at DESC").Limit(1).Find(&last).Error; err != nil {
		return st, err
	}
	if len(last) > 0 {
		st.report = &last[0]
	}
	made, err := c.creds.made(ctx)
	st.setUp = made || st.report != nil
	return st, err
}

func (st state) status() string {
	switch {
	case !st.setUp:
		return statusNotSetUp
	case st.off:
		return statusOff
	default:
		return statusOn
	}
}

// off reports whether an admin turned observability off.
func (c connection) off(ctx context.Context) (bool, error) {
	var n int64
	err := c.db().WithContext(ctx).Model(&savedSetting{}).Where("name = ?", savedOff).Count(&n).Error
	return n > 0, err
}

// save saves value as name, or forgets name when value is "".
func save(db *gorm.DB, name, value string) error {
	if value == "" {
		return db.Where("name = ?", name).Delete(&savedSetting{}).Error
	}
	_, err := dbx.Upsert(db, &savedSetting{Name: name, Value: value}, func(db *gorm.DB) error {
		return db.Model(&savedSetting{}).Where("name = ?", name).Update("value", value).Error
	})
	return err
}

// Address is one of observability's addresses. Setting is the variable that
// sets it, when the configuration does.
type Address struct {
	URL     string `json:"url"`
	Setting string `json:"setting,omitempty"`
}

// Connection is what an admin sees of the connection.
type Connection struct {
	Status         string     `json:"status"`
	PublicURL      string     `json:"publicUrl"`
	OTLPEndpoint   Address    `json:"otlpEndpoint"`
	QueryURL       Address    `json:"queryUrl"`
	Image          string     `json:"image"`
	Connected      bool       `json:"connected"`
	LastReportAt   *time.Time `json:"lastReportAt,omitempty"`
	StoreReachable *bool      `json:"storeReachable,omitempty"`
	NewestSpan     *time.Time `json:"newestSpan,omitempty"`
}

// view is the connection in state st at now.
func (c connection) view(st state, now time.Time) Connection {
	setup := c.configured.setup(st)
	v := Connection{
		Status: st.status(), PublicURL: st.publicURL, Image: c.image,
		OTLPEndpoint: Address{URL: setup.OTLPEndpoint}, QueryURL: Address{URL: setup.QueryURL},
	}
	if c.configured.otlp != "" {
		v.OTLPEndpoint.Setting = envName(otlpEndpointKey)
	}
	if c.configured.query != "" {
		v.QueryURL.Setting = envName(queryURLKey)
	}
	if r := st.report; r != nil {
		at := r.ReportedAt.UTC()
		v.LastReportAt, v.StoreReachable, v.NewestSpan = &at, r.StoreReachable, r.NewestSpan
		v.Connected = now.Sub(r.ReportedAt) <= staleReport
	}
	return v
}

// getSetup serves GET /setup.
func (c connection) getSetup(w http.ResponseWriter, r *http.Request) {
	st, err := c.state(r.Context())
	if err != nil {
		c.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c.configured.setup(st))
}

// get serves GET /connection.
func (c connection) get(w http.ResponseWriter, r *http.Request) {
	st, err := c.state(r.Context())
	if err != nil {
		c.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c.view(st, time.Now()))
}

// update serves PATCH /connection: the public URL, unless the configuration
// sets an address, and whether observability is on.
func (c connection) update(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PublicURL *string `json:"publicUrl"`
		Enabled   *bool   `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil || (req.PublicURL == nil && req.Enabled == nil) {
		writeError(w, http.StatusBadRequest, "a JSON body with publicUrl or enabled is required")
		return
	}
	changes := map[string]string{}
	if req.PublicURL != nil {
		if set := c.configured.settings(); set != "" {
			writeError(w, http.StatusConflict, "the address is set by "+set+" in .env or amp.yaml; change it there")
			return
		}
		u, err := checkBaseURL(*req.PublicURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "the public URL "+err.Error())
			return
		}
		changes[savedPublicURL] = u
		modkit.AuditDetail(r.Context(), "publicUrl", u)
	}
	if req.Enabled != nil {
		changes[savedOff] = ""
		if !*req.Enabled {
			changes[savedOff] = "true"
		}
		modkit.AuditDetail(r.Context(), "enabled", *req.Enabled)
	}
	err := c.db().WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		for name, value := range changes {
			if err := save(tx, name, value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.fail(w, r, err)
		return
	}
	c.get(w, r)
}

// newCredential serves POST /connection/credential: a credential for
// amp-observer, shown only here, that replaces every other one. The reports so
// far came from those, so they are forgotten.
func (c connection) newCredential(w http.ResponseWriter, r *http.Request) {
	secret, err := c.creds.issue(r.Context(), false)
	if err != nil {
		c.creds.fail(w, r, err)
		return
	}
	if err := c.db().WithContext(r.Context()).Where("1 = 1").Delete(&healthReport{}).Error; err != nil {
		c.fail(w, r, err)
		return
	}
	writeSecret(w, http.StatusCreated, obsproto.CredentialResponse{Credential: secret})
}

// fail answers a database failure with 500.
func (c connection) fail(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, context.Canceled) {
		c.log.ErrorContext(r.Context(), "observability: reading or saving the connection failed", "error", err)
	}
	writeError(w, http.StatusInternalServerError, "reading or saving the connection failed")
}

// addresses are the addresses the configuration sets; "" is unset.
type addresses struct{ otlp, query string }

// configuredAddresses reads the trace endpoint and the query URL from config.
// One that is wrong counts as unset, and is logged.
func configuredAddresses(config func(string) string, log *slog.Logger) addresses {
	read := func(key string) string {
		u, err := baseURL(config, key)
		if err != nil {
			log.Error("observability: ignoring a wrong address", "error", err)
		}
		return u
	}
	return addresses{otlp: read(otlpEndpointKey), query: read(queryURLKey)}
}

// settings names the variables that set an address, or is "".
func (a addresses) settings() string {
	switch {
	case a.otlp != "" && a.query != "":
		return envName(otlpEndpointKey) + " and " + envName(queryURLKey)
	case a.otlp != "":
		return envName(otlpEndpointKey)
	case a.query != "":
		return envName(queryURLKey)
	}
	return ""
}

// setup is each address: the configuration's, else the public URL an admin
// saved, else the default.
func (a addresses) setup(st state) AgentSetup {
	return AgentSetup{
		OTLPEndpoint: cmp.Or(a.otlp, st.publicURL, defaultOTLPEndpoint),
		QueryURL:     cmp.Or(a.query, st.publicURL, defaultQueryURL),
		Status:       st.status(),
	}
}
