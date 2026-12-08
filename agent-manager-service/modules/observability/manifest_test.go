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
	"slices"
	"testing"

	"github.com/wso2/agent-manager/agent-manager-service/modules/observability/obsproto"
	"github.com/wso2/agent-manager/agent-manager-service/rbac"
)

// TestUserTracesScope: the scope amp-observer asks of a user token is
// the module's permission to read traces.
func TestUserTracesScope(t *testing.T) {
	if got := rbac.Permission(TracesRead).Scope(); got != obsproto.UserTracesScope {
		t.Errorf("a user token carries %q, amp-observer asks for %q", got, obsproto.UserTracesScope)
	}
}

// TestWorkloads: amp-observer is the only workload; it isn't required, as
// observability may not be set up, and holds only the scopes of its own calls,
// never traces.read.
func TestWorkloads(t *testing.T) {
	ws := (module{}).Manifest().Workloads
	if len(ws) != 1 || ws[0].Name != QueryWorkload || ws[0].Required {
		t.Fatalf("workloads = %+v, want only amp-observer, not required", ws)
	}
	if !slices.Equal(ws[0].Scopes, []string{obsproto.ScopeTracesDelete, obsproto.ScopeHealthReport}) {
		t.Errorf("amp-observer's scopes = %v", ws[0].Scopes)
	}
	if !slices.Equal(ws[0].Protocols, []string{obsproto.Protocol}) {
		t.Errorf("amp-observer speaks %v", ws[0].Protocols)
	}
}
