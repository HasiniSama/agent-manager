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

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getTraceSource, type TraceReader, type TraceScope } from "../apis/traceAccess";
import { useTraceReader } from "./traceAccess";

// The signed-in session useAuthHooks reports.
const auth = vi.hoisted(() => ({ getToken: vi.fn<() => Promise<string>>() }));

vi.mock("@agent-management-platform/auth", () => ({ useAuthHooks: () => auth }));
vi.mock("../apis/traceAccess", () => ({ getTraceSource: vi.fn() }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const SCOPE: TraceScope = { organization: "org", project: "proj", agent: "bot" };
const SOURCE = { queryUrl: "http://localhost:9098", projectId: "p-1", agentId: "a-1" };

const mockSource = vi.mocked(getTraceSource);

let root: Root | undefined;
let reader: TraceReader;
let client: QueryClient;

/** Renders useTraceReader for scope. */
function render(scope: Partial<TraceScope> | undefined) {
  function Probe() {
    reader = useTraceReader(scope);
    return null;
  }
  root ??= createRoot(document.createElement("div"));
  act(() => {
    root!.render(
      <QueryClientProvider client={client}>
        <Probe />
      </QueryClientProvider>,
    );
  });
}

beforeEach(() => {
  client = new QueryClient();
  mockSource.mockReset();
  mockSource.mockResolvedValue(SOURCE);
  auth.getToken.mockReset();
  auth.getToken.mockResolvedValue("user-token");
});

afterEach(() => {
  act(() => root?.unmount());
  root = undefined;
});

describe("useTraceReader", () => {
  it("gives the agent's source with the latest user token, looking the source up once", async () => {
    render(SCOPE);
    await expect(reader()).resolves.toEqual({ ...SOURCE, token: "user-token" });
    auth.getToken.mockResolvedValue("renewed-user-token");
    await expect(reader()).resolves.toEqual({ ...SOURCE, token: "renewed-user-token" });
    expect(mockSource).toHaveBeenCalledTimes(1);
    expect(mockSource).toHaveBeenCalledWith(SCOPE, auth.getToken);
  });

  it("looks another agent's source up", async () => {
    render(SCOPE);
    await reader();
    mockSource.mockResolvedValue({ ...SOURCE, agentId: "a-2" });
    render({ ...SCOPE, agent: "another" });
    await expect(reader()).resolves.toMatchObject({ agentId: "a-2" });
  });

  it("fails with the lookup's error and looks it up again next time", async () => {
    const err = new Error("HTTP error! status: 500");
    mockSource.mockRejectedValueOnce(err);
    render(SCOPE);
    await expect(reader()).rejects.toBe(err);
    await expect(reader()).resolves.toMatchObject(SOURCE);
  });

  it("leaves retries to the query that reads, whatever the app's default", async () => {
    client = new QueryClient({ defaultOptions: { queries: { retry: 3, retryDelay: 0 } } });
    mockSource.mockRejectedValue(new Error("HTTP error! status: 500"));
    render(SCOPE);
    await expect(reader()).rejects.toThrow("HTTP error! status: 500");
    expect(mockSource).toHaveBeenCalledTimes(1);
  });

  it("refuses while the scope is incomplete", async () => {
    render({ organization: "org", project: "proj" });
    await expect(reader()).rejects.toThrow("Missing required parameters");
    expect(mockSource).not.toHaveBeenCalled();
  });
});
