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

import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const view = vi.hoisted(() => ({ installed: true, pushSnackBar: vi.fn() }));

vi.mock("@agent-management-platform/views", () => ({
  useSnackBar: () => ({ pushSnackBar: view.pushSnackBar }),
  useIsUIModuleInstalled: () => view.installed,
}));
vi.mock("@agent-management-platform/auth", () => ({
  useAuthHooks: () => ({ getToken: async () => "t", isAuthenticated: true, logout: vi.fn() }),
}));
vi.mock("../../acp-core/hooks/telemetry", () => ({
  ConsoleAction: {}, markSessionExpired: vi.fn(), useTrack: () => ({ track: vi.fn() }),
}));
vi.mock("../apis/connection", () => ({
  createObservabilityCredential: vi.fn(async () => ({ credential: "id.secret" })),
  getObservabilityConnection: vi.fn(async () => ({ status: "on", connected: false })),
  observerAnswers: vi.fn(async () => true),
  updateObservabilityConnection: vi.fn(async () => ({ status: "off" })),
}));

import { getObservabilityConnection, observerAnswers } from "../apis/connection";
import {
  useCreateObservabilityCredential,
  useObservabilityConnection,
  useObserverAnswers,
  useUpdateObservabilityConnection,
} from "./connection";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const KEY = ["observability-connection"];

let root: Root;
let client: QueryClient;

async function render<T>(useHook: () => T): Promise<{ current: T }> {
  const result = {} as { current: T };
  const Probe = () => {
    result.current = useHook();
    return null;
  };
  await act(async () =>
    root.render(createElement(QueryClientProvider, { client }, createElement(Probe))),
  );
  return result;
}

const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  view.installed = true;
  client = new QueryClient();
  root = createRoot(document.createElement("div"));
});

afterEach(() => {
  act(() => root.unmount());
  vi.useRealTimers();
});

describe("useObservabilityConnection", () => {
  const useConnection = () => {
    const { data, error } = useObservabilityConnection();
    return { data, error };
  };

  it("reads the connection again every few seconds", async () => {
    const result = await render(useConnection);
    await wait(10);
    expect(result.current.data).toMatchObject({ connected: false });
    vi.mocked(getObservabilityConnection).mockResolvedValueOnce({ connected: true } as never);
    await wait(3000);
    expect(result.current.data).toMatchObject({ connected: true });
  });

  it("asks nothing while the module is off", async () => {
    view.installed = false;
    await render(useConnection);
    await wait(10_000);
    expect(getObservabilityConnection).not.toHaveBeenCalled();
  });

  it("asks once, quietly, when it may not read it", async () => {
    vi.mocked(getObservabilityConnection).mockRejectedValueOnce(
      Object.assign(new Error("forbidden"), { status: 403 }),
    );
    const result = await render(useConnection);
    await wait(10_000);
    expect(result.current.error).toMatchObject({ status: 403 });
    expect(getObservabilityConnection).toHaveBeenCalledTimes(1);
    expect(view.pushSnackBar).not.toHaveBeenCalled();
  });
});

describe("useObserverAnswers", () => {
  it("checks an address, once there is one", async () => {
    await render(() => useObserverAnswers(undefined));
    await wait(10);
    expect(observerAnswers).not.toHaveBeenCalled();
    const result = await render(() => useObserverAnswers("https://obs.example.com"));
    await wait(10);
    expect(observerAnswers).toHaveBeenCalledWith("https://obs.example.com");
    expect(result.current).toBe(true);
  });
});

describe("useUpdateObservabilityConnection", () => {
  it.each([
    [{ enabled: false }, "Observability turned off"],
    [{ enabled: true }, "Observability turned on"],
    [{ publicUrl: "" }, "Public URL saved"],
  ])("%o shows the new state, says so, and reads the addresses again", async (body, message) => {
    client.setQueryData(["observability-setup"], {});
    client.setQueryData(["trace-source", "org", "proj", "agent"], {});
    const result = await render(useUpdateObservabilityConnection);
    await act(async () => {
      await result.current.mutateAsync(body);
    });
    expect(client.getQueryData(KEY)).toEqual({ status: "off" });
    expect(client.getQueryState(["observability-setup"])?.isInvalidated).toBe(true);
    expect(
      client.getQueryState(["trace-source", "org", "proj", "agent"])?.isInvalidated,
    ).toBe(true);
    expect(view.pushSnackBar).toHaveBeenCalledWith({ message, type: "success" });
  });
});

describe("useCreateObservabilityCredential", () => {
  it("gives the credential to its caller alone", async () => {
    client.setQueryData(KEY, { connected: true });
    const result = await render(useCreateObservabilityCredential);
    let made: unknown;
    await act(async () => {
      made = await result.current.mutateAsync();
    });
    expect(made).toEqual({ credential: "id.secret" });
    expect(client.getQueryData(KEY)).toEqual({ connected: false });
    expect(client.getQueryState(KEY)?.isInvalidated).toBe(true);
    await act(async () => root.render(null));
    await wait(1000);
    expect(JSON.stringify(client.getMutationCache().getAll().map((m) => m.state))).not.toContain(
      "id.secret",
    );
  });
});
