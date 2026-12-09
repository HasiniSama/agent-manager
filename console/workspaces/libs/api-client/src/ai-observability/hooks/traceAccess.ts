/**
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

import { useCallback, useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useAuthHooks } from "@agent-management-platform/auth";
import { getTraceSource, type TraceReader, type TraceScope } from "../apis/traceAccess";

/** How long a looked-up trace source is used before it is looked up again. */
const SOURCE_STALE_TIME = 60_000;

/** Readers of agents' traces, with the signed-in user's token. */
export function useTraceReaders(): (scope: TraceScope) => TraceReader {
  const { getToken } = useAuthHooks();
  const queryClient = useQueryClient();
  return useCallback(
    (scope: TraceScope) => async () => {
      const source = await queryClient.fetchQuery({
        queryKey: ["trace-source", scope.organization, scope.project, scope.agent],
        queryFn: () => getTraceSource(scope, getToken),
        staleTime: SOURCE_STALE_TIME,
        // The query reading the traces retries.
        retry: false,
      });
      return { ...source, token: await getToken() };
    },
    [getToken, queryClient],
  );
}

/** A reader of scope's traces; it refuses while scope is incomplete. */
export function useTraceReader(scope: Partial<TraceScope> | undefined): TraceReader {
  const readerFor = useTraceReaders();
  const { organization, project, agent } = scope ?? {};
  return useMemo(
    () =>
      organization && project && agent
        ? readerFor({ organization, project, agent })
        : () => Promise.reject(new Error("Missing required parameters")),
    [readerFor, organization, project, agent],
  );
}
