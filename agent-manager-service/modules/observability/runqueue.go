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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wso2/agent-manager/agent-manager-service/modkit"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/catalog"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/pkg/dbx"
)

const (
	// runLease is how long a leased run is the leaseholder's unless it asks again.
	runLease = 2 * time.Minute
	// runDeadline is how long after it is made a run fails if it isn't reported, as on main.
	runDeadline = 30 * time.Minute
	// maxRunAttempts is how many leases a run gets before it fails.
	maxRunAttempts = 3
	// maxRunReport caps a report's body.
	maxRunReport = 64 << 10
	// maxRunTotal caps a count in a report, within the int columns.
	maxRunTotal = 1_000_000_000
	// maxRunError is the error column's size.
	maxRunError = 1024
	// runOrder is the order runs are leased in: oldest first.
	runOrder = "created_at, id"
)

// Why the queue fails a run on its own.
const (
	errNotStarted = "no observability-query started the run within 30 minutes: evaluation may not be set up"
	errTooLong    = "the run did not finish within 30 minutes"
	errNoReport   = "the run was leased 3 times and never reported"
)

// runFailure is why a run can never be scored; the lease fails the run with it.
type runFailure string

func (f runFailure) Error() string { return string(f) }

// errNotHeld is a lease or report for a run the caller doesn't hold.
var errNotHeld = errors.New("the run is not running under that lease")

// runQueue leases pending runs to observability-query and takes their reports.
// amp never calls the data plane: the query service comes for the work.
type runQueue struct {
	db      func() *gorm.DB
	secrets func() modkit.Secrets
	log     *slog.Logger
	now     func() time.Time
}

// queryWorkload is the observability-query caller of an internal route; false means it answered 403.
func queryWorkload(w http.ResponseWriter, r *http.Request) (modkit.Workload, bool) {
	wl, ok := modkit.WorkloadFrom(r.Context())
	if !ok || wl.Name != QueryWorkload {
		writeError(w, http.StatusForbidden, "only observability-query leases and reports runs")
		return wl, false
	}
	return wl, true
}

// held narrows q to the run the caller holds under leaseID, in the token's organization when it names one.
func held(q *gorm.DB, wl modkit.Workload, runID, leaseID string) *gorm.DB {
	q = q.Where("id = ? AND claimed_by = ? AND state = ?", runID, leaseID, runRunning)
	if wl.OrgID != "" {
		q = q.Where("org_id = ?", wl.OrgID)
	}
	return q
}

// lease serves POST /internal/runs/lease: the oldest pending run, marked
// running under a new lease, or null when none waits. With runId and
// leaseId it extends the caller's lease on that run and answers it again.
func (q runQueue) lease(w http.ResponseWriter, r *http.Request) {
	wl, ok := queryWorkload(w, r)
	if !ok {
		return
	}
	var req obsproto.RunLeaseRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInternalBody)).Decode(&req); err != nil ||
		(req.RunID == "") != (req.LeaseID == "") || (req.RunID != "" && !isUUID(req.RunID)) {
		writeError(w, http.StatusBadRequest, "a JSON body is required: {} for a new run, or a run's runId and leaseId to extend its lease")
		return
	}
	ctx, now := r.Context(), q.now()
	db := q.db().WithContext(ctx)
	if req.RunID != "" {
		res := held(db.Model(&runRow{}), wl, req.RunID, req.LeaseID).Update("claimed_until", now.Add(runLease))
		switch {
		case res.Error != nil:
			q.fail(w, r, "extending a run's lease", res.Error)
		case res.RowsAffected == 0:
			writeError(w, http.StatusConflict, errNotHeld.Error())
		default:
			q.answer(w, r, wl, req.RunID, req.LeaseID, true)
		}
		return
	}
	claimed, err := dbx.ClaimRows(ctx, db, dbx.Claim{
		Table: runsTable, Key: []string{"id"}, Limit: 1, Now: now, Lease: runLease,
		Due: func(c *gorm.DB) *gorm.DB {
			c = c.Where("state = ? AND created_at >= ?", runPending, now.Add(-runDeadline))
			if wl.OrgID != "" {
				c = c.Where("org_id = ?", wl.OrgID)
			}
			return c.Order(runOrder)
		},
	})
	if err != nil {
		q.fail(w, r, "leasing a run", err)
		return
	}
	var ids []string
	if len(claimed.Keys) > 0 {
		// The run is still pending: a deadline may have failed it since it was chosen.
		res := db.Model(&runRow{}).Where("claimed_by = ? AND state = ?", claimed.Token, runPending).Updates(map[string]any{
			"state": runRunning, "attempts": gorm.Expr("attempts + 1"), "started_at": gorm.Expr("COALESCE(started_at, ?)", now),
		})
		if res.Error != nil {
			q.fail(w, r, "leasing a run", res.Error)
			return
		}
		if err := db.Model(&runRow{}).Where("claimed_by = ? AND state = ?", claimed.Token, runRunning).Pluck("id", &ids).Error; err != nil {
			q.fail(w, r, "leasing a run", err)
			return
		}
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, obsproto.RunLeaseResponse{})
		return
	}
	q.answer(w, r, wl, ids[0], claimed.Token, false)
}

// answer writes the lease of a run the caller holds. A run that can never be
// scored is failed: a new lease then answers null, and an extension 409.
func (q runQueue) answer(w http.ResponseWriter, r *http.Request, wl modkit.Workload, runID, leaseID string, extending bool) {
	ctx := r.Context()
	db := q.db().WithContext(ctx)
	var row runRow
	var mon monitorRow
	err := held(db, wl, runID, leaseID).Take(&row).Error
	if err == nil {
		err = db.Where("org_id = ? AND id = ?", row.OrgID, row.MonitorID).Take(&mon).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusConflict, errNotHeld.Error())
		return
	}
	if err != nil {
		q.fail(w, r, "reading a leased run", err)
		return
	}
	lease, err := q.build(ctx, row, mon)
	var failure runFailure
	switch {
	case errors.As(err, &failure):
		if err := q.end(db, wl, row, runFailed, failure.Error()); err != nil && !errors.Is(err, errNotHeld) {
			q.fail(w, r, "failing a run", err)
			return
		}
		q.log.WarnContext(ctx, "observability: a monitor run can't be scored", "org", row.OrgID, "run", row.ID, "reason", failure.Error())
		if extending {
			writeError(w, http.StatusConflict, "the run failed: "+failure.Error())
			return
		}
		writeJSON(w, http.StatusOK, obsproto.RunLeaseResponse{})
	case err != nil:
		q.fail(w, r, "reading a leased run", err)
	default:
		writeJSON(w, http.StatusOK, obsproto.RunLeaseResponse{Run: lease})
	}
}

// build is the lease of a held run: its monitor's organization, project and
// agent, its window, and its evaluators with their source and, for LLM
// judges, the judge connection.
func (q runQueue) build(ctx context.Context, row runRow, mon monitorRow) (*obsproto.RunLease, error) {
	evals, err := q.runEvaluators(ctx, row)
	if err != nil {
		return nil, err
	}
	lease := &obsproto.RunLease{
		ID: row.ID, LeaseID: deref(row.ClaimedBy), Attempt: row.Attempts, Deadline: row.CreatedAt.Add(runDeadline).UTC(),
		OrgID: row.OrgID, ProjectID: mon.ProjectID, AgentID: mon.AgentID, MonitorID: mon.ID,
		TraceStart: row.TraceStart.UTC(), TraceEnd: row.TraceEnd.UTC(), SamplingRate: float64(mon.SamplingPPM) / 1e6, Evaluators: evals,
	}
	if row.ClaimedUntil != nil {
		lease.LeaseExpires = row.ClaimedUntil.UTC()
	}
	for i := range evals {
		if evals[i].Kind != kindLLMJudge {
			continue
		}
		if lease.Judge == nil {
			if lease.Judge, err = q.judge(ctx, row.OrgID); err != nil {
				return nil, err
			}
		}
		if model, _ := evals[i].Config["model"].(string); model == "" {
			evals[i].Config["model"] = lease.Judge.Model
		}
	}
	return lease, nil
}

// runEvaluators are the run's evaluators: built-in ones by identifier, custom ones with their kind, level and source.
func (q runQueue) runEvaluators(ctx context.Context, row runRow) ([]obsproto.RunEvaluator, error) {
	if len(row.Evaluators) == 0 {
		return nil, runFailure("the run has no evaluators")
	}
	var custom []string
	for _, ev := range row.Evaluators {
		if catalog.Get(ev.Identifier) == nil {
			custom = append(custom, ev.Identifier)
		}
	}
	byID := map[string]evaluatorRow{}
	if len(custom) > 0 {
		var rows []evaluatorRow
		if err := q.db().WithContext(ctx).Where("org_id = ? AND identifier IN ?", row.OrgID, custom).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, c := range rows {
			byID[c.Identifier] = c
		}
	}
	out := make([]obsproto.RunEvaluator, 0, len(row.Evaluators))
	for _, ev := range row.Evaluators {
		e := obsproto.RunEvaluator{Name: ev.DisplayName, Identifier: ev.Identifier, Config: maps.Clone(ev.Config)}
		if e.Config == nil {
			e.Config = map[string]any{}
		}
		if b := catalog.Get(ev.Identifier); b != nil {
			e.Builtin, e.Kind, e.Level = true, b.Type, b.Level
		} else if c, ok := byID[ev.Identifier]; ok {
			e.Kind, e.Level, e.Source = c.Kind, c.Level, c.Source
		} else {
			return nil, runFailure(fmt.Sprintf("the evaluator %q no longer exists", ev.Identifier))
		}
		out = append(out, e)
	}
	return out, nil
}

// judge is the organization's judge connection, with its key from the secret store.
func (q runQueue) judge(ctx context.Context, orgID string) (*obsproto.JudgeConnection, error) {
	var row judgeConnectionRow
	err := q.db().WithContext(ctx).Where("org_id = ?", orgID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, runFailure("an evaluator is an LLM judge, but no judge connection is set: an Agent Manager Admin sets it")
	}
	if err != nil {
		return nil, err
	}
	conn := &obsproto.JudgeConnection{BaseURL: row.BaseURL, Model: row.Model}
	if row.HasAPIKey {
		key, err := q.secrets().Get(ctx, orgID, judgeKeyPath)
		if errors.Is(err, modkit.ErrNotFound) {
			return nil, runFailure("the judge connection's key is missing: an Agent Manager Admin sets it again")
		}
		if err != nil {
			return nil, err
		}
		conn.APIKey = key
	}
	return conn, nil
}

// report serves POST /internal/runs/report: the run the caller holds ends
// with the report's state, error and totals. Any other run, or a run no
// longer running, answers 409 and keeps what it has.
func (q runQueue) report(w http.ResponseWriter, r *http.Request) {
	wl, ok := queryWorkload(w, r)
	if !ok {
		return
	}
	var rep obsproto.RunReport
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRunReport))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil || !isUUID(rep.RunID) || rep.LeaseID == "" {
		writeError(w, http.StatusBadRequest, "a run report is a JSON object of runId, leaseId, state, error and totals, and nothing else")
		return
	}
	ctx := r.Context()
	var row runRow
	err := q.db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := held(tx, wl, rep.RunID, rep.LeaseID).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotHeld
			}
			return err
		}
		totals, err := checkReport(rep, row)
		if err != nil {
			return err
		}
		if err := q.end(tx, wl, row, rep.State, rep.Error); err != nil {
			return err
		}
		if len(totals) == 0 {
			return nil
		}
		return tx.Create(&totals).Error
	})
	var bad badRequest
	switch {
	case errors.Is(err, errNotHeld):
		writeError(w, http.StatusConflict, errNotHeld.Error())
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Error())
	case err != nil:
		q.fail(w, r, "storing a run's report", err)
	default:
		q.log.InfoContext(ctx, "observability: a monitor run ended", "org", row.OrgID, "run", row.ID, "state", rep.State)
		w.WriteHeader(http.StatusNoContent)
	}
}

// end moves a held run to state with message, if the caller still holds it.
func (q runQueue) end(db *gorm.DB, wl modkit.Workload, row runRow, state, message string) error {
	fields := map[string]any{"state": state, "completed_at": q.now(), "error": nil}
	if message = cut(strings.TrimSpace(message), maxRunError); message != "" {
		fields["error"] = message
	}
	res := held(db.Model(&runRow{}), wl, row.ID, deref(row.ClaimedBy)).Updates(fields)
	if res.Error == nil && res.RowsAffected == 0 {
		return errNotHeld
	}
	return res.Error
}

// checkReport checks a report against its run and returns the totals to store.
func checkReport(rep obsproto.RunReport, row runRow) ([]runTotalRow, error) {
	switch {
	case rep.State != obsproto.RunSuccess && rep.State != obsproto.RunFailed:
		return nil, badRequest("state must be success or failed")
	case rep.State == obsproto.RunFailed && strings.TrimSpace(rep.Error) == "":
		return nil, badRequest("a failed run's report needs its error")
	case len(rep.Totals) > len(row.Evaluators):
		return nil, badRequest("a report has at most one totals entry for each of the run's evaluators")
	}
	identifiers := map[string]string{}
	for _, ev := range row.Evaluators {
		identifiers[ev.DisplayName] = ev.Identifier
	}
	out := make([]runTotalRow, 0, len(rep.Totals))
	seen := map[string]bool{}
	for i, t := range rep.Totals {
		prefix := fmt.Sprintf("totals[%d]", i)
		id, ok := identifiers[t.Evaluator]
		scored := t.Total - t.Skipped - t.Failed
		switch {
		case !ok:
			return nil, badRequest(prefix + ": the run has no evaluator of that name")
		case seen[t.Evaluator]:
			return nil, badRequest(prefix + ": the evaluator already has totals")
		case t.Level != "trace" && t.Level != "agent" && t.Level != "llm":
			return nil, badRequest(prefix + ": level must be trace, agent or llm")
		case t.Total < 0 || t.Skipped < 0 || t.Failed < 0 || t.Total > maxRunTotal || scored < 0:
			return nil, badRequest(prefix + ": total, skipped and failed must be counts, with skipped and failed within total")
		case (scored == 0) != (t.Mean == nil):
			return nil, badRequest(prefix + ": mean is null exactly when nothing was scored")
		case t.Mean != nil && !(*t.Mean >= 0 && *t.Mean <= 1):
			return nil, badRequest(prefix + ": mean must be from 0 to 1")
		}
		seen[t.Evaluator] = true
		total := runTotalRow{
			OrgID: row.OrgID, RunID: row.ID, DisplayName: t.Evaluator, Identifier: id, Level: t.Level,
			Total: t.Total, Skipped: t.Skipped, Failed: t.Failed,
		}
		if t.Mean != nil {
			ppm := int(math.Round(*t.Mean * 1e6))
			total.MeanPPM = &ppm
		}
		out = append(out, total)
	}
	return out, nil
}

// expireRuns fails runs past their deadline, and returns a run whose lease
// ended to pending, or fails it after its third lease.
func expireRuns(ctx context.Context, db *gorm.DB, now time.Time) error {
	db = db.WithContext(ctx)
	failed := func(message string) map[string]any {
		return map[string]any{"state": runFailed, "error": message, "completed_at": now}
	}
	cutoff := now.Add(-runDeadline)
	for _, step := range []struct {
		where  string
		args   []any
		fields map[string]any
	}{
		{"state = ? AND created_at < ?", []any{runPending, cutoff}, failed(errNotStarted)},
		{"state = ? AND created_at < ?", []any{runRunning, cutoff}, failed(errTooLong)},
		{"state = ? AND claimed_until < ? AND attempts >= ?", []any{runRunning, now, maxRunAttempts}, failed(errNoReport)},
		{
			"state = ? AND claimed_until < ? AND attempts < ?",
			[]any{runRunning, now, maxRunAttempts},
			map[string]any{"state": runPending, "claimed_by": nil, "claimed_until": nil},
		},
	} {
		if err := db.Model(&runRow{}).Where(step.where, step.args...).Updates(step.fields).Error; err != nil {
			return err
		}
	}
	return nil
}

// fail answers a failure the caller can't fix with 500, logging it.
func (q runQueue) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	q.log.ErrorContext(r.Context(), "observability: "+what+" failed", "error", err)
	writeError(w, http.StatusInternalServerError, what+" failed")
}

// deref is *s, or "" for nil.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// cut is s cut to at most n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
