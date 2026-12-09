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

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import type { ObservabilityConnection } from "@agent-management-platform/types";

const state = vi.hoisted(() => ({
  connection: undefined as ObservabilityConnection | undefined,
  error: null as unknown,
  refetch: vi.fn(),
  update: vi.fn(),
  updateError: null as unknown,
  createCredential: vi.fn(),
  answers: undefined as boolean | undefined,
  checked: [] as (string | undefined)[],
  copied: [] as string[],
  canCopy: true,
  confirm: vi.fn(),
}));

// MUI renders are slow on a busy machine; leave headroom over the 5s default.
vi.setConfig({ testTimeout: 30_000 });

vi.mock("@agent-management-platform/api-client", () => ({
  useObservabilityConnection: () => ({
    data: state.connection,
    error: state.error,
    isLoading: !state.connection && !state.error,
    refetch: state.refetch,
  }),
  useUpdateObservabilityConnection: () => ({
    mutate: state.update,
    mutateAsync: state.update,
    isPending: false,
    error: state.updateError,
  }),
  useCreateObservabilityCredential: () => ({ mutateAsync: state.createCredential }),
  useObserverAnswers: (url: string | undefined) => {
    state.checked.push(url);
    return state.answers;
  },
}));
vi.mock("@agent-management-platform/shared-component", () => ({
  copyToClipboard: async (text: string) => {
    if (state.canCopy) state.copied.push(text);
    return state.canCopy;
  },
  formatRelativeTime: (value: string | undefined, options?: { fallback?: string }) =>
    value ? "2 minutes ago" : options?.fallback,
  getErrorMessage: (e: Error) => e.message,
  useConfirmationDialog: () => ({ addConfirmation: state.confirm }),
  useUnsavedChangesGuard: () => ({ allowNavigation: (go: () => void) => go() }),
}));
vi.mock("@agent-management-platform/types", async (original) => ({
  ...(await original<object>()),
  globalConfig: { apiBaseUrl: "http://localhost:9000", authMode: "idp", authConfig: { baseUrl: "https://idp" } },
}));

import { ObservabilityOrganization } from "./index";

const HOME = "/org/acme/observability";
const SECRET = "cred-id.cred-secret";

const connection = (over: Partial<ObservabilityConnection> = {}): ObservabilityConnection => ({
  status: "on",
  publicUrl: "",
  otlpEndpoint: { url: "http://localhost:4318" },
  queryUrl: { url: "http://localhost:9098" },
  image: "ghcr.io/wso2/amp-observability:v1.2.0",
  connected: true,
  lastReportAt: "2026-12-09T00:00:00Z",
  storeReachable: true,
  newestSpan: "2026-12-09T00:00:00Z",
  ...over,
});
const notSetUp = () =>
  connection({ status: "not_set_up", connected: false, lastReportAt: undefined });

const Location = () => <div data-testid="location">{useLocation().pathname}</div>;
const path = () => screen.getByTestId("location").textContent;
const text = () => document.body.textContent ?? "";
const click = (name: string) =>
  fireEvent.click(
    screen.queryByRole("button", { name }) ?? screen.getByRole("link", { name }),
  );
const publicUrl = () => screen.getByPlaceholderText("https://observability.example.com");

const tree = (at: string) => (
  <MemoryRouter
    initialEntries={[at]}
    future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
  >
    <Routes>
      <Route path="/org/:orgId/observability/*" element={<ObservabilityOrganization />} />
    </Routes>
    <Location />
  </MemoryRouter>
);
const open = (at = HOME) => {
  const view = render(tree(at));
  return { rerender: () => view.rerender(tree(at)) };
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  state.connection = connection();
  state.error = null;
  state.updateError = null;
  state.answers = undefined;
  state.checked = [];
  state.copied = [];
  state.canCopy = true;
  state.update.mockResolvedValue({});
  state.createCredential.mockImplementation(async () => {
    state.connection = { ...state.connection!, connected: false };
    return { credential: SECRET };
  });
});

describe("the Observability page", () => {
  it("offers to set up observability", () => {
    state.connection = notSetUp();
    open();
    expect(screen.getByText("Observability isn't set up")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Reconfigure" })).not.toBeInTheDocument();
    click("Set up observability");
    expect(path()).toBe(`${HOME}/setup`);
  });

  it("shows that it's connected, and how it's doing", () => {
    state.connection = connection({ publicUrl: "https://obs.example.com" });
    open();
    expect(screen.getByText("Connected")).toBeInTheDocument();
    expect(text()).toContain("https://obs.example.com");
    expect(screen.getByText("Working")).toBeInTheDocument();
    expect(screen.getByText("2 minutes ago")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    click("Edit");
    expect(path()).toBe(`${HOME}/edit`);
  });

  it("says that nobody sent a span lately, and where it looks for observability", () => {
    state.connection = connection({ newestSpan: undefined });
    open();
    expect(screen.getByText("None in the last day")).toBeInTheDocument();
    expect(text()).toContain("None. Agents and people use Agent Manager's machine.");
  });

  it("shows the addresses the configuration sets, and where", () => {
    state.connection = connection({
      otlpEndpoint: { url: "https://otel.example.com", setting: "MODULE_OBSERVABILITY_OTLP_ENDPOINT" },
    });
    open();
    expect(text()).toContain("https://otel.example.com");
    expect(text()).toContain(
      "Set by MODULE_OBSERVABILITY_OTLP_ENDPOINT in .env or amp.yaml. Change it there.",
    );
    expect(text()).toContain("http://localhost:9098");
  });

  it("says what to check when the heartbeat stops", () => {
    state.connection = connection({ connected: false });
    open();
    expect(screen.getByText("Not connected")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(
      "The last heartbeat was 2 minutes ago. Check that amp-observer is running, and that it can reach Agent Manager. If you clicked Reconfigure, run the commands it gave you.",
    );
    expect(text()).not.toContain("It hears that it's off");
    expect(screen.getByText("Unknown")).toBeInTheDocument();
    expect(state.checked).not.toContain("http://localhost:9098");
  });

  it("says that it hears of the switch only once it connects", () => {
    state.connection = connection({ status: "off", connected: false });
    open();
    expect(screen.getByRole("alert")).toHaveTextContent(
      "run the commands it gave you. It hears that it's off only once it connects.",
    );
  });

  it("says when ClickHouse can't be reached", () => {
    state.connection = connection({ storeReachable: false, newestSpan: undefined });
    open();
    expect(screen.getByText("Not reachable")).toBeInTheDocument();
    expect(screen.getByText("Unknown")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("can't reach ClickHouse");
  });

  it("warns when the browser can't reach the address", () => {
    state.connection = connection({ queryUrl: { url: "https://wrong.example.com" } });
    state.answers = false;
    open();
    expect(state.checked).toContain("https://wrong.example.com");
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Your browser can't reach observability at https://wrong.example.com",
    );
    expect(screen.getByRole("alert")).toHaveTextContent("your https proxy");
  });

  it("turns observability off once that's confirmed", () => {
    open();
    fireEvent.click(screen.getByRole("checkbox", { name: "Observability is on" }));
    expect(state.update).not.toHaveBeenCalled();
    const { title, onConfirm } = state.confirm.mock.lastCall![0];
    expect(title).toBe("Turn off observability?");
    onConfirm();
    expect(state.update).toHaveBeenCalledWith({ enabled: false });
  });

  it("turns observability on", () => {
    state.connection = connection({ status: "off" });
    open();
    expect(screen.getByText("Off")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: "Observability is off" }));
    expect(state.confirm).not.toHaveBeenCalled();
    expect(state.update).toHaveBeenCalledWith({ enabled: true });
  });

  it("tells another organization's admin why it isn't theirs to set up", () => {
    state.connection = undefined;
    state.error = Object.assign(new Error("forbidden"), { status: 403 });
    open();
    expect(screen.getByText("You can't set up observability")).toBeInTheDocument();
    expect(text()).toContain("platform.admin_ou_id in amp.yaml");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it.each([HOME, `${HOME}/edit`, `${HOME}/setup`])("retries when %s can't be loaded", (at) => {
    state.connection = undefined;
    state.error = new Error("HTTP error! status: 500");
    open(at);
    click("Try again");
    expect(state.refetch).toHaveBeenCalledTimes(1);
  });

  it("sends an unknown page here", () => {
    open(`${HOME}/nothing`);
    expect(path()).toBe(HOME);
  });
});

describe("setting up observability", () => {
  /** Opens the steps. */
  const steps = async (tab?: string) => {
    click(screen.queryByRole("button", { name: "Continue" }) ? "Continue" : "Reconfigure");
    const tabs = await screen.findAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(["Agent Manager's machine", "Another machine"]);
    if (!tab) return;
    fireEvent.click(screen.getByRole("tab", { name: tab }));
    await screen.findByText(/^1\. /);
  };

  beforeEach(() => {
    state.connection = notSetUp();
  });

  it("saves the public URL first", async () => {
    open(`${HOME}/setup`);
    fireEvent.change(publicUrl(), { target: { value: " https://obs.example.com " } });
    await steps();
    expect(state.update).toHaveBeenCalledWith({ publicUrl: "https://obs.example.com" });
  });

  it("makes a credential for another machine alone, and only once", async () => {
    open(`${HOME}/setup`);
    await steps();
    expect(state.createCredential).not.toHaveBeenCalled();
    for (const name of ["Another machine", "Agent Manager's machine", "Another machine"]) {
      fireEvent.click(screen.getByRole("tab", { name }));
    }
    expect(screen.getByLabelText("Making a credential")).toBeInTheDocument();
    expect(await screen.findByText("1. Download")).toBeInTheDocument();
    expect(state.createCredential).toHaveBeenCalledTimes(1);
    expect(path()).toBe(`${HOME}/setup`);
  });

  it("says when the credential can't be made, and tries again", async () => {
    state.createCredential.mockRejectedValueOnce(new Error("making it failed"));
    open(`${HOME}/setup`);
    await steps();
    fireEvent.click(screen.getByRole("tab", { name: "Another machine" }));
    expect(await screen.findByText("making it failed")).toBeInTheDocument();
    click("Try again");
    expect(await screen.findByText("1. Download")).toBeInTheDocument();
    expect(screen.queryByText("making it failed")).not.toBeInTheDocument();
  });

  it("leaves an empty public URL alone", async () => {
    open(`${HOME}/setup`);
    await steps();
    expect(state.update).not.toHaveBeenCalled();
  });

  it("stays when the public URL is wrong", async () => {
    state.update.mockRejectedValue(new Error("the public URL must be an http(s) URL"));
    open(`${HOME}/setup`);
    fireEvent.change(publicUrl(), { target: { value: "obs" } });
    click("Continue");
    expect(await screen.findByText("the public URL must be an http(s) URL")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
  });

  it("shows an address the configuration sets, and asks for none", () => {
    state.connection = {
      ...notSetUp(),
      queryUrl: { url: "https://traces.example.com", setting: "MODULE_OBSERVABILITY_QUERY_URL" },
    };
    open(`${HOME}/setup`);
    expect(text()).toContain("Set by MODULE_OBSERVABILITY_QUERY_URL");
    expect(
      screen.queryByPlaceholderText("https://observability.example.com"),
    ).not.toBeInTheDocument();
  });

  it("gives the .env lines and the command for Agent Manager's machine", async () => {
    open(`${HOME}/setup`);
    await steps();
    expect(text()).toContain("MODULE_OBSERVABILITY_CLICKHOUSE_URL=");
    click("Copy .env lines");
    click("Copy start command");
    await waitFor(() => expect(state.copied).toHaveLength(2));
    expect(state.copied[0]).toContain("MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD=''");
    expect(state.copied[1]).toBe("docker compose up -d");
    expect(text()).not.toContain("Public URL");
    expect(state.copied.join()).not.toContain(SECRET);
    expect(text()).not.toContain(SECRET);
  });

  it("says what Agent Manager's machine needs for others to reach it", async () => {
    vi.stubGlobal("location", new URL("https://agent-manager.example.com"));
    const { rerender } = open(`${HOME}/setup`);
    await steps();
    expect(text()).toContain("You left the Public URL empty");
    expect(text()).not.toContain("your https proxy");
    state.connection = { ...notSetUp(), publicUrl: "https://obs.example.com" };
    rerender();
    expect(text()).not.toContain("You left the Public URL empty");
    expect(text()).toContain("your https proxy at the Public URL sends /v1/traces to 127.0.0.1:4318");
  });

  it("gives three steps for another machine, with the credential only in what Copy copies", async () => {
    open(`${HOME}/setup`);
    await steps("Another machine");
    expect(text()).toContain("You left the Public URL empty");
    expect(text()).toContain("this trusts whoever answers at its address");
    expect(text()).toContain("your https proxy at the Public URL sends /v1/traces to 127.0.0.1:4318");
    expect(text()).toContain("Copy the command in step 2 now. Its credential isn't shown again.");
    expect(text()).toContain("MODULE_OBSERVABILITY_CREDENTIAL=<your-credential>");
    expect(text()).toContain("replace localhost with Agent Manager's address");
    expect(text()).toContain("The KEY_MANAGER lines are ThunderID's.");
    expect(text()).toContain("If there's a .env already, this replaces it.");
    for (const name of ["download", "configure", "start"]) click(`Copy ${name} command`);
    await waitFor(() => expect(state.copied).toHaveLength(3));
    expect(state.copied[0]).toContain(
      "docker run --rm ghcr.io/wso2/amp-observability:v1.2.0 compose > docker-compose.yml",
    );
    expect(state.copied[1]).toContain(`MODULE_OBSERVABILITY_CREDENTIAL=${SECRET}`);
    expect(state.copied[2]).toBe("docker compose up -d");
    expect(text()).not.toContain(SECRET);
  });

  it("shows the command to copy by hand when the browser can't copy", async () => {
    state.canCopy = false;
    state.connection = { ...notSetUp(), publicUrl: "https://obs.example.com" };
    open(`${HOME}/setup`);
    await steps("Another machine");
    expect(text()).not.toContain("You left the Public URL empty");
    click("Copy configure command");
    expect(await screen.findByText(/Select the text and copy it yourself/)).toBeInTheDocument();
    expect(text()).toContain(`MODULE_OBSERVABILITY_CREDENTIAL=${SECRET}`);
  });

  it("waits for observability to connect, and says when it has", async () => {
    const { rerender } = open(`${HOME}/setup`);
    await steps();
    expect(text()).toContain("Waiting for observability to connect…");
    expect(text()).toContain("docker compose logs observability-init observability-migrate");
    expect(state.createCredential).not.toHaveBeenCalled();
    state.connection = connection();
    rerender();
    expect(screen.getByText("Connected.")).toBeInTheDocument();
    expect(text()).not.toContain("Waiting for observability");
    click("Done");
    expect(path()).toBe(HOME);
  });

  it("can be finished later", async () => {
    open(`${HOME}/setup`);
    await steps();
    click("Finish later");
    expect(path()).toBe(HOME);
  });

  it("can be cancelled", () => {
    open(`${HOME}/setup`);
    click("Cancel");
    expect(path()).toBe(HOME);
    expect(state.createCredential).not.toHaveBeenCalled();
  });

  it("never replaces the credential of one that's set up", () => {
    state.connection = connection();
    open(`${HOME}/setup`);
    expect(path()).toBe(HOME);
  });

  it("reconfigures with a new credential alone", async () => {
    state.connection = connection();
    open(`${HOME}/reconfigure`);
    expect(text()).toContain("the old one stops working");
    expect(text()).toContain("Spans and traces carry on meanwhile.");
    expect(state.createCredential).not.toHaveBeenCalled();
    await steps();
    expect(screen.getByRole("tab", { name: "Another machine" })).toHaveAttribute("aria-selected", "true");
    click("Copy configure command");
    await waitFor(() => expect(state.copied).toHaveLength(1));
    expect(state.copied[0]).toContain(`MODULE_OBSERVABILITY_CREDENTIAL=${SECRET}`);
    expect(state.copied[0]).not.toContain("CLICKHOUSE");
    expect(state.update).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("tab", { name: "Agent Manager's machine" }));
    expect(text()).toContain("connects again by itself");
  });

  it("shows all the steps again, with the new credential", async () => {
    state.connection = connection();
    open(`${HOME}/reconfigure`);
    await steps();
    click("Show all the setup steps");
    expect(text()).toContain("compose > docker-compose.yml");
    click("Copy configure command");
    await waitFor(() => expect(state.copied).toHaveLength(1));
    expect(state.copied[0]).toContain(`MODULE_OBSERVABILITY_CREDENTIAL=${SECRET}`);
    expect(state.copied[0]).toContain("MODULE_OBSERVABILITY_CLICKHOUSE_URL=");
    expect(state.createCredential).toHaveBeenCalledTimes(1);
  });
});

describe("editing observability", () => {
  it("changes the public URL", async () => {
    state.connection = connection({ publicUrl: "https://old.example.com" });
    open(`${HOME}/edit`);
    expect(publicUrl()).toHaveValue("https://old.example.com");
    fireEvent.change(publicUrl(), { target: { value: "https://new.example.com" } });
    click("Save");
    await waitFor(() => expect(path()).toBe(HOME));
    expect(state.update).toHaveBeenCalledWith({ publicUrl: "https://new.example.com" });
  });

  it("stays, with the reason, when it can't be saved", async () => {
    state.update.mockRejectedValue(new Error("nope"));
    state.updateError = new Error("the public URL must be an http(s) URL");
    open(`${HOME}/edit`);
    click("Save");
    expect(await screen.findByText("the public URL must be an http(s) URL")).toBeInTheDocument();
    expect(path()).toBe(`${HOME}/edit`);
  });

  it("can be cancelled", () => {
    open(`${HOME}/edit`);
    click("Cancel");
    expect(path()).toBe(HOME);
    expect(state.update).not.toHaveBeenCalled();
  });

  it("can't change what the configuration sets", () => {
    state.connection = connection({
      queryUrl: { url: "https://traces.example.com", setting: "MODULE_OBSERVABILITY_QUERY_URL" },
    });
    open(`${HOME}/edit`);
    expect(text()).toContain("Set by MODULE_OBSERVABILITY_QUERY_URL in .env or amp.yaml.");
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
  });
});
