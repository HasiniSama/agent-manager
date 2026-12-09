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

import { globalConfig } from "@agent-management-platform/types";

/** Shown where the credential goes. */
export const CREDENTIAL_PLACEHOLDER = "<your-credential>";

/** The .env lines only the admin fills in. */
const CLICKHOUSE_LINES = [
  "MODULE_OBSERVABILITY_CLICKHOUSE_URL=",
  "MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=",
  "MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD=''",
];

const credentialLine = (credential: string) => `MODULE_OBSERVABILITY_CREDENTIAL=${credential}`;

export const START_COMMAND = "docker compose up -d";

const isLocalHost = (host: string) =>
  host === "localhost" || host === "127.0.0.1" || host === "[::1]" || host.endsWith(".localhost");

/** Whether this page was opened on Agent Manager's machine. */
export const openedOnLocalhost = (): boolean => isLocalHost(window.location.hostname);

/** url as another machine reaches it: localhost gives way to the host this page was opened at. */
function fromAnotherMachine(url: string): string {
  const parsed = new URL(/^https?:/.test(url) ? url : `https://${url}`);
  if (isLocalHost(parsed.hostname)) parsed.hostname = window.location.hostname;
  return parsed.href.replace(/\/$/, "");
}

/** Agent Manager's addresses, as another machine reaches them. */
const agentManager = () => ({
  url: fromAnotherMachine(globalConfig.apiBaseUrl || window.location.origin),
  internalUrl: fromAnotherMachine(globalConfig.gatewayControlPlaneUrl || "https://localhost:9243"),
});

/** Whether Agent Manager's address is this machine's own, which another machine can't reach. */
export const agentManagerIsLocal = (): boolean => isLocalHost(new URL(agentManager().url).hostname);

/** Whether users sign in with an identity provider. */
export const usesIdentityProvider = (): boolean =>
  globalConfig.authMode === "thunder" || globalConfig.authMode === "idp";

/** The identity provider's lines; containers reach the bundled ThunderID by its service name. */
function identityProviderLines(onAgentManagersMachine: boolean): string[] {
  if (!usesIdentityProvider()) return [];
  const issuer = (globalConfig.authConfig?.baseUrl ?? "").replace(/\/$/, "");
  if (!issuer) {
    return [
      "MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL=<your identity provider's keys address>",
      "MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER=<your identity provider's issuer>",
    ];
  }
  const keys = new URL(`${issuer}/oauth2/jwks`);
  if (onAgentManagersMachine && keys.hostname.endsWith(".localhost")) keys.hostname = "thunder";
  return [
    `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL=${keys.href}`,
    `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER=${issuer}`,
  ];
}

const originLine = () => `MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS=${window.location.origin}`;

/** The .env lines that run observability on Agent Manager's machine. */
export function localLines(): string {
  return [
    // The default is the console on localhost.
    ...(openedOnLocalhost() ? [] : [originLine()]),
    ...identityProviderLines(true),
    ...CLICKHOUSE_LINES,
  ].join("\n");
}

const toEnv = (redirect: ">" | ">>", lines: string[]) =>
  [`cat ${redirect} .env << 'ENVFILE'`, ...lines, "ENVFILE", "chmod 600 .env"].join("\n");

/** The command that downloads observability's Compose file. */
export function downloadCommand(image: string): string {
  return [
    "mkdir -p amp-observability && cd amp-observability",
    `docker run --rm ${image || "<amp-observability image>"} compose > docker-compose.yml`,
  ].join("\n");
}

/** The command that writes observability's .env on another machine. */
export function configureCommand(image: string, credential: string): string {
  const { url, internalUrl } = agentManager();
  return toEnv(">", [
    `AMP_OBSERVABILITY_IMAGE=${image || "<amp-observability image>"}`,
    `AGENT_MANAGER_URL=${url}`,
    `AGENT_MANAGER_INTERNAL_URL=${internalUrl}`,
    // Agent Manager's own certificate is self-signed.
    "MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY=true",
    credentialLine(credential),
    originLine(),
    ...identityProviderLines(false),
    ...CLICKHOUSE_LINES,
  ]);
}

/** The command that replaces the credential and keeps the rest of .env: the last line wins. */
export function reconfigureCommand(credential: string): string {
  return toEnv(">>", ["", credentialLine(credential)]);
}
