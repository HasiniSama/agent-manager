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
	"errors"
	"math"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/dberr"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/dbx"
)

const (
	monitorsTable          = "mod_observability_monitors"
	monitorEvaluatorsTable = "mod_observability_monitor_evaluators"
)

// The kinds of monitor: one that runs every interval from now on, and one that runs once over a past window.
const (
	monitorFuture = "future"
	monitorPast   = "past"
)

// Monitor limits and defaults, as on main where main has one.
const (
	defaultIntervalMinutes = 60
	minIntervalMinutes     = 5
	maxIntervalMinutes     = 30 * 24 * 60
	maxPastWindow          = 30 * 24 * time.Hour
)

// monitorNamePattern is a monitor's name: a DNS label.
var monitorNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// monitorRow is a monitor of one agent.
type monitorRow struct {
	ID              string     `gorm:"column:id;primaryKey"`
	OrgID           string     `gorm:"column:org_id"`
	ProjectID       string     `gorm:"column:project_id"`
	AgentID         string     `gorm:"column:agent_id"`
	Name            string     `gorm:"column:name"`
	DisplayName     string     `gorm:"column:display_name"`
	Description     string     `gorm:"column:description"`
	Kind            string     `gorm:"column:kind"`
	IntervalMinutes *int       `gorm:"column:interval_minutes"`
	TraceStart      *time.Time `gorm:"column:trace_start"`
	TraceEnd        *time.Time `gorm:"column:trace_end"`
	SamplingPPM     int        `gorm:"column:sampling_ppm"`
	NextRunAt       *time.Time `gorm:"column:next_run_at"`
	CreatedBy       string     `gorm:"column:created_by"`
	CreatedAt       time.Time  `gorm:"column:created_at"`
	UpdatedAt       time.Time  `gorm:"column:updated_at"`
}

func (monitorRow) TableName() string { return monitorsTable }

// monitorEvaluatorRow is one evaluator of a monitor, in order.
type monitorEvaluatorRow struct {
	OrgID       string         `gorm:"column:org_id"`
	MonitorID   string         `gorm:"column:monitor_id;primaryKey"`
	SortOrder   int            `gorm:"column:sort_order;primaryKey"`
	Identifier  string         `gorm:"column:identifier"`
	DisplayName string         `gorm:"column:display_name"`
	Config      map[string]any `gorm:"column:config;serializer:json"`
}

func (monitorEvaluatorRow) TableName() string { return monitorEvaluatorsTable }

// MonitorResponse is a monitor in main's shape, without an environment or an LLM provider.
type MonitorResponse struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	DisplayName     string             `json:"displayName"`
	Description     string             `json:"description"`
	Type            string             `json:"type"`
	ProjectName     string             `json:"projectName"`
	AgentName       string             `json:"agentName"`
	AgentID         string             `json:"agentId"`
	Evaluators      []MonitorEvaluator `json:"evaluators"`
	IntervalMinutes *int               `json:"intervalMinutes,omitempty"`
	NextRunTime     *time.Time         `json:"nextRunTime,omitempty"`
	TraceStart      *time.Time         `json:"traceStart,omitempty"`
	TraceEnd        *time.Time         `json:"traceEnd,omitempty"`
	SamplingRate    float64            `json:"samplingRate"`
	Status          string             `json:"status"`
	LatestRun       *RunResponse       `json:"latestRun,omitempty"`
	CreatedAt       time.Time          `json:"createdAt"`
}

// MonitorListResponse is an agent's monitors.
type MonitorListResponse struct {
	Monitors []MonitorResponse `json:"monitors"`
	Total    int               `json:"total"`
}

// CreateMonitorRequest is a new monitor of the agent the path names.
type CreateMonitorRequest struct {
	Name            string             `json:"name"`
	DisplayName     string             `json:"displayName"`
	Description     string             `json:"description"`
	Type            string             `json:"type"`
	Evaluators      []MonitorEvaluator `json:"evaluators"`
	IntervalMinutes *int               `json:"intervalMinutes"`
	TraceStart      *time.Time         `json:"traceStart"`
	TraceEnd        *time.Time         `json:"traceEnd"`
	SamplingRate    *float64           `json:"samplingRate"`
}

// UpdateMonitorRequest changes the fields it names of a monitor.
type UpdateMonitorRequest struct {
	DisplayName     *string             `json:"displayName"`
	Description     *string             `json:"description"`
	Evaluators      *[]MonitorEvaluator `json:"evaluators"`
	IntervalMinutes *int                `json:"intervalMinutes"`
	TraceStart      *time.Time          `json:"traceStart"`
	TraceEnd        *time.Time          `json:"traceEnd"`
	SamplingRate    *float64            `json:"samplingRate"`
}

// monitorTarget is the project and agent a monitor route names, in the caller's organization.
type monitorTarget struct {
	orgID   string
	project modkit.Project
	agent   modkit.Agent
}

// target looks up ?project= and {agentName} in the caller's organization; false means it answered.
func (e evaluation) target(w http.ResponseWriter, r *http.Request) (monitorTarget, bool) {
	ctx := r.Context()
	projectName, agentName := r.URL.Query().Get("project"), r.PathValue("agentName")
	if projectName == "" {
		writeError(w, http.StatusBadRequest, "the project query parameter is required")
		return monitorTarget{}, false
	}
	orgID, core := modkit.OrgID(ctx), e.core()
	project, err := core.GetProjectByName(ctx, orgID, projectName)
	if err != nil {
		e.lookupFailed(w, r, "project", err)
		return monitorTarget{}, false
	}
	agent, err := core.GetAgentByName(ctx, orgID, project.Name, agentName)
	if err != nil {
		e.lookupFailed(w, r, "agent", err)
		return monitorTarget{}, false
	}
	return monitorTarget{orgID: orgID, project: project, agent: agent}, true
}

// lookupFailed answers 404 when what isn't in the organization, else 500.
func (e evaluation) lookupFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	if errors.Is(err, modkit.ErrNotFound) {
		writeError(w, http.StatusNotFound, what+" not found")
		return
	}
	e.fail(w, r, "looking up the "+what, err)
}

// monitor loads the agent's monitor the path names; false means it answered.
func (e evaluation) monitor(w http.ResponseWriter, r *http.Request) (monitorTarget, monitorRow, bool) {
	t, ok := e.target(w, r)
	if !ok {
		return t, monitorRow{}, false
	}
	var row monitorRow
	err := e.db().WithContext(r.Context()).Where("org_id = ? AND agent_id = ? AND name = ?", t.orgID, t.agent.ID, r.PathValue("monitorName")).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, "monitor not found")
		return t, row, false
	case err != nil:
		e.fail(w, r, "reading the monitor", err)
		return t, row, false
	}
	return t, row, true
}

// listMonitors serves GET /agents/{agentName}/monitors?project=.
func (e evaluation) listMonitors(w http.ResponseWriter, r *http.Request) {
	t, ok := e.target(w, r)
	if !ok {
		return
	}
	var rows []monitorRow
	if err := e.db().WithContext(r.Context()).Where("org_id = ? AND agent_id = ?", t.orgID, t.agent.ID).
		Order("created_at DESC, name").Find(&rows).Error; err != nil {
		e.fail(w, r, "listing monitors", err)
		return
	}
	out, err := e.monitorResponses(r, t, rows)
	if err != nil {
		e.fail(w, r, "listing monitors", err)
		return
	}
	writeJSON(w, http.StatusOK, MonitorListResponse{Monitors: out, Total: len(out)})
}

// getMonitor serves GET /agents/{agentName}/monitors/{monitorName}?project=.
func (e evaluation) getMonitor(w http.ResponseWriter, r *http.Request) {
	t, row, ok := e.monitor(w, r)
	if ok {
		e.writeMonitor(w, r, http.StatusOK, t, row)
	}
}

// createMonitor serves POST /agents/{agentName}/monitors?project=. The scheduler
// makes its first run as soon as it next looks.
func (e evaluation) createMonitor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := e.target(w, r)
	if !ok {
		return
	}
	var req CreateMonitorRequest
	if !decodeBody(w, r, &req) {
		return
	}
	now := dbx.Now()
	row := monitorRow{
		ID: uuid.NewString(), OrgID: t.orgID, ProjectID: t.project.ID, AgentID: t.agent.ID,
		Name: req.Name, DisplayName: req.DisplayName, Description: req.Description, Kind: req.Type,
		SamplingPPM: 1_000_000, NextRunAt: &now, CreatedBy: createdBy(ctx), CreatedAt: now, UpdatedAt: now,
	}
	err := checkMonitorFields(row)
	if err == nil {
		err = applyMonitorSchedule(&row, req.IntervalMinutes, req.TraceStart, req.TraceEnd, req.SamplingRate, now)
	}
	if err == nil {
		err = checkMonitorEvaluators(ctx, e.db(), row.OrgID, req.Evaluators)
	}
	if e.refused(w, r, "creating the monitor", err) {
		return
	}
	err = e.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return insertMonitorEvaluators(tx, row, req.Evaluators)
	})
	if dberr.IsDuplicateKey(err) {
		writeError(w, http.StatusConflict, "the agent already has a monitor "+row.Name)
		return
	}
	if err != nil {
		e.fail(w, r, "creating the monitor", err)
		return
	}
	auditMonitor(r, t, row, req.Evaluators)
	e.writeMonitor(w, r, http.StatusCreated, t, row)
}

// updateMonitor serves PATCH /agents/{agentName}/monitors/{monitorName}?project=.
// Changing a past monitor runs it again.
func (e evaluation) updateMonitor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, row, ok := e.monitor(w, r)
	if !ok {
		return
	}
	var req UpdateMonitorRequest
	if !decodeBody(w, r, &req) {
		return
	}
	now := dbx.Now()
	if req.DisplayName != nil {
		row.DisplayName = *req.DisplayName
	}
	if req.Description != nil {
		row.Description = *req.Description
	}
	start, end := row.TraceStart, row.TraceEnd
	if req.TraceStart != nil {
		start = req.TraceStart
	}
	if req.TraceEnd != nil {
		end = req.TraceEnd
	}
	interval := row.IntervalMinutes
	if req.IntervalMinutes != nil {
		interval = req.IntervalMinutes
	}
	rate := float64(row.SamplingPPM) / 1e6
	if req.SamplingRate != nil {
		rate = *req.SamplingRate
	}
	if row.Kind == monitorPast {
		row.NextRunAt = &now
	}
	err := checkMonitorFields(row)
	if err == nil && (req.TraceStart != nil || req.TraceEnd != nil || req.IntervalMinutes != nil || req.SamplingRate != nil) {
		err = applyMonitorSchedule(&row, interval, start, end, &rate, now)
	}
	if err == nil && req.Evaluators != nil {
		err = checkMonitorEvaluators(ctx, e.db(), row.OrgID, *req.Evaluators)
	}
	if e.refused(w, r, "changing the monitor", err) {
		return
	}
	row.UpdatedAt = now
	err = e.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&monitorRow{}).Where("org_id = ? AND id = ?", row.OrgID, row.ID).Updates(map[string]any{
			"display_name": row.DisplayName, "description": row.Description, "interval_minutes": row.IntervalMinutes,
			"trace_start": row.TraceStart, "trace_end": row.TraceEnd, "sampling_ppm": row.SamplingPPM,
			"next_run_at": row.NextRunAt, "updated_at": row.UpdatedAt,
		})
		switch {
		case res.Error != nil:
			return res.Error
		case res.RowsAffected == 0:
			return gorm.ErrRecordNotFound
		case req.Evaluators == nil:
			return nil
		}
		if err := tx.Where("org_id = ? AND monitor_id = ?", row.OrgID, row.ID).Delete(&monitorEvaluatorRow{}).Error; err != nil {
			return err
		}
		return insertMonitorEvaluators(tx, row, *req.Evaluators)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		e.fail(w, r, "changing the monitor", err)
		return
	}
	var evals []MonitorEvaluator
	if req.Evaluators != nil {
		evals = *req.Evaluators
	}
	auditMonitor(r, t, row, evals)
	e.writeMonitor(w, r, http.StatusOK, t, row)
}

// deleteMonitor serves DELETE /agents/{agentName}/monitors/{monitorName}?project=; its evaluators, runs and totals go with it.
func (e evaluation) deleteMonitor(w http.ResponseWriter, r *http.Request) {
	t, row, ok := e.monitor(w, r)
	if !ok {
		return
	}
	if err := e.db().WithContext(r.Context()).Where("org_id = ? AND id = ?", row.OrgID, row.ID).Delete(&monitorRow{}).Error; err != nil {
		e.fail(w, r, "deleting the monitor", err)
		return
	}
	auditMonitor(r, t, row, nil)
	w.WriteHeader(http.StatusNoContent)
}

// startMonitor serves POST .../{monitorName}/start: a stopped future monitor is scheduled again.
func (e evaluation) startMonitor(w http.ResponseWriter, r *http.Request) {
	e.setScheduled(w, r, true)
}

// stopMonitor serves POST .../{monitorName}/stop: a future monitor makes no more runs until started.
func (e evaluation) stopMonitor(w http.ResponseWriter, r *http.Request) {
	e.setScheduled(w, r, false)
}

// setScheduled starts or stops a future monitor; 409 when it already is.
func (e evaluation) setScheduled(w http.ResponseWriter, r *http.Request, on bool) {
	t, row, ok := e.monitor(w, r)
	if !ok {
		return
	}
	if row.Kind != monitorFuture {
		writeError(w, http.StatusBadRequest, "only a future monitor can be started or stopped")
		return
	}
	now := dbx.Now()
	q := e.db().WithContext(r.Context()).Model(&monitorRow{}).Where("org_id = ? AND id = ?", row.OrgID, row.ID)
	var next *time.Time
	if on {
		q, next = q.Where("next_run_at IS NULL"), &now
	} else {
		q = q.Where("next_run_at IS NOT NULL")
	}
	res := q.Updates(map[string]any{"next_run_at": next, "updated_at": now})
	if res.Error != nil {
		e.fail(w, r, "changing the monitor", res.Error)
		return
	}
	if res.RowsAffected == 0 {
		state := map[bool]string{true: "running", false: "stopped"}[on]
		writeError(w, http.StatusConflict, "the monitor is already "+state)
		return
	}
	row.NextRunAt, row.UpdatedAt = next, now
	auditMonitor(r, t, row, nil)
	e.writeMonitor(w, r, http.StatusOK, t, row)
}

// refused answers err: 400 with its message when the caller must fix it, else 500.
func (e evaluation) refused(w http.ResponseWriter, r *http.Request, what string, err error) bool {
	var bad badRequest
	switch {
	case err == nil:
		return false
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Error())
	default:
		e.fail(w, r, what, err)
	}
	return true
}

// checkMonitorFields checks a monitor's name, display name, description and kind.
func checkMonitorFields(row monitorRow) error {
	switch {
	case len(row.Name) > 63 || !monitorNamePattern.MatchString(row.Name):
		return badRequest("name must be a DNS label: lowercase letters, digits and hyphens, at most 63 characters")
	case !lengthOK(row.DisplayName, 1, 128):
		return badRequest("displayName must have 1 to 128 characters")
	case !lengthOK(row.Description, 0, 512):
		return badRequest("description must have at most 512 characters")
	case row.Kind != monitorFuture && row.Kind != monitorPast:
		return badRequest("type must be future or past")
	}
	return nil
}

// applyMonitorSchedule checks and sets a monitor's interval (future) or window
// (past), and its sampling rate. A field of the other kind is ignored.
func applyMonitorSchedule(row *monitorRow, interval *int, start, end *time.Time, rate *float64, now time.Time) error {
	if row.Kind == monitorFuture {
		minutes := defaultIntervalMinutes
		if interval != nil {
			minutes = *interval
		}
		if minutes < minIntervalMinutes || minutes > maxIntervalMinutes {
			return badRequest("intervalMinutes must be from 5 to 43200")
		}
		row.IntervalMinutes = &minutes
	} else {
		if start == nil || end == nil {
			return badRequest("traceStart and traceEnd are required for a past monitor")
		}
		switch {
		case !end.After(*start):
			return badRequest("traceEnd must be after traceStart")
		case end.After(now):
			return badRequest("traceEnd must not be in the future")
		case now.Sub(*start) > maxPastWindow:
			return badRequest("traceStart must be within the last 30 days")
		}
		s, e := start.UTC(), end.UTC()
		row.TraceStart, row.TraceEnd = &s, &e
	}
	if rate != nil {
		if math.IsNaN(*rate) || *rate <= 0 || *rate > 1 {
			return badRequest("samplingRate must be above 0 and at most 1")
		}
		row.SamplingPPM = max(1, int(math.Round(*rate*1e6)))
	}
	return nil
}

// insertMonitorEvaluators writes a monitor's evaluators in order.
func insertMonitorEvaluators(tx *gorm.DB, row monitorRow, evals []MonitorEvaluator) error {
	rows := make([]monitorEvaluatorRow, len(evals))
	for i, ev := range evals {
		rows[i] = monitorEvaluatorRow{OrgID: row.OrgID, MonitorID: row.ID, SortOrder: i, Identifier: ev.Identifier, DisplayName: ev.DisplayName, Config: ev.Config}
	}
	return tx.Create(&rows).Error
}

// auditMonitor names the monitor in the request's audit record.
func auditMonitor(r *http.Request, t monitorTarget, row monitorRow, evals []MonitorEvaluator) {
	ctx := r.Context()
	modkit.AuditResource(ctx, "monitor", row.ID, row.Name)
	modkit.AuditDetail(ctx, "projectName", t.project.Name)
	modkit.AuditDetail(ctx, "agentName", t.agent.Name)
	modkit.AuditDetail(ctx, "monitorType", row.Kind)
	if evals != nil {
		names := make([]string, len(evals))
		for i, ev := range evals {
			names[i] = ev.Identifier
		}
		modkit.AuditDetail(ctx, "evaluators", names)
	}
}

// writeMonitor answers with one monitor.
func (e evaluation) writeMonitor(w http.ResponseWriter, r *http.Request, status int, t monitorTarget, row monitorRow) {
	out, err := e.monitorResponses(r, t, []monitorRow{row})
	if err != nil {
		e.fail(w, r, "reading the monitor", err)
		return
	}
	writeJSON(w, status, out[0])
}

// monitorResponses builds the responses of an agent's monitors, with their evaluators and latest runs.
func (e evaluation) monitorResponses(r *http.Request, t monitorTarget, rows []monitorRow) ([]MonitorResponse, error) {
	out := make([]MonitorResponse, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	db := e.db().WithContext(r.Context())
	var evals []monitorEvaluatorRow
	if err := db.Where("org_id = ? AND monitor_id IN ?", t.orgID, ids).Order("monitor_id, sort_order").Find(&evals).Error; err != nil {
		return nil, err
	}
	byMonitor := map[string][]MonitorEvaluator{}
	for _, ev := range evals {
		byMonitor[ev.MonitorID] = append(byMonitor[ev.MonitorID], MonitorEvaluator{Identifier: ev.Identifier, DisplayName: ev.DisplayName, Config: ev.Config})
	}
	latest, err := latestRuns(db, t.orgID, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		m := MonitorResponse{
			ID: row.ID, Name: row.Name, DisplayName: row.DisplayName, Description: row.Description, Type: row.Kind,
			ProjectName: t.project.Name, AgentName: t.agent.Name, AgentID: row.AgentID,
			Evaluators: nonNil(byMonitor[row.ID]), TraceStart: row.TraceStart, TraceEnd: row.TraceEnd,
			SamplingRate: float64(row.SamplingPPM) / 1e6, CreatedAt: row.CreatedAt,
		}
		if row.Kind == monitorFuture {
			m.IntervalMinutes, m.NextRunTime = row.IntervalMinutes, row.NextRunAt
		}
		if run, ok := latest[row.ID]; ok {
			resp := run.response(row.Name, nil)
			m.LatestRun = &resp
		}
		m.Status = monitorStatus(row, m.LatestRun)
		out = append(out, m)
	}
	return out, nil
}

// monitorStatus is main's status: a future monitor is Active while scheduled; a
// past one follows its latest run, and is Active while its run is still to be made.
func monitorStatus(row monitorRow, latest *RunResponse) string {
	switch {
	case row.Kind == monitorFuture && row.NextRunAt != nil:
		return "Active"
	case row.Kind == monitorFuture:
		return "Suspended"
	case row.NextRunAt != nil:
		return "Active"
	case latest == nil:
		return "Unknown"
	case latest.Status == runFailed:
		return "Failed"
	default:
		return "Active"
	}
}
