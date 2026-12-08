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

import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import type { AgentSetup } from "@agent-management-platform/types";

const state = vi.hoisted(() => ({
  setup: undefined as Partial<AgentSetup> | undefined,
  isLoading: false,
  canSetUp: false,
}));

vi.mock("@agent-management-platform/api-client", () => ({
  useAgentSetup: () => ({ data: state.setup, isLoading: state.isLoading }),
}));
vi.mock("@agent-management-platform/feature-management", () => ({
  useFeatureAccess: (key: string) => key === "observability_setup" && state.canSetUp,
}));
vi.mock("./Traces.Component", () => ({ TracesComponent: () => <div>the traces</div> }));

import { TracesPage } from "./TracesPage";

const open = () =>
  render(
    <MemoryRouter
      initialEntries={["/org/acme/traces"]}
      future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
    >
      <Routes>
        <Route path="/org/:orgId/traces" element={<TracesPage />} />
      </Routes>
    </MemoryRouter>,
  );

beforeEach(() => {
  state.setup = { status: "on" };
  state.isLoading = false;
  state.canSetUp = false;
});

describe("TracesPage", () => {
  it.each([{ status: "on" } as const, undefined])("shows the traces: %o", (setup) => {
    state.setup = setup;
    open();
    expect(screen.getByText("the traces")).toBeInTheDocument();
  });

  it("reads no trace before it knows that there may be some", () => {
    state.setup = undefined;
    state.isLoading = true;
    open();
    expect(screen.queryByText("the traces")).not.toBeInTheDocument();
  });

  it.each([
    ["not_set_up", "Observability isn't set up"],
    ["off", "Observability is off"],
  ] as const)("says why there are none: %s", (status, title) => {
    state.setup = { status };
    open();
    expect(screen.getByText(title)).toBeInTheDocument();
    expect(screen.queryByText("the traces")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Go to observability" })).not.toBeInTheDocument();
  });

  it("sends an admin to set it up", () => {
    state.setup = { status: "not_set_up" };
    state.canSetUp = true;
    open();
    expect(screen.getByRole("link", { name: "Go to observability" })).toHaveAttribute(
      "href",
      "/org/acme/observability",
    );
  });
});
