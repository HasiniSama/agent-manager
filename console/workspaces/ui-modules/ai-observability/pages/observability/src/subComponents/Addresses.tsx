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

import type { ReactNode } from "react";
import { Box, Stack, Typography } from "@wso2/oxygen-ui";
import type {
  ObservabilityAddress,
  ObservabilityConnection,
} from "@agent-management-platform/types";

/** A label and its value. */
export function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Box>
      <Typography variant="body2" color="text.secondary">
        {label}
      </Typography>
      <Typography component="div" variant="body1" sx={{ wordBreak: "break-all" }}>
        {children}
      </Typography>
    </Box>
  );
}

/** Whether .env or amp.yaml sets an address, so it can't be edited here. */
export const setInConfig = ({ otlpEndpoint, queryUrl }: ObservabilityConnection): boolean =>
  !!otlpEndpoint.setting || !!queryUrl.setting;

const ConfigAddress = ({ label, address }: { label: string; address: ObservabilityAddress }) => (
  <Detail label={label}>
    {address.url}
    {address.setting && (
      <Typography variant="body2" color="text.secondary">
        Set by {address.setting} in .env or amp.yaml. Change it there.
      </Typography>
    )}
  </Detail>
);

/** Where observability is. */
export function Addresses({ connection }: { connection: ObservabilityConnection }) {
  if (!setInConfig(connection)) {
    return (
      <Detail label="Public URL">
        {connection.publicUrl || "None. Agents and people use Agent Manager's machine."}
      </Detail>
    );
  }
  return (
    <Stack spacing={2}>
      <ConfigAddress label="Agents send spans to" address={connection.otlpEndpoint} />
      <ConfigAddress label="Traces are read from" address={connection.queryUrl} />
    </Stack>
  );
}
