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

// Package observability is an installable module for an organization's
// traces. Their content is served by amp-observer, outside amp.
package observability

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"time"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
)

const (
	// Name is the module's name.
	Name = "observability"
	// PermTracesRead lets a caller read the organization's traces.
	PermTracesRead = "trace:read"
	// PermSetup lets an admin set up observability and turn it on and off.
	PermSetup = "observability_setup:update"
	// TracesRead is PermTracesRead's full name, as the host names it.
	TracesRead = "observability:trace:read"
	// SetupUpdate is PermSetup's full name.
	SetupUpdate = "observability:observability_setup:update"
)

func init() {
	modkit.Register(module{})
}

//go:embed api/openapi.yaml
var openAPI []byte

// New returns the module.
func New() modkit.Module {
	return module{}
}

type module struct{}

func (module) Manifest() modkit.Manifest {
	return modkit.Manifest{
		Name:        Name,
		DisplayName: "Observability",
		Version:     "1.0.0",
		Description: "Traces of the organization's agents",
		CoreAPI:     modkit.CoreAPIVersion,
		Permissions: []modkit.Permission{
			{Name: PermTracesRead, DisplayName: "Read Traces", Description: "Read the organization's traces"},
			{Name: PermSetup, DisplayName: "Set Up Observability", Description: "Set up observability, change its address, and turn it on or off"},
		},
		AuditActions: []modkit.AuditAction{{
			Name: PermSetup, Severity: "warning", Description: "Observability set up, its address changed, or turned on or off",
			Details: map[string]string{"publicUrl": "url", "enabled": "flag"},
		}},
		RoleGrants: map[string][]string{
			"Agent Manager Admin": {PermTracesRead, PermSetup},
			"Developer":           {PermTracesRead},
			"AI Lead":             {PermTracesRead},
			"Platform Engineer":   {PermTracesRead},
		},
		UI: &modkit.UI{Pages: []modkit.Page{
			{ID: "ai-observability/traces", Permission: PermTracesRead},
			{ID: "ai-observability/observability", Permission: PermSetup},
		}},
		Workloads: workloads,
		Settings:  controlSettings,
	}
}

// QueryWorkload is amp-observer, by its old name, which its credentials hold.
const QueryWorkload = "observability-query"

// workloads is amp-observer, the only data-plane container that heartbeats. It
// isn't required: an installation may not have set observability up. The
// collector sends no heartbeat, so it isn't a workload.
var workloads = []modkit.WorkloadSpec{
	{
		Name: QueryWorkload, Kind: modkit.WorkloadService, Trusted: true,
		Scopes:    []string{obsproto.ScopeTracesDelete, obsproto.ScopeHealthReport},
		Protocols: []string{obsproto.Protocol},
		Endpoints: []modkit.Endpoint{
			{Name: obsproto.EndpointLease, Path: obsproto.PathLease},
			{Name: obsproto.EndpointDone, Path: obsproto.PathDone},
			{Name: obsproto.EndpointReport, Path: obsproto.PathReport},
		},
		Description: "Serves traces, deletes a deleted agent's spans, reports the trace store's health and keeps the keys file the collector reads; the only holder of the store's reader and cleaner logins",
	},
}

//go:embed migrations
var migrations embed.FS

// Migrations creates the module's tables (mod_observability_*), rendered
// from schema/ by make schema.
func (module) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

func (module) UI() fs.FS { return nil }

// OpenAPI describes the routes the module mounts.
func (module) OpenAPI() []byte { return openAPI }

func (module) Activate(_ context.Context, rt modkit.Runtime) error {
	warnStoreSettings(rt.Config, rt.Logger())
	configured, err := configuredAddresses(rt.Config)
	if err != nil {
		return err
	}
	creds := credentials{db: rt.DB, log: rt.Logger(), issuer: rt}
	conn := connection{db: rt.DB, log: rt.Logger(), creds: creds, configured: configured, image: rt.Config("image")}
	observabilityControlRoutes(rt, conn)
	d := deletes{db: rt.DB, log: rt.Logger()}
	rt.Subscribe(modkit.EventAgentDeleted, d.agentDeleted)
	rt.HandleInternal(http.MethodPost, obsproto.PathLease, obsproto.ScopeTracesDelete, creds.observerOnly(d.lease))
	rt.HandleInternal(http.MethodPost, obsproto.PathDone, obsproto.ScopeTracesDelete, creds.observerOnly(d.done))
	rt.HandleInternal(http.MethodPost, obsproto.PathReport, obsproto.ScopeHealthReport, creds.observerOnly(reports{db: rt.DB, log: rt.Logger(), off: conn.off}.report))
	rt.HandleInternal(http.MethodPost, obsproto.PathCredential, obsproto.ScopeCredentialIssue, creds.selfIssue)
	if path := rt.Config("setup-token-file"); path != "" {
		rt.Go("setup-token", func(ctx context.Context) error { return creds.keepSetupToken(ctx, path) })
	}
	return nil
}

var _ modkit.HealthReporter = module{}

// Health is amp-observer's newest report of the trace store; amp
// itself never reads the store.
func (module) Health(ctx context.Context, rt modkit.Runtime) map[string]any {
	return reports{db: rt.DB, log: rt.Logger()}.health(ctx, time.Now())
}
