# Set up observability (before)

> This is how observability is set up today, before [the shorter setup](https://github.com/HasiniSama/agent-manager/blob/demo/observability-simple-setup/docs/amp-lite/observability-setup.md).

Observability saves your agents' traces in your own ClickHouse database and shows them in the Agent Manager console.

Setup has seven steps:

1. [Add three lines to `.env`](#step-1-add-three-lines-to-env)
2. [Restart Agent Manager](#step-2-restart-agent-manager)
3. [Install the observability module](#step-3-install-the-observability-module)
4. [Make the passwords](#step-4-make-the-passwords)
5. [Copy the SQL file out](#step-5-copy-the-sql-file-out)
6. [Run the SQL on your ClickHouse](#step-6-run-the-sql-on-your-clickhouse)
7. [Start it](#step-7-start-it)

## Before you start

You need:

- the Agent Manager release bundle, unpacked, with a `.env` file in its `standalone` folder (if there isn't one, run `cp .env.example .env`);
- a ClickHouse server that this machine can reach;
- an admin login for that ClickHouse, used once, in step 6;
- `clickhouse-client`, ClickHouse's command-line tool.

Run every command below in the `standalone` folder.

## Step 1: Add three lines to `.env`

```bash
MODULE_OBSERVABILITY_CLICKHOUSE_URL=https://clickhouse.example.com:8443
COMPOSE_FILE=docker-compose.yml:docker-compose.observability.yml
COMPOSE_PROFILES=observability
```

| Line | What it does |
|---|---|
| `MODULE_OBSERVABILITY_CLICKHOUSE_URL` | Says where your ClickHouse is |
| `COMPOSE_FILE` | Makes Docker load the observability file as well as the main one |
| `COMPOSE_PROFILES` | Turns on the services in the observability file |

All three are needed. With `COMPOSE_FILE` set, Docker no longer loads your own `docker-compose.override.yml`, so if you have one, add it to that line too.

## Step 2: Restart Agent Manager

```bash
docker compose up -d --wait amp-api
```

**What this does:** gives Agent Manager the addresses for sending and reading traces. If Agent Manager is already running, this restarts it.

## Step 3: Install the observability module

```bash
docker compose exec amp-api amp module install observability
```

**What this does:** turns on the observability feature inside Agent Manager. If you skip it, step 7 fails.

## Step 4: Make the passwords

```bash
docker compose run --rm observability-init
```

**What this does:** makes a password for each of the four ClickHouse logins, and writes the SQL that creates those logins. Both stay inside Docker volumes, so you don't see them yet.

## Step 5: Copy the SQL file out

```bash
docker compose run --rm --entrypoint cat observability-init /out/store/setup.sql > observability-setup.sql
```

**What this does:** starts the same container again, only to copy the SQL from its Docker volume into a file you can use.

## Step 6: Run the SQL on your ClickHouse

```bash
clickhouse-client --host clickhouse.example.com --secure --user <admin> --ask-password --multiquery < observability-setup.sql
```

**What this does:** creates the four logins on your ClickHouse.

## Step 7: Start it

```bash
docker compose up -d --wait
```

**What this does:** starts the services that receive, save and read traces.

Then sign out of the console and sign in again, so you can see traces.
