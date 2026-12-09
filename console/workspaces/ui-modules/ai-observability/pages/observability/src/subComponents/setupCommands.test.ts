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
import { globalConfig, type AppConfig } from "@agent-management-platform/types";
import {
  agentManagerIsLocal,
  configureCommand,
  downloadCommand,
  localLines,
  reconfigureCommand,
} from "./setupCommands";

vi.mock("@agent-management-platform/types", () => ({ globalConfig: {} }));

const config = globalConfig as Partial<AppConfig>;
const IMAGE = "ghcr.io/wso2/amp-observability:v1.2.0";

/** Opens the console at url. */
const openAt = (url: string) => {
  const { origin, hostname } = new URL(url);
  vi.stubGlobal("location", { origin, hostname });
};

beforeEach(() => {
  Object.keys(config).forEach((key) => delete config[key as keyof AppConfig]);
  config.apiBaseUrl = "http://localhost:9000";
  config.gatewayControlPlaneUrl = "https://localhost:9243";
  config.authMode = "file";
  openAt("http://localhost:9000");
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("on Agent Manager's machine", () => {
  it("needs the three ClickHouse lines alone", () => {
    expect(localLines()).toBe(`MODULE_OBSERVABILITY_CLICKHOUSE_URL=
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD=''`);
  });

  it("also lets a console that isn't on localhost read traces", () => {
    openAt("https://agent-manager.example.com");
    expect(localLines().split("\n")).toEqual([
      "MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS=https://agent-manager.example.com",
      "MODULE_OBSERVABILITY_CLICKHOUSE_URL=",
      "MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=",
      "MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD=''",
    ]);
  });

  it("names the identity provider users sign in with, by its name in Docker", () => {
    config.authMode = "idp";
    config.authConfig = { baseUrl: "http://thunder.amp.localhost:8080" } as AppConfig["authConfig"];
    expect(localLines().split("\n").slice(0, 2)).toEqual([
      "MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL=http://thunder:8080/oauth2/jwks",
      "MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER=http://thunder.amp.localhost:8080",
    ]);
  });
});

describe("on another machine", () => {
  it("downloads the Compose file from the release's image", () => {
    expect(downloadCommand(IMAGE)).toBe(`mkdir -p amp-observability && cd amp-observability
docker run --rm ${IMAGE} compose > docker-compose.yml`);
  });

  it("asks for an image when Agent Manager doesn't know it", () => {
    expect(downloadCommand("")).toContain("docker run --rm <amp-observability image> compose");
    expect(configureCommand("", "c")).toContain("AMP_OBSERVABILITY_IMAGE=<amp-observability image>");
  });

  it("fills in all but the ClickHouse lines", () => {
    config.apiBaseUrl = "https://agent-manager.example.com/";
    config.gatewayControlPlaneUrl = "agent-manager.example.com:9243";
    openAt("https://agent-manager.example.com");
    expect(configureCommand(IMAGE, "id.secret")).toBe(`cat > .env << 'ENVFILE'
AMP_OBSERVABILITY_IMAGE=${IMAGE}
AGENT_MANAGER_URL=https://agent-manager.example.com
AGENT_MANAGER_INTERNAL_URL=https://agent-manager.example.com:9243
MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY=true
MODULE_OBSERVABILITY_CREDENTIAL=id.secret
MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS=https://agent-manager.example.com
MODULE_OBSERVABILITY_CLICKHOUSE_URL=
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD=''
ENVFILE
chmod 600 .env`);
    expect(agentManagerIsLocal()).toBe(false);
  });

  it("names Agent Manager by the host the console was opened at, not localhost", () => {
    openAt("http://192.168.1.20:9000");
    const command = configureCommand(IMAGE, "c");
    expect(command).toContain("AGENT_MANAGER_URL=http://192.168.1.20:9000\n");
    expect(command).toContain("AGENT_MANAGER_INTERNAL_URL=https://192.168.1.20:9243\n");
    expect(agentManagerIsLocal()).toBe(false);
  });

  it("knows when it has no address another machine can reach", () => {
    expect(agentManagerIsLocal()).toBe(true);
    delete config.apiBaseUrl;
    delete config.gatewayControlPlaneUrl;
    const command = configureCommand(IMAGE, "c");
    expect(command).toContain("AGENT_MANAGER_URL=http://localhost:9000\n");
    expect(command).toContain("AGENT_MANAGER_INTERNAL_URL=https://localhost:9243\n");
  });

  it("names the identity provider users sign in with", () => {
    config.authMode = "thunder";
    config.authConfig = { baseUrl: "https://idp.example.com/" } as AppConfig["authConfig"];
    const command = configureCommand(IMAGE, "c");
    expect(command).toContain(
      "\nMODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL=https://idp.example.com/oauth2/jwks\n" +
        "MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER=https://idp.example.com\n",
    );
  });

  it("asks for the identity provider when Agent Manager doesn't know it", () => {
    config.authMode = "idp";
    for (const authConfig of [undefined, { baseUrl: "" }]) {
      config.authConfig = authConfig as AppConfig["authConfig"];
      for (const lines of [configureCommand(IMAGE, "c"), localLines()]) {
        expect(lines).toContain("KEY_MANAGER_JWKS_URL=<your identity provider's keys address>");
      }
    }
  });

  it("changes the credential alone when it is reconfigured", () => {
    expect(reconfigureCommand("id.secret")).toBe(`cat >> .env << 'ENVFILE'

MODULE_OBSERVABILITY_CREDENTIAL=id.secret
ENVFILE
chmod 600 .env`);
  });
});
