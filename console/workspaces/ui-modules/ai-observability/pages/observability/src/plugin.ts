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

// Plugin manifest. The shell imports this module eagerly, so it must not import
// the page components: they are reached only through the dynamic import() in
// `load`, which keeps them in their own chunk.
import { Activity } from "@wso2/oxygen-ui-icons-react";
import {
  absoluteRouteMap,
  PLUGIN_API_VERSION,
  type PluginManifest,
} from "@agent-management-platform/types";
import { useFeatureAccess } from "@agent-management-platform/feature-management";

const observability = absoluteRouteMap.children.org.children.observability;

export const observabilityPlugin: PluginManifest = {
  id: "observability",
  name: "Observability",
  apiVersion: PLUGIN_API_VERSION,
  // Only for users who may set it up.
  useActivation: () => useFeatureAccess("observability_setup"),
  contributions: [
    {
      type: "route",
      id: "page",
      level: "org",
      path: observability.wildPath,
      load: () =>
        import("./Observability.Organization").then((m) => ({
          default: m.ObservabilityOrganization,
        })),
    },
    {
      type: "nav-item",
      id: "nav",
      level: "org",
      section: "infrastructure",
      order: 15,
      label: "Observability",
      icon: Activity,
      route: observability,
    },
  ],
};
