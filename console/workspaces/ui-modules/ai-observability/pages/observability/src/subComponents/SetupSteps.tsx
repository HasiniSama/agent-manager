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

import { useState, type ReactNode } from "react";
import {
  Alert,
  Box,
  Button,
  CircularProgress,
  Stack,
  Tab,
  Tabs,
  Typography,
} from "@wso2/oxygen-ui";
import type { ObservabilityConnection } from "@agent-management-platform/types";
import { setInConfig } from "./Addresses";
import { CommandField } from "./CommandField";
import {
  agentManagerIsLocal,
  configureCommand,
  CREDENTIAL_PLACEHOLDER,
  downloadCommand,
  localLines,
  openedOnLocalhost,
  reconfigureCommand,
  START_COMMAND,
  usesIdentityProvider,
} from "./setupCommands";

function Step({ number, title, children }: { number: number; title: string; children: ReactNode }) {
  return (
    <Stack spacing={1}>
      <Typography variant="subtitle1" sx={{ fontWeight: 600 }}>
        {number}. {title}
      </Typography>
      {children}
    </Stack>
  );
}

const StepText = ({ children }: { children: ReactNode }) => (
  <Typography variant="body2" color="text.secondary">
    {children}
  </Typography>
);

/** What to put in the ClickHouse lines, and the identity provider's. */
const FillIn = () => (
  <>
    <StepText>
      Then fill in the ClickHouse lines in .env: its address, such as
      https://clickhouse.example.com:8443, and an admin login, which only the first start needs.
      Keep the quotes around the password, and put a \ before any &apos; in it.
    </StepText>
    {usesIdentityProvider() && (
      <StepText>
        The KEY_MANAGER lines are ThunderID&apos;s. Change them if you use another identity
        provider.
      </StepText>
    )}
  </>
);

const NoPublicUrl = () => (
  <Alert severity="warning">
    You left the Public URL empty, so agents and people will look for observability on localhost,
    their own machine. You can set it later with Edit.
  </Alert>
);

const isPublicUrlEmpty = (connection: ObservabilityConnection) =>
  !connection.publicUrl && !setInConfig(connection);

const PROXY =
  "On that machine, your https proxy at the Public URL sends /v1/traces to 127.0.0.1:4318 and the rest to 127.0.0.1:9098.";

const StartStep = ({ number }: { number: number }) => (
  <Step number={number} title="Start">
    <CommandField display={START_COMMAND} copyLabel="start command" />
  </Step>
);

interface LocalStepsProps {
  connection: ObservabilityConnection;
  reconfigure: boolean;
}

function LocalSteps({ connection, reconfigure }: LocalStepsProps) {
  if (reconfigure) {
    return (
      <StepText>
        Observability on Agent Manager&apos;s machine connects again by itself. There&apos;s
        nothing to run.
      </StepText>
    );
  }
  return (
    <>
      {isPublicUrlEmpty(connection) && !openedOnLocalhost() && <NoPublicUrl />}
      {connection.publicUrl && <StepText>{PROXY}</StepText>}
      <Step number={1} title="Configure">
        <StepText>
          Add these lines to the .env file next to Agent Manager&apos;s docker-compose.yml.
        </StepText>
        <CommandField display={localLines()} kind=".env" copyLabel=".env lines" />
        <FillIn />
      </Step>
      <StartStep number={2} />
    </>
  );
}

interface RemoteStepsProps {
  connection: ObservabilityConnection;
  /** Shown only now. */
  credential: string;
  /** Observability was set up before, and needs only the new credential. */
  reconfigure: boolean;
  /** Observability may have a .env already. */
  replacesEnv: boolean;
}

function RemoteSteps({ connection, credential, reconfigure, replacesEnv }: RemoteStepsProps) {
  const credentialNote = (
    <Alert severity="info">
      Copy the command in step {reconfigure ? 1 : 2} now. Its credential isn&apos;t shown again.
    </Alert>
  );
  if (reconfigure) {
    return (
      <>
        {credentialNote}
        <Step number={1} title="Configure">
          <StepText>
            In the amp-observability folder on the other machine, add the new credential to .env.
          </StepText>
          <CommandField
            display={reconfigureCommand(CREDENTIAL_PLACEHOLDER)}
            copyValue={reconfigureCommand(credential)}
            copyLabel="configure command"
          />
        </Step>
        <StartStep number={2} />
      </>
    );
  }
  return (
    <>
      {isPublicUrlEmpty(connection) && <NoPublicUrl />}
      <Alert severity="warning">
        Agent Manager&apos;s certificate isn&apos;t checked, so this trusts whoever answers at its
        address. On a network you don&apos;t trust, use https addresses with a real certificate, and
        set MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY to false.
      </Alert>
      {credentialNote}
      <StepText>
        {PROXY} The machine must reach Agent Manager on both of the addresses in step 2.
      </StepText>
      <Step number={1} title="Download">
        <CommandField display={downloadCommand(connection.image)} copyLabel="download command" />
      </Step>
      <Step number={2} title="Configure">
        {replacesEnv && (
          <StepText>
            This replaces the .env that&apos;s there, so copy what you need from it first.
          </StepText>
        )}
        <CommandField
          display={configureCommand(connection.image, CREDENTIAL_PLACEHOLDER)}
          copyValue={configureCommand(connection.image, credential)}
          copyLabel="configure command"
        />
        <FillIn />
        {agentManagerIsLocal() && (
          <StepText>
            In the AGENT_MANAGER lines, replace localhost with Agent Manager&apos;s address, as the
            other machine reaches it.
          </StepText>
        )}
      </Step>
      <StartStep number={3} />
    </>
  );
}

interface SetupStepsProps extends Omit<RemoteStepsProps, "credential" | "replacesEnv"> {
  credential: string | undefined;
  /** Why there is no credential. */
  credentialError: string | undefined;
  /** Makes the credential, which only another machine needs. */
  onNeedCredential: () => void;
}

/** The commands that run observability, on Agent Manager's machine or another. */
export function SetupSteps({
  connection,
  credential,
  credentialError,
  onNeedCredential,
  ...props
}: SetupStepsProps) {
  // Reconfigured, Agent Manager's machine has nothing to run.
  const [tab, setTab] = useState<"local" | "remote">(props.reconfigure ? "remote" : "local");
  const [reconfigure, setReconfigure] = useState(props.reconfigure);
  const openTab = (value: "local" | "remote") => {
    setTab(value);
    if (value === "remote" && !credential) onNeedCredential();
  };
  return (
    <Stack spacing={3}>
      <Box sx={{ borderBottom: 1, borderColor: "divider" }}>
        <Tabs value={tab} onChange={(_, value) => openTab(value)} aria-label="Where observability runs">
          <Tab value="local" label="Agent Manager's machine" />
          <Tab value="remote" label="Another machine" />
        </Tabs>
      </Box>
      {tab === "local" && <LocalSteps connection={connection} reconfigure={reconfigure} />}
      {tab === "remote" && credential && (
        <RemoteSteps
          connection={connection}
          credential={credential}
          reconfigure={reconfigure}
          replacesEnv={props.reconfigure}
        />
      )}
      {tab === "remote" && !credential && credentialError && (
        <Alert
          severity="error"
          action={
            <Button color="inherit" size="small" onClick={onNeedCredential}>
              Try again
            </Button>
          }
        >
          {credentialError}
        </Alert>
      )}
      {tab === "remote" && !credential && !credentialError && (
        <CircularProgress size={16} aria-label="Making a credential" />
      )}
      {reconfigure && (
        <Box>
          <Button variant="text" size="small" onClick={() => setReconfigure(false)}>
            Show all the setup steps
          </Button>
        </Box>
      )}
    </Stack>
  );
}
