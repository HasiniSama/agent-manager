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

import { useId } from "react";
import { Link } from "react-router-dom";
import { Activity, Edit } from "@wso2/oxygen-ui-icons-react";
import {
  Alert,
  Box,
  Button,
  Card,
  Chip,
  FormControlLabel,
  Stack,
  Switch,
  Typography,
} from "@wso2/oxygen-ui";
import {
  useObservabilityConnection,
  useObserverAnswers,
  useUpdateObservabilityConnection,
} from "@agent-management-platform/api-client";
import { formatRelativeTime, useConfirmationDialog } from "@agent-management-platform/shared-component";
import type { ObservabilityConnection } from "@agent-management-platform/types";
import { PageLayout, StateNotice } from "@agent-management-platform/views";
import { Addresses, Detail } from "./Addresses";
import { ConnectionError } from "./ConnectionError";
import { useObservabilityPaths } from "./useObservabilityPaths";

function StatusChip({ status, connected }: ObservabilityConnection) {
  if (status === "off") return <Chip size="small" variant="outlined" label="Off" />;
  return (
    <Chip
      size="small"
      variant="outlined"
      label={connected ? "Connected" : "Not connected"}
      color={connected ? "success" : "warning"}
    />
  );
}

/** What ClickHouse is doing, as amp-observer last said. */
function storeState({ connected, storeReachable }: ObservabilityConnection): string {
  if (!connected || storeReachable === undefined) return "Unknown";
  return storeReachable ? "Working" : "Not reachable";
}

/** What is wrong, and what to do about it. */
function Problem({ connection }: { connection: ObservabilityConnection }) {
  const { status, connected, lastReportAt, storeReachable, queryUrl } = connection;
  const answers = useObserverAnswers(status === "on" && connected ? queryUrl.url : undefined);
  if (!connected) {
    return (
      <Alert severity="warning">
        {lastReportAt
          ? `The last heartbeat was ${formatRelativeTime(lastReportAt)}. Check that amp-observer is running, and that it can reach Agent Manager.`
          : "Observability hasn't connected yet. Run its commands, or click Reconfigure to get new ones."}
      </Alert>
    );
  }
  if (storeReachable === false) {
    return (
      <Alert severity="warning">
        Observability can&apos;t reach ClickHouse. Check that it&apos;s running.
      </Alert>
    );
  }
  if (answers === false) {
    return (
      <Alert severity="warning">
        Your browser can&apos;t reach observability at {queryUrl.url}, so traces won&apos;t load
        here. Check the address, your https proxy if it has one, and that
        MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS in observability&apos;s .env has{" "}
        {window.location.origin}.
      </Alert>
    );
  }
  return null;
}

function OnOffSwitch({ connection }: { connection: ObservabilityConnection }) {
  const { mutate: update, isPending } = useUpdateObservabilityConnection();
  const { addConfirmation } = useConfirmationDialog();
  const helpId = useId();
  const on = connection.status === "on";
  const toggle = () => {
    if (!on) {
      update({ enabled: true });
      return;
    }
    addConfirmation({
      title: "Turn off observability?",
      description:
        "It stops for every organization: new spans are refused, and nobody can read traces until you turn it on again. Saved traces are kept.",
      confirmButtonText: "Turn off",
      confirmButtonColor: "error",
      onConfirm: () => update({ enabled: false }),
      analytics: { entity: "observability", action: "turn-off" },
    });
  };
  return (
    <Box>
      <FormControlLabel
        control={
          <Switch
            checked={on}
            onChange={toggle}
            disabled={isPending}
            slotProps={{ input: { "aria-describedby": helpId } }}
          />
        }
        label={on ? "Observability is on" : "Observability is off"}
      />
      <Typography id={helpId} variant="body2" color="text.secondary">
        When it&apos;s off, new spans are refused and traces can&apos;t be read. Saved traces are
        kept.
      </Typography>
    </Box>
  );
}

/** How observability is set up, and whether it is connected. */
export function ObservabilityView() {
  const paths = useObservabilityPaths();
  const { data: connection, error, isLoading, refetch } = useObservabilityConnection();
  const setUp = connection !== undefined && connection.status !== "not_set_up";

  return (
    <PageLayout
      title="Observability"
      disableIcon
      isLoading={isLoading}
      titleTail={setUp && <StatusChip {...connection} />}
      actions={
        setUp && (
          <Button component={Link} to={paths.edit} variant="outlined" size="small" startIcon={<Edit size={16} />}>
            Edit
          </Button>
        )
      }
    >
      {error && !connection ? (
        <ConnectionError error={error} onRetry={() => void refetch()} />
      ) : null}
      {connection && !setUp && (
        <StateNotice
          icon={Activity}
          title="Observability isn't set up"
          description="Set it up to see what your agents do. If you set it up before Agent Manager's database was reset, click Reconfigure instead."
          actions={
            <>
              <Button component={Link} to={paths.setup} variant="contained">
                Set up observability
              </Button>
              <Button component={Link} to={paths.reconfigure} variant="text">
                Reconfigure
              </Button>
            </>
          }
        />
      )}
      {setUp && (
        <Stack spacing={3}>
          <Problem connection={connection} />
          <Card variant="outlined" sx={{ p: 3 }}>
            <Stack spacing={2}>
              <Addresses connection={connection} />
              <Detail label="ClickHouse">{storeState(connection)}</Detail>
              <Detail label="Newest span">
                {formatRelativeTime(connection.newestSpan, {
                  fallback: connection.storeReachable ? "None in the last day" : "Unknown",
                })}
              </Detail>
              <OnOffSwitch connection={connection} />
            </Stack>
          </Card>
          <Box>
            <Button component={Link} to={paths.reconfigure} variant="outlined">
              Reconfigure
            </Button>
          </Box>
        </Stack>
      )}
    </PageLayout>
  );
}
