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

// AI Observability UI module. Lists the module's page plugins; the console registers
// modules, and the server turns a whole module or a single page on or
// off (GET /api/v1/ui-manifest).
//
// Import only each page package's `/plugin` entry: the package root pulls in
// its page components and would put them in the shell's main chunk.
import {
  PLUGIN_API_VERSION,
  type UIModuleManifest,
} from "@agent-management-platform/types";
import { tracesPlugin } from "@agent-management-platform/traces/plugin";

export const aiObservabilityModule: UIModuleManifest = {
  id: "ai-observability",
  name: "AI Observability",
  description: "Traces of your agents.",
  apiVersion: PLUGIN_API_VERSION,
  installation: {
    steps: [
      {
        title: "Add your ClickHouse address",
        description:
          "In the release bundle's standalone folder, open .env, find this line and put your " +
          "ClickHouse's address after the =. Edit the line that's already there: a new one at " +
          "the end of the file doesn't work.",
        command: "MODULE_OBSERVABILITY_CLICKHOUSE_URL=https://clickhouse.example.com:8443",
      },
      {
        title: "Create the ClickHouse logins",
        description:
          "Once, as your ClickHouse's admin. The first command makes a SQL file with no passwords " +
          "in it, and the second runs it. The logins work only from private network addresses: if " +
          "your ClickHouse is outside your network, change the HOST lists in the file before you " +
          "run it (Real installs in docs/amp-lite/observability.md).",
        command: [
          "docker compose run --rm observability-init sql > observability-setup.sql",
          "clickhouse-client --host clickhouse.example.com --secure --user <admin> --ask-password " +
            "--multiquery < observability-setup.sql",
        ].join("\n"),
      },
      {
        title: "Start it",
        description: "Then sign out and sign in again to see your agents' traces.",
        command: "docker compose up -d --wait",
      },
    ],
  },
  plugins: [tracesPlugin],
};
