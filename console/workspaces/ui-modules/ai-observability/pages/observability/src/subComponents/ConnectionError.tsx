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

import { Lock } from "@wso2/oxygen-ui-icons-react";
import { LoadErrorNotice, StateNotice } from "@agent-management-platform/views";
import { usesIdentityProvider } from "./setupCommands";

interface ConnectionErrorProps {
  error: unknown;
  onRetry: () => void;
}

/** Why the connection couldn't be read. */
export function ConnectionError({ error, onRetry }: ConnectionErrorProps) {
  if ((error as { status?: number } | null)?.status === 403) {
    return (
      <StateNotice
        icon={Lock}
        title="You can't set up observability"
        description={`Every organization shares it, so only an admin of the organization that runs Agent Manager can.${
          usesIdentityProvider()
            ? " With your own identity provider, that's the one platform.admin_ou_id in amp.yaml names."
            : ""
        }`}
      />
    );
  }
  return <LoadErrorNotice entityLabel="page" error={error} onRetry={onRetry} />;
}
