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

import { beforeEach, describe, expect, it, vi } from "vitest";
import { httpGET } from "../../shared/utils";
import { getTraceSource } from "./traceAccess";

vi.mock("../../shared/utils", async () => ({
  httpGET: vi.fn(),
  moduleBase: (module: string) => `/m/${module}`,
  SERVICE_BASE: "/api/v1",
  encodeRequired: (value: string) => encodeURIComponent(value),
}));

const SCOPE = { organization: "org", project: "proj", agent: "bot" };

const ANSWERS: Record<string, unknown> = {
  "/m/observability/setup": { otlpEndpoint: "http://localhost:4318", queryUrl: "http://localhost:9098" },
  "/api/v1/projects/proj": { metadata: { name: "proj", uid: "p-1" } },
  "/api/v1/agents/bot": { metadata: { name: "bot", uid: "a-1" } },
};

const mockGET = vi.mocked(httpGET);

/** Answers each path from answers, and 404 to any other. */
function answer(answers: Record<string, unknown>) {
  mockGET.mockImplementation(async (path) => {
    if (!(path in answers)) throw Object.assign(new Error("HTTP error! status: 404"), { status: 404 });
    return new Response(JSON.stringify(answers[path]));
  });
}

beforeEach(() => {
  mockGET.mockReset();
  answer(ANSWERS);
});

describe("getTraceSource", () => {
  it("gives the query URL and the project's and agent's IDs", async () => {
    await expect(getTraceSource(SCOPE, async () => "user-token")).resolves.toEqual({
      queryUrl: "http://localhost:9098",
      projectId: "p-1",
      agentId: "a-1",
    });
    expect(mockGET).toHaveBeenCalledWith("/api/v1/agents/bot", {
      searchParams: { project: "proj" },
      token: "user-token",
    });
    for (const [, params] of mockGET.mock.calls) expect(params.token).toBe("user-token");
  });

  it.each(Object.keys(ANSWERS))("fails without %s", async (missing) => {
    answer(Object.fromEntries(Object.entries(ANSWERS).filter(([path]) => path !== missing)));
    await expect(getTraceSource(SCOPE)).rejects.toMatchObject({ status: 404 });
  });

  it("fails when an ID is missing", async () => {
    answer({ ...ANSWERS, "/api/v1/agents/bot": { metadata: { name: "bot" } } });
    await expect(getTraceSource(SCOPE)).rejects.toThrow("no ID");
  });
});
