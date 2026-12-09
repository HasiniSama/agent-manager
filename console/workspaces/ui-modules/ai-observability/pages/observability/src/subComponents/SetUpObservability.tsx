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

import { useRef, useState, type FormEvent } from "react";
import { Navigate, useNavigate } from "react-router-dom";
import { Alert, Box, Button, CircularProgress, Grid, Stack, Typography } from "@wso2/oxygen-ui";
import {
  useCreateObservabilityCredential,
  useObservabilityConnection,
  useUpdateObservabilityConnection,
} from "@agent-management-platform/api-client";
import { getErrorMessage } from "@agent-management-platform/shared-component";
import { PageLayout } from "@agent-management-platform/views";
import { Addresses, setInConfig } from "./Addresses";
import { ConnectionError } from "./ConnectionError";
import { PublicUrlField } from "./PublicUrlField";
import { SetupSteps } from "./SetupSteps";
import { useObservabilityPaths } from "./useObservabilityPaths";

/** Whether observability has connected with its new credential. */
function Waiting({ connected, onDone }: { connected: boolean; onDone: () => void }) {
  return (
    <Stack spacing={2}>
      {connected ? (
        <Alert severity="success">Connected.</Alert>
      ) : (
        <Stack direction="row" spacing={1.5} alignItems="center" role="status">
          <CircularProgress size={16} />
          <Typography variant="body2" color="text.secondary">
            Waiting for observability to connect… If it doesn&apos;t, run docker compose logs
            observability-init observability-migrate amp-observer to see why.
          </Typography>
        </Stack>
      )}
      <Box>
        <Button variant={connected ? "contained" : "text"} onClick={onDone}>
          {connected ? "Done" : "Finish later"}
        </Button>
      </Box>
    </Stack>
  );
}

/**
 * Sets up observability: its public URL, then the commands that run it. With `reconfigure`, only
 * a new credential. The credential, which only another machine needs, is made once and stays in
 * memory, so leaving the page loses it.
 */
export function SetUpObservability({ reconfigure = false }: { reconfigure?: boolean }) {
  const paths = useObservabilityPaths();
  const navigate = useNavigate();
  const { data: connection, error: loadError, isLoading, refetch } = useObservabilityConnection();
  const { mutateAsync: update } = useUpdateObservabilityConnection();
  const { mutateAsync: createCredential } = useCreateObservabilityCredential();
  const [typedUrl, setPublicUrl] = useState<string>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string>();
  const [credential, setCredential] = useState<string>();
  const [started, setStarted] = useState(false);
  const making = useRef(false);
  const publicUrl = typedUrl ?? connection?.publicUrl ?? "";

  const run = async (step: () => Promise<void>) => {
    setPending(true);
    setError(undefined);
    try {
      await step();
    } catch (err) {
      setError(getErrorMessage(err));
    }
    setPending(false);
  };

  const makeCredential = async () => {
    if (making.current) return;
    making.current = true;
    try {
      setCredential((await createCredential()).credential);
    } catch (err) {
      making.current = false;
      throw err;
    }
  };

  const submit = (e: FormEvent) => {
    e.preventDefault();
    void run(async () => {
      if (reconfigure) {
        await makeCredential();
      } else if (publicUrl.trim() !== connection?.publicUrl) {
        await update({ publicUrl: publicUrl.trim() });
      }
      setStarted(true);
    });
  };

  // Already set up: only Reconfigure may replace the credential.
  if (connection && connection.status !== "not_set_up" && !reconfigure && !started && !pending) {
    return <Navigate to={paths.view} replace />;
  }

  return (
    <PageLayout
      title={reconfigure ? "Reconfigure observability" : "Set up observability"}
      disableIcon
      backHref={paths.view}
      backLabel="Back to observability"
      isLoading={isLoading}
    >
      {loadError && !connection ? (
        <ConnectionError error={loadError} onRetry={() => void refetch()} />
      ) : null}
      {connection && started && (
        <Stack spacing={3}>
          <SetupSteps
            connection={connection}
            credential={credential}
            credentialError={error}
            onNeedCredential={() => void run(makeCredential)}
            reconfigure={reconfigure}
          />
          <Waiting connected={connection.connected} onDone={() => navigate(paths.view)} />
        </Stack>
      )}
      {connection && !started && (
        <form onSubmit={submit}>
          <Stack spacing={3}>
            {error && <Alert severity="error">{error}</Alert>}
            {reconfigure && (
              <Typography variant="body2" color="text.secondary">
                This makes a new credential for observability, and the old one stops working. If
                observability is on another machine, run the commands on the next page there. Spans
                and traces carry on meanwhile.
              </Typography>
            )}
            {!reconfigure && setInConfig(connection) && <Addresses connection={connection} />}
            {!reconfigure && !setInConfig(connection) && (
              <Grid container>
                <Grid size={{ xs: 12, xl: 8 }}>
                  <PublicUrlField value={publicUrl} onChange={setPublicUrl} disabled={pending} />
                </Grid>
              </Grid>
            )}
            <Box display="flex" justifyContent="flex-start" gap={1}>
              <Button
                variant="outlined"
                color="inherit"
                onClick={() => navigate(paths.view)}
                disabled={pending}
              >
                Cancel
              </Button>
              <Button type="submit" variant="contained" disabled={pending}>
                {reconfigure ? "Reconfigure" : "Continue"}
              </Button>
            </Box>
          </Stack>
        </form>
      )}
    </PageLayout>
  );
}
