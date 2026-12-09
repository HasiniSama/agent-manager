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
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/catalog"
	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/observabilityspec"
)

// TestTypesMatchTheSpec: each type a handler reads or writes has the JSON
// fields of its model in api/openapi.yaml, and always sends a field the spec requires.
func TestTypesMatchTheSpec(t *testing.T) {
	for _, pair := range []struct {
		ours, spec any
		response   bool
	}{
		{AgentSetup{}, observabilityspec.AgentSetup{}, true},
		{TraceTarget{}, observabilityspec.TraceTarget{}, true},
		{EvaluatorResponse{}, observabilityspec.EvaluatorResponse{}, true},
		{catalog.ConfigParam{}, observabilityspec.EvaluatorConfigParam{}, true},
		{EvaluatorListResponse{}, observabilityspec.EvaluatorListResponse{}, true},
		{MonitorEvaluator{}, observabilityspec.MonitorEvaluator{}, true},
		{MonitorResponse{}, observabilityspec.MonitorResponse{}, true},
		{MonitorListResponse{}, observabilityspec.MonitorListResponse{}, true},
		{RunResponse{}, observabilityspec.MonitorRunResponse{}, true},
		{ScoreSummary{}, observabilityspec.EvaluatorScoreSummary{}, true},
		{RunListResponse{}, observabilityspec.MonitorRunListResponse{}, true},
		{JudgeConnectionResponse{}, observabilityspec.JudgeConnectionResponse{}, true},
		{CreateEvaluatorRequest{}, observabilityspec.CreateEvaluatorRequest{}, false},
		{UpdateEvaluatorRequest{}, observabilityspec.UpdateEvaluatorRequest{}, false},
		{CreateMonitorRequest{}, observabilityspec.CreateMonitorRequest{}, false},
		{UpdateMonitorRequest{}, observabilityspec.UpdateMonitorRequest{}, false},
		{JudgeConnectionRequest{}, observabilityspec.JudgeConnectionRequest{}, false},
	} {
		name := reflect.TypeOf(pair.ours).Name()
		ours, spec := jsonFields(reflect.TypeOf(pair.ours)), jsonFields(reflect.TypeOf(pair.spec))
		require.NotEmpty(t, spec, name)
		assert.Equal(t, slices.Sorted(maps.Keys(spec)), slices.Sorted(maps.Keys(ours)), name)
		if !pair.response {
			continue
		}
		for field, optional := range spec {
			assert.False(t, !optional && ours[field], "%s.%s: the spec requires it, so it can't be omitempty", name, field)
		}
	}

	rec := httptest.NewRecorder()
	writeError(rec, http.StatusBadRequest, "bad")
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, slices.Sorted(maps.Keys(jsonFields(reflect.TypeOf(observabilityspec.ErrorResponse{})))), slices.Sorted(maps.Keys(body)), "an error")
}

// jsonFields maps a struct's JSON field names to whether they are omitempty.
func jsonFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := range t.NumField() {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		out[name] = strings.Contains(opts, "omitempty")
	}
	return out
}
