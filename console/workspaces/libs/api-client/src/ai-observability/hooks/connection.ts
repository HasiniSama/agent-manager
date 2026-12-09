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

import { useQueryClient } from "@tanstack/react-query";
import { useAuthHooks } from "@agent-management-platform/auth";
import type {
  ObservabilityConnection,
  ObservabilityConnectionUpdate,
} from "@agent-management-platform/types";
import { useApiMutation, useApiQuery } from "../../shared/react-query-notifications";
import { useUIModulePresent } from "../../shared/useUIModulePresent";
import {
  createObservabilityCredential,
  getObservabilityConnection,
  observerAnswers,
  updateObservabilityConnection,
} from "../apis/connection";

const CONNECTION_KEY = ["observability-connection"];
const POLL_INTERVAL = 3000;
const ADDRESS_CHECK_INTERVAL = 30_000;

/** How observability is set up and whether it is connected, read again every few seconds. */
export function useObservabilityConnection() {
  const present = useUIModulePresent("ai-observability");
  const { getToken } = useAuthHooks();
  return useApiQuery<ObservabilityConnection>({
    queryKey: CONNECTION_KEY,
    queryFn: () => getObservabilityConnection(getToken),
    enabled: present,
    retry: false,
    // The page reports a failure itself.
    silent: true,
    refetchInterval: (q) =>
      q.state.status === "error" && q.state.data === undefined ? false : POLL_INTERVAL,
  });
}

/** Whether amp-observer answers this browser at url; undefined until it is known. */
export function useObserverAnswers(url: string | undefined): boolean | undefined {
  const { data } = useApiQuery<boolean>({
    queryKey: ["observer-answers", url],
    queryFn: () => observerAnswers(url ?? ""),
    enabled: !!url,
    refetchInterval: ADDRESS_CHECK_INTERVAL,
  });
  return data;
}

/** Changes the public URL, or turns observability on or off. */
export function useUpdateObservabilityConnection() {
  const { getToken } = useAuthHooks();
  const queryClient = useQueryClient();
  return useApiMutation<ObservabilityConnection, unknown, ObservabilityConnectionUpdate>({
    successMessage: (_, { enabled }) => {
      if (enabled === undefined) return "Public URL saved";
      return enabled ? "Observability turned on" : "Observability turned off";
    },
    mutationFn: (body) => updateObservabilityConnection(body, getToken),
    onSuccess: (connection) => {
      queryClient.setQueryData(CONNECTION_KEY, connection);
      void queryClient.invalidateQueries({ queryKey: ["observability-setup"] });
      void queryClient.invalidateQueries({ queryKey: ["trace-source"] });
    },
  });
}

/** Makes amp-observer's credential, which the caller shows once. */
export function useCreateObservabilityCredential() {
  const { getToken } = useAuthHooks();
  const queryClient = useQueryClient();
  return useApiMutation<{ credential: string }>({
    mutationFn: () => createObservabilityCredential(getToken),
    // The caller alone keeps the credential.
    gcTime: 0,
    showError: false,
    onSuccess: () => {
      // What was connected used the old one.
      queryClient.setQueryData<ObservabilityConnection>(
        CONNECTION_KEY,
        (c) => c && { ...c, connected: false },
      );
      void queryClient.invalidateQueries({ queryKey: CONNECTION_KEY });
      void queryClient.invalidateQueries({ queryKey: ["observability-setup"] });
    },
  });
}
