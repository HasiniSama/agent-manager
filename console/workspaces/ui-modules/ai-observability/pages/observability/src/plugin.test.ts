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

import { describe, expect, it, vi } from "vitest";
import type { PluginRouteContribution } from "@agent-management-platform/types";

const access = vi.hoisted(() => ({ allowed: true, keys: [] as string[] }));

vi.mock("@agent-management-platform/feature-management", () => ({
  useFeatureAccess: (key: string) => {
    access.keys.push(key);
    return access.allowed;
  },
}));
vi.mock("./Observability.Organization", () => ({ ObservabilityOrganization: () => null }));

import { ObservabilityOrganization } from "./index";
import { observabilityPlugin } from "./plugin";

describe("observabilityPlugin", () => {
  const byId = Object.fromEntries(observabilityPlugin.contributions.map((c) => [c.id, c]));

  it.each([true, false])("shows only to users who may set up observability: %s", (allowed) => {
    access.allowed = allowed;
    expect(observabilityPlugin.useActivation?.()).toBe(allowed);
    expect(access.keys).toContain("observability_setup");
  });

  it("puts Observability next to Gateways in the menu", () => {
    expect(byId.nav).toMatchObject({
      type: "nav-item",
      level: "org",
      section: "infrastructure",
      label: "Observability",
      route: { path: "/org/:orgId/observability" },
    });
  });

  it("serves its pages", async () => {
    const route = byId.page as PluginRouteContribution;
    expect(route).toMatchObject({ level: "org", path: "/org/:orgId/observability/*" });
    expect((await route.load()).default).toBe(ObservabilityOrganization);
  });
});
