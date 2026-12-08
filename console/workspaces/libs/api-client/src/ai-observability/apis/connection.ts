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

import type {
  ObservabilityConnection,
  ObservabilityConnectionUpdate,
} from "@agent-management-platform/types";
import { httpGET, httpPATCH, httpPOST, moduleBase } from "../../shared/utils";

const CONNECTION = `${moduleBase("observability")}/connection`;

/** How observability is set up, and whether it is connected. */
export async function getObservabilityConnection(
  getToken?: () => Promise<string>,
): Promise<ObservabilityConnection> {
  const token = getToken ? await getToken() : undefined;
  const res = await httpGET(CONNECTION, { token });
  return res.json();
}

/** Changes the public URL, or turns observability on or off. */
export async function updateObservabilityConnection(
  body: ObservabilityConnectionUpdate,
  getToken?: () => Promise<string>,
): Promise<ObservabilityConnection> {
  const token = getToken ? await getToken() : undefined;
  const res = await httpPATCH(CONNECTION, body, { token });
  return res.json();
}

/** Makes amp-observer's credential, which replaces the one before and is shown only here. */
export async function createObservabilityCredential(
  getToken?: () => Promise<string>,
): Promise<{ credential: string }> {
  const token = getToken ? await getToken() : undefined;
  const res = await httpPOST(`${CONNECTION}/credential`, {}, { token });
  return res.json();
}

/** Whether amp-observer answers this browser at url. */
export async function observerAnswers(url: string): Promise<boolean> {
  try {
    const res = await fetch(`${url}/healthz`, { cache: "no-store" });
    return res.ok;
  } catch {
    return false;
  }
}
