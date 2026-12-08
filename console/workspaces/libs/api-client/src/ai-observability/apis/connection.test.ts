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

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { httpGET, httpPATCH, httpPOST } from "../../shared/utils";
import {
  createObservabilityCredential,
  getObservabilityConnection,
  observerAnswers,
  updateObservabilityConnection,
} from "./connection";

vi.mock("../../shared/utils", () => ({
  httpGET: vi.fn(),
  httpPATCH: vi.fn(),
  httpPOST: vi.fn(),
  moduleBase: (module: string) => `/m/${module}`,
}));

const getToken = async () => "token";
const answer = (body: unknown) => Promise.resolve(new Response(JSON.stringify(body)));

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("the observability connection's API", () => {
  it("reads the connection", async () => {
    vi.mocked(httpGET).mockReturnValue(answer({ status: "on" }));
    await expect(getObservabilityConnection(getToken)).resolves.toEqual({ status: "on" });
    expect(httpGET).toHaveBeenCalledWith("/m/observability/connection", { token: "token" });
  });

  it("changes the connection", async () => {
    vi.mocked(httpPATCH).mockReturnValue(answer({ status: "off" }));
    await expect(updateObservabilityConnection({ enabled: false }, getToken)).resolves.toEqual({
      status: "off",
    });
    expect(httpPATCH).toHaveBeenCalledWith(
      "/m/observability/connection",
      { enabled: false },
      { token: "token" },
    );
  });

  it("makes a credential", async () => {
    vi.mocked(httpPOST).mockReturnValue(answer({ credential: "id.secret" }));
    await expect(createObservabilityCredential(getToken)).resolves.toEqual({
      credential: "id.secret",
    });
    expect(httpPOST).toHaveBeenCalledWith(
      "/m/observability/connection/credential",
      {},
      { token: "token" },
    );
  });

  it("calls without a token when there is none", async () => {
    vi.mocked(httpGET).mockReturnValue(answer({}));
    vi.mocked(httpPATCH).mockReturnValue(answer({}));
    vi.mocked(httpPOST).mockReturnValue(answer({}));
    await getObservabilityConnection();
    await updateObservabilityConnection({});
    await createObservabilityCredential();
    expect(vi.mocked(httpGET).mock.lastCall?.[1].token).toBeUndefined();
    expect(vi.mocked(httpPATCH).mock.lastCall?.[2].token).toBeUndefined();
    expect(vi.mocked(httpPOST).mock.lastCall?.[2].token).toBeUndefined();
  });
});

describe("observerAnswers", () => {
  it.each([
    ["it answers", () => Promise.resolve(new Response("ok")), true],
    ["something else answers", () => Promise.resolve(new Response("", { status: 404 })), false],
    ["nothing answers", () => Promise.reject(new TypeError("Failed to fetch")), false],
  ])("when %s", async (_, respond, want) => {
    const fetchMock = vi.fn(respond);
    vi.stubGlobal("fetch", fetchMock);
    await expect(observerAnswers("https://obs.example.com")).resolves.toBe(want);
    // No token goes to it.
    expect(fetchMock).toHaveBeenCalledWith("https://obs.example.com/healthz", {
      cache: "no-store",
    });
  });
});
