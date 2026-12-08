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

import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { Alert, Box, Button, Grid, Stack } from "@wso2/oxygen-ui";
import {
  useObservabilityConnection,
  useUpdateObservabilityConnection,
} from "@agent-management-platform/api-client";
import { getErrorMessage, useUnsavedChangesGuard } from "@agent-management-platform/shared-component";
import type { ObservabilityConnection } from "@agent-management-platform/types";
import { PageLayout } from "@agent-management-platform/views";
import { Addresses, setInConfig } from "./Addresses";
import { ConnectionError } from "./ConnectionError";
import { PublicUrlField } from "./PublicUrlField";
import { useObservabilityPaths } from "./useObservabilityPaths";

function EditForm({ connection }: { connection: ObservabilityConnection }) {
  const paths = useObservabilityPaths();
  const navigate = useNavigate();
  const [publicUrl, setPublicUrl] = useState(connection.publicUrl);
  const { mutateAsync: update, isPending, error } = useUpdateObservabilityConnection();
  const { allowNavigation } = useUnsavedChangesGuard(publicUrl !== connection.publicUrl);
  const leave = () => allowNavigation(() => navigate(paths.view));

  const save = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await update({ publicUrl: publicUrl.trim() });
      leave();
    } catch {
      // The form shows the error.
    }
  };

  return (
    <form onSubmit={save}>
      <Stack spacing={3}>
        {error ? <Alert severity="error">{getErrorMessage(error)}</Alert> : null}
        <Grid container>
          <Grid size={{ xs: 12, xl: 8 }}>
            <PublicUrlField value={publicUrl} onChange={setPublicUrl} disabled={isPending} />
          </Grid>
        </Grid>
        <Alert severity="info">
          Agents that are already running need the new address too.
        </Alert>
        <Box display="flex" justifyContent="flex-start" gap={1}>
          <Button variant="outlined" color="inherit" onClick={leave} disabled={isPending}>
            Cancel
          </Button>
          <Button type="submit" variant="contained" disabled={isPending}>
            {isPending ? "Saving..." : "Save"}
          </Button>
        </Box>
      </Stack>
    </form>
  );
}

/** Changes where observability is. */
export function EditObservability() {
  const paths = useObservabilityPaths();
  const { data: connection, error, isLoading, refetch } = useObservabilityConnection();
  return (
    <PageLayout
      title="Edit observability"
      disableIcon
      backHref={paths.view}
      backLabel="Back to observability"
      isLoading={isLoading}
    >
      {error && !connection ? (
        <ConnectionError error={error} onRetry={() => void refetch()} />
      ) : null}
      {connection &&
        (setInConfig(connection) ? (
          <Addresses connection={connection} />
        ) : (
          <EditForm connection={connection} />
        ))}
    </PageLayout>
  );
}
