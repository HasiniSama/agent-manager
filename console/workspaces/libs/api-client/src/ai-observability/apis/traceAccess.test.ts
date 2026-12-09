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

vi.mock("../../shared/utils", () => ({
  httpGET: vi.fn(),
  moduleBase: (module: string) => `/m/${module}`,
}));

const SCOPE = { organization: "org", project: "proj", agent: "bot" };

const TARGET = { queryUrl: "http://localhost:9098", projectId: "p-1", agentId: "a-1" };

const mockGET = vi.mocked(httpGET);

beforeEach(() => {
  mockGET.mockReset();
  mockGET.mockResolvedValue(new Response(JSON.stringify(TARGET)));
});

describe("getTraceSource", () => {
  it("asks the observability module, with the names and the token", async () => {
    await expect(getTraceSource(SCOPE, async () => "user-token")).resolves.toEqual(TARGET);
    expect(mockGET).toHaveBeenCalledTimes(1);
    expect(mockGET).toHaveBeenCalledWith("/m/observability/target", {
      searchParams: { project: "proj", agent: "bot" },
      token: "user-token",
    });
  });

  it("passes on httpGET's error", async () => {
    const err = Object.assign(new Error("HTTP error! status: 404"), { status: 404 });
    mockGET.mockRejectedValue(err);
    await expect(getTraceSource(SCOPE)).rejects.toBe(err);
  });

  it.each(Object.keys(TARGET))("fails without %s", async (missing) => {
    const partial = Object.fromEntries(Object.entries(TARGET).filter(([key]) => key !== missing));
    mockGET.mockResolvedValue(new Response(JSON.stringify(partial)));
    await expect(getTraceSource(SCOPE)).rejects.toThrow("no query URL or ID");
  });
});
