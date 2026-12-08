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

import { Button } from "@wso2/oxygen-ui";
import { Activity } from "@wso2/oxygen-ui-icons-react";
import { generatePath, Link, useParams } from "react-router-dom";
import { useFeatureAccess } from "@agent-management-platform/feature-management";
import { absoluteRouteMap, type ObservabilityStatus } from "@agent-management-platform/types";
import { StateNotice } from "@agent-management-platform/views";

interface NoTracesNoticeProps {
  status: Exclude<ObservabilityStatus, "on">;
  compact?: boolean;
}

/** Says that there are no traces because observability isn't set up, or is off. */
export function NoTracesNotice({ status, compact }: NoTracesNoticeProps) {
  const { orgId = "" } = useParams<{ orgId: string }>();
  const canSetUp = useFeatureAccess("observability_setup");
  const off = status === "off";
  return (
    <StateNotice
      icon={Activity}
      compact={compact}
      title={off ? "Observability is off" : "Observability isn't set up"}
      description={
        off
          ? "Agents can't send traces, and saved ones can't be read, until an admin turns it on."
          : "Once an admin sets it up, agents can send traces and you can see them here."
      }
      actions={
        canSetUp && (
          <Button
            component={Link}
            to={generatePath(absoluteRouteMap.children.org.children.observability.path, { orgId })}
            variant="contained"
          >
            Go to observability
          </Button>
        )
      }
    />
  );
}
