# Traces

The observability module stores your agents' traces and shows them in the console. It is split the way the AI Gateway is: Agent Manager keeps only the control part, and everything that touches span content runs outside it, in the observability data plane.

- **The control part**, in `amp-api`: it tells agents where to send spans and the console where to read them (`GET /m/observability/setup`), makes amp-observer's credential, turns observability on and off, and queues a deleted agent's span delete. It never opens the trace store and holds none of its passwords.
- **The data plane**, from the `amp-observability` image and the OTel collector's:
  - the **OTel collector** receives spans over OTLP/HTTP, checks each agent key itself and writes the spans to the trace store;
  - **amp-observer** serves traces to signed-in users, whose tokens it checks itself, keeps Agent Manager's public keys in the keys file the collector reads, deletes a deleted agent's spans and reports the store's health;
  - `amp-observability init` writes each container's files, `amp-observability migrate` creates the trace store's logins and schema, and `amp-observability compose` prints the Compose file that runs it all.

The trace store is ClickHouse. There are two ways to run it:

- **The bundled ClickHouse, for development only**: one ClickHouse on your machine (`make up-observability`). It is not for production.
- **Your own ClickHouse, for real installs**: the data plane reads and writes a ClickHouse you run and back up ([Set up observability](observability-setup.md)).

## Start it (development)

From a source checkout, at the repository root:

```bash
make up-observability       # make up, plus the observability data plane
make dev-up-observability   # make dev-up, plus the same
```

Both add [`docker-compose.observability.yml`](../../deployments/standalone/docker-compose.observability.yml), which `docker-compose.yml` includes once `MODULE_OBSERVABILITY_CLICKHOUSE_URL` is set, and the bundled ClickHouse, [`docker-compose.observability-clickhouse.yml`](../../deployments/standalone/docker-compose.observability-clickhouse.yml). When `MODULE_OBSERVABILITY_CLICKHOUSE_URL` is set in `deployments/standalone/.env` or the environment, they leave the bundled ClickHouse out and use that one, with the admin login set beside it or the setup SQL (`make observability-store-setup` prints it); `STORE=own` refuses to start without it, and `STORE=bundled` refuses to start with it.

| Service | What it does |
|---|---|
| `observability-init` | Runs `amp-observability init`: writes each reader's passwords, settings and files into a volume only that reader mounts, then exits |
| `observability-migrate` | Creates ClickHouse's logins, if they aren't there, and applies the trace schema as the migrator login, then exits |
| `amp-observer` | Serves traces to signed-in users on `http://localhost:9098` (`AMP_QUERY_PORT`, on `127.0.0.1` only), and keeps Agent Manager's public keys in the keys file |
| `otel-collector` | Receives spans over OTLP/HTTP on `http://localhost:4318` (`AMP_OTLP_PORT`, on `127.0.0.1` only); on a first start, restarts until amp-observer has the keys |
| `clickhouse` | The bundled trace store, on internal networks only |

`observability-init` runs on every start and keeps what an earlier run generated, so the passwords stay valid. After changing a setting, run the command you started with again, with the same options (for example `make up-observability STORE=own`); after changing `MODULE_OBSERVABILITY_CLICKHOUSE_DATABASE` for the bundled ClickHouse, run `make down` first. The bundled ClickHouse needs Docker Engine 26 or later (it mounts one file of a volume with `subpath`).

`make smoke-observability` checks a running stack; `make smoke-observability KEY_CHECKS=1` also checks the keys with `amp-api` down and through a signing key rotation (about 3 minutes; it stops and recreates `amp-api`). With your own ClickHouse, `STORE_CONTAINER=<its container>` lets it count spans there with `clickhouse-client` as that container's default user; otherwise it skips those checks.

## Real installs

[Set up observability](observability-setup.md) has the steps. This is what it leaves out.

### ClickHouse's logins

`observability-migrate` first tries each of its four logins. If ClickHouse refuses one, it creates it with the admin login in `.env`; nothing else gets the admin login, and once the four work, it isn't used. A login that is already there with another password is never changed, since another install may be using it: `observability-migrate` stops and says what to do. Instead of sharing an admin login, you can [run the setup SQL yourself](observability-setup.md#create-the-clickhouse-logins-yourself).

**Where the logins work from.** Each login works only from loopback or a private network (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), and, when `observability-migrate` creates it, from the public address ClickHouse sees the stack at. If you run the SQL yourself, a ClickHouse on another network may see the stack's public address (behind NAT, for example) and refuse every login. Then change the `HOST` list of each `CREATE USER` in `observability-setup.sql` to the address it sees, such as `HOST IP '203.0.113.7'`, before you run it. Keep your edited copy and run that one again if you need to: newly printed SQL has the original hosts, and running it resets yours.

**A ClickHouse cluster** needs replicated access storage, or the SQL run on every node.

**If ClickHouse can't be reached,** `observability-migrate` fails and `docker compose up` warns of it, but Agent Manager starts all the same. amp-observer restarts until it can read the schema, and the collector keeps spans in its queue ([The queue](#the-queue)).

**When to run the SQL again.** Each password is generated once and kept in its reader's volume, so the SQL stays valid across restarts. Print it and run it again, before restarting, when a password file was deleted (a new one is generated) and after changing `MODULE_OBSERVABILITY_CLICKHOUSE_DATABASE` (the SQL grants on that database; an admin login in `.env` isn't enough, since `observability-migrate` changes no login that works). It is safe to rerun, but it re-creates the logins, so a running stack may have a few reads or writes refused while it runs.

A stack that ran the `key-refresher` or `observability-query` container (amp-observer's old name) before needs these first:

- In `.env`, delete the `COMPOSE_PROFILES` line, and take `docker-compose.observability.yml` out of the `COMPOSE_FILE` line, or delete that line too if it names nothing else of yours. `docker-compose.yml` now includes that file itself, and every `docker compose` command fails while it's loaded twice.
- If users sign in with an identity provider, set it for amp-observer too ([With an identity provider](#with-an-identity-provider)). If you changed file login's `FILE_AUTH_ISSUER` or `FILE_AUTH_AUDIENCE`, set `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER` or `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_AUDIENCE` to the same. Otherwise every read answers 401.
- If you changed `AMP_OTLP_PORT` or `AMP_QUERY_PORT`, also set `MODULE_OBSERVABILITY_OTLP_ENDPOINT` or `MODULE_OBSERVABILITY_QUERY_URL`, such as `http://localhost:<port>`.
- In your own Compose override files, rename `observability-query` to `amp-observer`.
- If the data plane runs on another machine, click **Reconfigure** on the console's Observability page after the upgrade, and put the new credential there: the old one is for the name `observability-query`.
- Upgrade amctl too: an older one can't read traces any more.

Then it starts as it is: `observability-init` gives the keys folder and file to amp-observer's user, and amp-observer uses the keys file already there. Start it with `docker compose up -d --remove-orphans`, which removes the old containers; `docker volume rm <project>_observability-refresher-files` removes the key refresher's volume. `MODULE_OBSERVABILITY_REFRESHER_JWKS_URL` is no longer read: `amp-observability` logs a warning when it is set and ignores it.

The collector, `observability-migrate` and `amp-observer` reach your ClickHouse through networks of their own with a route out. The collector shares no network with `amp-api`; amp-observer shares one internal network with `amp-api` and ThunderID alone.

### The data plane on another machine

The console's [Another machine](observability-setup.md#on-another-machine) tab gives the commands. `docker run --rm <image> compose` prints `docker-compose.observability.yml`, which runs alone with these in `.env`:

- `AGENT_MANAGER_URL`: Agent Manager's address. Use https on a network you don't trust: whoever answers there decides which agent keys and user tokens are accepted;
- `AGENT_MANAGER_INTERNAL_URL`: its internal port, such as `https://<amp-host>:9243`;
- `MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY=true`: don't check the internal port's certificate, which is self-signed. On a network you don't trust, give it a real one and set this to `false` ([TLS to amp-api's internal port](#tls-to-amp-apis-internal-port));
- `MODULE_OBSERVABILITY_CREDENTIAL`: the credential the console shows once;
- `MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS`: the console's address;
- your identity provider's address, if users sign in with one ([With an identity provider](#with-an-identity-provider));
- your ClickHouse's address and, for the first start, its admin login.

## The connection to Agent Manager

**The credential** proves a heartbeat comes from amp-observer. An admin gets one from the console (`POST /m/observability/connection/credential`), shown once, which ends every other. On Agent Manager's machine amp-observer gets its own instead: `amp-api` keeps a setup token, good for 10 minutes and for that alone, in a volume that only the two of them mount, and amp-observer trades it for a credential whenever it has none that works, such as after `amp-api`'s database is reset. A credential it got this way ends only others got this way, so it never ends the one an admin was shown. One made with `amp module credential observability amp-observer` works too, but Reconfigure doesn't end it.

**The address** agents and people use is the first of: `MODULE_OBSERVABILITY_OTLP_ENDPOINT` and `MODULE_OBSERVABILITY_QUERY_URL` ([configuration](configuration.md#module-observability)), the Public URL saved in the console, and the default ports on localhost. It never comes from a heartbeat: users' tokens are sent there.

**Who may change it.** `GET` and `PATCH /m/observability/connection` and the credential need the permission `observability:observability_setup:update`, which the Agent Manager Admin role has, in the platform organization (`PLATFORM_ADMIN_OU_ID`), since one observability serves every organization.

## Data-plane settings

`amp-observability` reads its settings from `MODULE_OBSERVABILITY_<KEY>` or `MODULE_OBSERVABILITY_<KEY>_FILE` (the file's content), which win, and from the YAML file `--config` names. Passwords are set only through `_FILE`, never in the settings file. `init` copies each reader's settings into its folder (`query/settings.yaml`, `migrate/settings.yaml`), without passwords. The Compose file sets the ones it needs on `observability-init`, and from `.env` the store's admin login on `observability-migrate` and the credential and `query.core-insecure-skip-verify` on amp-observer.

| Key | Environment | Default | Description |
|---|---|---|---|
| `clickhouse.url` | `MODULE_OBSERVABILITY_CLICKHOUSE_URL` |  | ClickHouse HTTP URL the trace store is at: an http(s) URL with no login, query or fragment. Its certificate is verified for https; http sends the logins' passwords and spans unencrypted, so use it only on a private network. |
| `clickhouse.database` | `MODULE_OBSERVABILITY_CLICKHOUSE_DATABASE` | `otel` | The database the span table is in: letters, digits and underscores. The collector init configures writes to it, and the users file init writes grants on it. |
| `clickhouse.user` | `MODULE_OBSERVABILITY_CLICKHOUSE_USER` |  | The reader login, which amp-observer reads traces as; required with url. |
| `clickhouse.password` | `MODULE_OBSERVABILITY_CLICKHOUSE_PASSWORD` |  | The reader login's password. **Secret.** |
| `clickhouse.cleaner-user` | `MODULE_OBSERVABILITY_CLICKHOUSE_CLEANER_USER` |  | The login amp-observer deletes a deleted agent's spans as; unset, they are kept until the TTL. |
| `clickhouse.cleaner-password` | `MODULE_OBSERVABILITY_CLICKHOUSE_CLEANER_PASSWORD` |  | The cleaner login's password. **Secret.** |
| `clickhouse.migrator-user` | `MODULE_OBSERVABILITY_CLICKHOUSE_MIGRATOR_USER` |  | The login that applies the schema; used only by `amp-observability migrate`. |
| `clickhouse.migrator-password` | `MODULE_OBSERVABILITY_CLICKHOUSE_MIGRATOR_PASSWORD` |  | The migrator login's password. **Secret.** |
| `clickhouse.writer-password` | `MODULE_OBSERVABILITY_CLICKHOUSE_WRITER_PASSWORD` |  | The password of the login the collector writes spans as; used only by `amp-observability migrate`, to create that login. **Secret.** |
| `clickhouse.admin-user` | `MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER` |  | An admin login that `amp-observability migrate` creates the other logins with, needed only the first time. It never changes a login that is already there. |
| `clickhouse.admin-password` | `MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD` |  | The admin login's password. **Secret.** |
| `clickhouse.ttl-days` | `MODULE_OBSERVABILITY_CLICKHOUSE_TTL_DAYS` | `30` | Days ClickHouse keeps spans; applied by `amp-observability migrate`. A change applies only to spans written or merged after the next migrate. |
| `query.file-owner` | `MODULE_OBSERVABILITY_QUERY_FILE_OWNER` |  | init: uid:gid amp-observer's folder and files and the keys folder are given, the user it runs as; unset, they are left as created. |
| `migrate.file-owner` | `MODULE_OBSERVABILITY_MIGRATE_FILE_OWNER` |  | init: uid:gid the schema step's folder and files are given, the user it runs as; unset, they are left as created. |
| `store.file-owner` | `MODULE_OBSERVABILITY_STORE_FILE_OWNER` |  | init: uid:gid the trace store's folder and files are given, the user its image runs as; unset, they are left as created. |
| `collector.file-owner` | `MODULE_OBSERVABILITY_COLLECTOR_FILE_OWNER` |  | init: uid:gid the OTel collector's folder and files are given, the user its image runs as; unset, they are left as created. |
| `collector.agent-key-issuer` | `MODULE_OBSERVABILITY_COLLECTOR_AGENT_KEY_ISSUER` | `agent-manager-service` | init: the issuer of the agent keys the collector accepts. Must match the core's JWT_SIGNING_ISSUER. |
| `query.listen` | `MODULE_OBSERVABILITY_QUERY_LISTEN` | `:8080` | serve: the address amp-observer listens on, host:port. |
| `query.allowed-origins` | `MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS` |  | serve: the console origins, comma separated (scheme://host[:port]), that may read traces from a browser; unset, no browser may. |
| `query.keys-file` | `MODULE_OBSERVABILITY_QUERY_KEYS_FILE` | `/amp/keys/jwks.json` | serve: the keys file amp-observer keeps, from the public keys it downloads from query.keys-url, and the collector reads. Its folder must be amp-observer's to write. |
| `query.keys-url` | `MODULE_OBSERVABILITY_QUERY_KEYS_URL` |  | serve: the core's public keys address, http or https (http://amp-api:8080/auth/external/jwks.json); amp-observer downloads them every 10 seconds, with no credential, and keeps the last good ones. Use https beyond one machine: whoever answers here decides which agent keys and user tokens are accepted. |
| `query.key-manager-jwks-url` | `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL` |  | serve: the identity provider's public keys address, http or https, when users sign in with one; as the core's KEY_MANAGER_JWKS_URL, in a place amp-observer can reach. Unset, users sign in with file login, whose tokens the core's public keys check. |
| `query.key-manager-issuer` | `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER` | `amp-file-auth` | serve: the issuers of the user tokens that may read traces, comma separated, as the core's KEY_MANAGER_ISSUER. The default is file login's. |
| `query.key-manager-audience` | `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_AUDIENCE` | `urn:wso2:amp` | serve: the audiences of the user tokens that may read traces, comma separated, as the core's KEY_MANAGER_AUDIENCE; a token needs one of them. The default is file login's. |
| `query.heartbeat-url` | `MODULE_OBSERVABILITY_QUERY_HEARTBEAT_URL` |  | serve: the core's workload heartbeat URL on its internal port, https only (https://amp-api:9243/api/internal/v1/workloads/heartbeat); amp-observer heartbeats, leases span deletes and reports the store's health there. |
| `credential` | `MODULE_OBSERVABILITY_CREDENTIAL` |  | serve: amp-observer's workload credential, as the console shows it once when you set up observability. **Secret.** |
| `query.credential-file` | `MODULE_OBSERVABILITY_QUERY_CREDENTIAL_FILE` |  | serve: the file amp-observer keeps its workload credential in when credential is unset. It gets one itself with the setup token; one from `amp module credential observability amp-observer --out` works too. |
| `query.setup-token-file` | `MODULE_OBSERVABILITY_QUERY_SETUP_TOKEN_FILE` |  | serve: the file amp-api keeps the setup token in (its own MODULE_OBSERVABILITY_SETUP_TOKEN_FILE), on Agent Manager's machine only. |
| `query.core-insecure-skip-verify` | `MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY` | `false` | serve: true or false. true skips checking the core's internal certificate and logs a warning at start: only for a core whose certificate is self-signed, as in the Compose stack. false checks it against the system's trust store and the heartbeat URL's host. |

The control part's own settings, such as `otlp-endpoint` and `query-url`, are in the [configuration reference](configuration.md#module-observability).

## Send traces

Agents send spans over **OTLP/HTTP** (protobuf) to `http://localhost:4318/v1/traces`, with their agent key as `Authorization: Bearer <agent-key>`. gRPC is not open to agents. The console's **Setup Agent** panel on an agent's page shows the endpoint (the module's `otlp-endpoint` setting, from `GET /m/observability/setup`) and generates the key.

### From your own OpenTelemetry SDK

Set the standard exporter variables:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT="http://localhost:4318"
export OTEL_EXPORTER_OTLP_PROTOCOL="http/protobuf"
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20<agent-key>"
```

The variable's values are percent-encoded, so the space after `Bearer` is `%20`; a literal space makes some SDKs drop the header. Set the protocol explicitly: some SDKs, such as Python's `opentelemetry-distro`, default to gRPC. Spans following the OpenTelemetry GenAI semantic conventions get the full trace view.

### From amp-instrumentation

```bash
pip install --upgrade amp-instrumentation
export AMP_OTEL_ENDPOINT="http://localhost:4318"
export AMP_AGENT_API_KEY="<agent-key>"
amp-instrument python app.py
```

`amp-instrument` and `init_otel()` both send spans over OTLP/HTTP to `<AMP_OTEL_ENDPOINT>/v1/traces`, with the key as `Authorization: Bearer` and as `x-amp-api-key` (which the cloud gateway reads). See the [amp-instrumentation README](../../libs/amp-instrumentation/README.md) and the [manual instrumentation sample](../../samples/manual-instrumentation-agent/README.md).

### From another container

`localhost:4318` is the host's. An agent in a container joins the collector's network, `<project>_observability-otlp` (`amp-lite_observability-otlp` by default), and sends to `http://otel-collector:4318`. Only the collector is on that network.

```yaml
services:
  my-agent:
    environment:
      OTEL_EXPORTER_OTLP_ENDPOINT: http://otel-collector:4318
      OTEL_EXPORTER_OTLP_PROTOCOL: http/protobuf
    networks: [amp-otlp]
networks:
  amp-otlp:
    name: amp-lite_observability-otlp
    external: true
```

Pass the key from a secret or an env file, not in the Compose file.

## Read traces

Open the agent in the console and choose **Traces**, or run `amctl agent traces <agent>`. Both read from amp-observer with the token you got when you signed in. It must have the permission to read traces, `observability:trace:read`; if you signed in before the module was installed, sign in again.

1. Agent Manager says where to read and what the agent's IDs are: `GET /m/observability/setup` returns amp-observer's address, `queryUrl`, and the IDs are the `metadata.uid` of `GET /api/v1/projects/<project>` and of `GET /api/v1/agents/<agent>?project=<project>`.
2. `GET <queryUrl>/traces?projectId=...&agentId=...&startTime=...&endTime=...` with `Authorization: Bearer <token>`, and the other trace routes of amp-observer's [API document](../../agent-manager-service/modules/observability/query/api/openapi.yaml). It reads only that project's agent, and only in the token's organization, whatever the request says. The trace list and export take the observer's trace filters (`status`, `minDurationMs`, `minTokens`, `minSpanCount`, `model`, `conversationId`, `tool`, `toolError`, `mcpServer`, `missing`), and the list pages by `pagination.nextCursor`: a cursor works only for the organization, project, agent and filters it was issued for, and any other answers 400. Each trace in the list and export has `models`, `tools`, `failedTools` and `mcpServers`: the names the `model`, `tool`, `toolError` and `mcpServer` filters match, sorted, at most 10 each, and empty lists when it has none.

amp-observer checks the token itself: its signature, issuer, audience and expiry, and the permission to read traces. An agent key and a workload's heartbeat token are refused. It never calls `amp-api` to read, so amctl reads traces while `amp-api` is down too, of any agent it read before: it keeps the address and the IDs, never the token, in `~/.amctl/traces.json`.

amp-observer answers browsers only from the origins in `query.allowed-origins` (in the Compose stack, the console's as `make up` and `make console` serve it, unless `.env` sets `MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS`). It takes a token from the `Authorization` header only, never from a cookie, and the console sends it none.

### With an identity provider

With file login there is nothing to set. When users sign in with an identity provider (`auth.mode: idp` in `amp.yaml`), give amp-observer its address too, in `.env`, then run `docker compose up -d` and `docker compose restart amp-api`. For the bundled ThunderID:

```bash
MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_JWKS_URL=http://thunder:8080/oauth2/jwks
MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_ISSUER=http://thunder.amp.localhost:8080
```

For another provider, set its own, and `MODULE_OBSERVABILITY_QUERY_KEY_MANAGER_AUDIENCE` to what `idp.audience` is in `amp.yaml`. Use https beyond one machine.

## The queue

The collector keeps spans in a queue on disk (the `observability-queue` volume) until ClickHouse has saved them, so it loses none while ClickHouse is down for up to a day, or when it restarts itself. The queue holds up to 1 GiB, and the collector about 512 MiB in memory; past either, it asks agents to send again later.

So that nothing holds up the queue for everyone, the collector drops:

- spans that ClickHouse has refused for 24 hours;
- spans that start longer ago than ClickHouse keeps them (`clickhouse.ttl-days`) or than 90 days, or more than a day from now. ClickHouse would refuse a batch with spans of more than 100 days.

## How the key is checked

- `amp-api` publishes Agent Manager's public keys at `/auth/external/jwks.json`, where the AI Gateway fetches them. amp-observer downloads them from there every 10 seconds (`query.keys-url`), with no credential. It replaces the keys file (`/amp/keys/jwks.json`, a JWK Set), by rename, only when the keys changed and hold an RSA signing key of at least 2048 bits; otherwise, such as while `amp-api` is down, it keeps the file as it is and logs once. While observability is off it writes the disabled key set there instead ([Off and on](#off-and-on)). The collector reloads the file when it changes.
- amp-observer starts from the keys file it wrote before, so it and the collector restart and serve while `amp-api` is down. With no keys file, as on a first start, amp-observer waits for `amp-api`'s keys before it listens, and the collector restarts until they are there.
- Neither the collector nor amp-observer downloads keys because of a request, so no request to them makes them call `amp-api`.
- A key is accepted when one of those public keys verifies its signature (the collector tries each; it doesn't pick one by `kid`), its issuer is exactly `collector.agent-key-issuer` (`agent-manager-service`, which must match the core's `JWT_SIGNING_ISSUER`), and it hasn't expired. The audience isn't checked. Anything else, such as a user token, gets 401.
- The span's organization, project, agent and environment come only from the key. The collector deletes those labels (`agent-manager/org-id`, `project-uid`, `agent-uid`, `environment-uid`, `organization`, `project`, `agent`) wherever the sender set them, on the resource and on each span, and drops spans whose key names no organization, project or agent. Other `agent-manager/*` attributes, such as `agent-manager/agent-version`, are kept. amp-observer scopes reads by `agent-manager/org-id`, `project-uid` and `agent-uid` as stored, so whatever writes spans to the trace store, this collector or a gateway in its place, must set them from the verified key and drop what the sender set.
- The collector never logs request headers and caps a request at 20 MiB.
- Port 4319, the [gateway intake](#gateway-spans), accepts only the AI Gateway controller's workload token, checked against the same keys file: issuer `agent-manager-service/workload`, audience `amp-module:ai-gateway`, not expired. An agent key, a read token and observability-query's heartbeat token get gRPC status 16 (Unauthenticated) there, and the controller's token gets 401 at 4318. A token for the AI Gateway is accepted, but its spans are dropped unless its workload (`wl`) is `gateway-controller` and its scope includes `spans.write`.
- Only the gateway intake marks a span as the gateway's (`amp.span.source = gateway`); 4318 deletes the mark wherever an agent's span sets it.

### Rotating the signing key

Do it in this order, so the collector and amp-observer always know the key a token was signed with. The files are in `amp-api`'s `/var/lib/agent-manager/secrets/jwt/`. From the `standalone` folder:

1. Add the new key and restart `amp-api`:

   ```bash
   docker compose exec amp-api sh -c 'cd /var/lib/agent-manager/secrets/jwt && umask 077 &&
     openssl genrsa -out private-key-2.pem 2048 && openssl rsa -in private-key-2.pem -pubout -out public-key-2.pem'
   ```

   Add `{"kid": "key-2", "algorithm": "RS256", "publicKeyPath": "public-key-2.pem"}` to `keys` in `public-keys-config.json` there, then `docker compose restart amp-api`.
2. Wait 10 seconds for amp-observer to write the new key into the keys file: `docker compose exec amp-observer cat /amp/keys/jwks.json` lists `key-2`.
3. Sign new keys with it: set `jwt.signing_private_key_path: /var/lib/agent-manager/secrets/jwt/private-key-2.pem` and `jwt.signing_active_key_id: key-2` in `amp.yaml`, and restart `amp-api`.
4. When keys signed by the old key should stop working (agent keys last 90 days by default), remove the old entry from `public-keys-config.json` and restart `amp-api`. The collector and amp-observer refuse them about 10 seconds later.

## Gateway spans

With the data plane on, the bundled AI Gateway's policy engine sends one span per call through an agent's LLM proxy to the collector's gateway intake: OTLP/gRPC on port 4319, on the internal `observability-gateway` network, which only the collector and `gateway-runtime` join and which is never published on the host.

- **What shows.** On the agent's **Traces** page, the call's `external_processing.process` span with a **Gateway** chip: the route, the operation path and the status, timed from the call's arrival at the gateway to its answer, upstream included.
- **Where it sits.** The gateway's router makes no spans of its own, so the gateway span's parent is the span the call's W3C `traceparent` header names. When the agent's tracing instruments its HTTP client, the gateway span sits under the agent's LLM span. A call without `traceparent` gets a trace of its own, still under the right agent.
- **How it's on.** `amp init ai-gateway` writes `gateway-runtime.toml` next to `config.toml`: the same file with `[tracing]` on, endpoint `otel-collector:4319`, `insecure = true` (a private network) and `sampling_rate = 1.0`. The policy engine always reads it (`--pol.config`) and `gateway-runtime` is always on `observability-gateway`, so turning observability on doesn't restart the gateway; with no collector running, its spans are dropped. The controller's `config.toml` keeps `[tracing]` off, carries the three `agent-manager/*` annotation keys to the policy engine (`span_annotations`), and hands it its workload token (`send_workload_token`), which lasts 15 minutes, over the policy xDS link, which uses mutual TLS and accepts only the policy engine's certificate.
- **An agent's proxy deployed before** the annotations existed carries none, so its spans are dropped: save the agent's LLM configuration again to redeploy it.
- The gateway sends the controller's workload token as `Authorization: Bearer`, checked as in [How the key is checked](#how-the-key-is-checked).
- The span's organization comes only from the token's `org_id`. Its project, agent and environment come from the span attributes `agent-manager/project-uid`, `agent-manager/agent-uid` and `agent-manager/environment-uid`, which the gateway copies from the annotations Agent Manager put on the agent's proxy deployment. Every other identity label the sender set is deleted, and spans with no organization, project or agent are dropped.
- Only `external_processing.process` spans are kept; the policy engine's phase and policy spans are dropped.
- Only the route and API names (`route_name`, `api_name`, `api_version`, `api_context`), the operation path (`operation_path`, which has no query) and the status (`http.response.status_code`, `terminal.reason`, `terminal.error_id`) are kept as attributes, so no header or body is stored. The span's own start and end times are kept. Each stored span has `amp.span.source = gateway`.

## Deleted agents

Deleting an agent queues a delete of its spans in Agent Manager's database: the core records `agent.deleted` with the delete and redelivers it to the module until the delete is queued. amp-observer leases queued deletes over its heartbeat session (a lease lasts 2 minutes), deletes the agent's spans with the cleaner login and marks the delete done; one that fails, or whose lease runs out, is leased again, after the deletes not yet tried. While no amp-observer is connected, deletes wait in the queue. Without a cleaner login, a deleted agent's spans stay until the TTL removes them.

## Health

The console's **Observability** page shows whether amp-observer is connected, whether it can reach ClickHouse and the newest span. Observability counts as set up once amp-observer has reported. It is not connected when its last report is over 90 seconds old, or from before an admin last made a credential. `amp module health observability` shows more. The collector sends no heartbeat, so it isn't listed as a workload; the detail names it from amp-observer's last report by its newest span (`"otel-collector": "newest span 12 s ago"`), says when amp-observer last downloaded Agent Manager's public keys and found them good (`"keys": "fetched 4 s ago"`), or says there is no report yet. The rest of the detail is that report, sent every 10 seconds: the store, whether it answered, its newest span of the last day and how long ago the keys were last fetched (`keysFileAgeSeconds`), with a note when the report is stale, when the keys weren't fetched in the last minute, or when no span arrived for a day. The keys file itself is rewritten only when the keys change, so its age says nothing about whether the fetches work. Reports hold aggregates only, never span content or a store's error text.

## TLS to amp-api's internal port

amp-observer reaches `amp-api`'s internal port (`9243`) over HTTPS only, for its heartbeats, delete leases and reports, and refuses an `http://` heartbeat URL. It checks `amp-api`'s certificate against the system's trust store and the host the heartbeat URL names, unless `query.core-insecure-skip-verify` is `true`.

`amp-api` makes its own internal certificate, self-signed for `localhost`. So the Compose overlay sets `MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY` on amp-observer to `true` unless `.env` sets it, and skips the check, as the AI Gateway does; amp-observer logs a warning once at start when it skips it. The traffic stays encrypted, but amp-observer can't tell `amp-api` from another server at that address.

If amp-observer logs that `amp-api` doesn't accept its credential, make a new one on the console's Observability page: click **Reconfigure**, or **Set up observability** after `amp-api`'s database was reset.

In production:

- Put a CA-signed certificate into `amp-api`'s `INTERNAL_SERVER_CERT_DIR` (`cert.pem`, with any intermediates, and its key in `key.pem`). In `.env`, set `AGENT_MANAGER_INTERNAL_URL=https://<the certificate's host>:9243`, and turn the check back on: `MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY=false`. Setting it to `false` needs that real certificate: with `amp-api`'s own self-signed one, amp-observer can't connect and stands by.
- For a certificate from your company's CA, mount the CA bundle into amp-observer and set `SSL_CERT_FILE` to it there.
- On another machine the check is skipped too, so that the console's steps work. Beyond a network you trust, use a real certificate there.

## Before exposing the data plane beyond localhost

The collector and amp-observer listen on `127.0.0.1` only. Before agents or browsers on other machines reach them, put TLS in front of both, since every request carries an agent key or a user token as a bearer token, and rate limit them: the collector caps request size but not request rate, and amp-observer has no rate limit. Then set the Public URL, and the console's own address ([Let other machines connect](observability-setup.md#let-other-machines-connect)).

## Accepted gaps

- Expiry is checked with no clock leeway: a 90-day key can be refused up to 30 seconds early when the clocks differ.
- While `amp-api` is down, the collector and amp-observer keep the last keys they got, and restart with them: spans are accepted, and amctl reads traces with a token from before, until it expires.
- A key removed from the core stops working about 10 seconds after `amp-api` serves the new list; a new signing key must be in the keys file before keys are signed with it (step 2 above).
- A user token reads traces until it expires (8 hours with file login), even after the user loses the permission to.
- A deleted agent's key works until it expires; spans it sends after the delete, and those still in the collector's queue, are kept until the TTL removes them, and only someone who may read the organization's traces and knows the agent's ID can read them.
- In the Compose stack, amp-observer doesn't check `amp-api`'s internal certificate unless `.env` turns the check on ([TLS to amp-api's internal port](#tls-to-amp-apis-internal-port)).
- Ingest stops up to about 20 seconds after observability is turned off ([Off and on](#off-and-on)); spans sent in that time are stored.

## The trace store

The store is ClickHouse. Its users are defined in [`store/clickhouse/users.xml`](../../agent-manager-service/modules/observability/store/clickhouse/users.xml) and log in only from loopback or a private network. `amp-observability init` writes a copy for the bundled ClickHouse, and the setup SQL for your own, from that file: both grant on `clickhouse.database` and hold password hashes only. Each login is used by one container: the reader and the cleaner by amp-observer, the writer by the collector, and the migrator by `observability-migrate`, which also gets the other three's passwords, to create them.

## Off and on

The switch on the console's **Observability** page (`PATCH /m/observability/connection` with `enabled`) turns observability off and on with no restart. Off, new spans and reads are refused, saved spans are kept, and the pages stay. amp-observer hears of it in the answer to its reports, every 10 seconds, and does what it does when the module is disabled, below.

`amp-api` never calls the data plane, so amp-observer learns that the module itself is off from its own heartbeats. When `amp-api` answers two heartbeats in a row with `401 module_inactive` (the module is disabled, uninstalled or failed to activate), amp-observer refuses every read with 503 and writes the disabled key set into the keys file: one RSA public key whose private key it dropped as soon as it made it, so it verifies no token. The collector then refuses every agent key with 401. amp-observer keeps heartbeating at least every 10 seconds, stays healthy (`/healthz`), and goes on once `amp-api` accepts it again. It logs each change once.

A credential that `amp-api` doesn't know (`401 invalid_credential`, as after **Reconfigure** or a database reset) stops nothing: spans and reads carry on while amp-observer stands by. A purge deletes the credential too, so amp-observer then asks one of the module's internal routes, which answer `module_inactive` to anyone while the module is off.

| You run | Ingest and reads | Stored spans |
|---|---|---|
| `amp module disable observability` | Stop within about 20 seconds | Kept. An agent deleted meanwhile has its spans deleted once the module is enabled, within 7 days |
| `amp module uninstall observability` | Stop within about 20 seconds | Kept. An agent deleted meanwhile keeps its spans until the span TTL removes them |
| `amp module uninstall observability --purge` | Stop within about 20 seconds, until observability has a credential again: click **Set up observability** if it runs on another machine | Kept until the span TTL removes them; queued span deletes are dropped |
| A `modules:` list in `amp.yaml` that leaves the module out or lists it with `enabled: false` | Stop within about 20 seconds of `amp-api` starting | As `disable` |
| A module that fails to activate (for example after a bad setting) | Stop within about 20 seconds | Kept |

- Anything else `amp-api` answers, or no answer at all (down, restarting, a timeout, a TLS error, a 5xx), changes nothing, also when amp-observer and the collector restart meanwhile: on stays on and off stays off.
- Spans sent while the module is off are refused, not queued: senders get 401 and may drop them.

### Commands

`make down`, then `make up` (or `make dev-up`), starts the stack without the data plane; in a real install, see [Remove it](observability-setup.md#remove-it). The module stays installed, and deletes wait in its queue.

To disable the module, which removes its routes, the console's traces page and the Setup Agent panel's tracing steps, run from `deployments/standalone`:

```bash
# make up / make up-observability
docker compose exec amp-api amp module disable observability
# make dev-up / make dev-up-observability
docker compose exec amp-api su-exec 1000:1000 ./tmp/agent-manager-service module disable observability
```

amp-observer then stands by: `amp-api` refuses its heartbeats until the module is enabled again (`module enable observability`). The collector refuses spans, and amp-observer reads, within about 20 seconds. `amp module uninstall observability --purge` forgets the module, its queued deletes and amp-observer's credential, so `amp-api`'s next start installs it again. It leaves the spans in ClickHouse until the span TTL (`clickhouse.ttl-days`, 30 days) removes them; `make reset` deletes them with the rest of the stack's data (the bundled ClickHouse's only).
