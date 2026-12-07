# Set up observability

Observability saves your agents' traces in your own ClickHouse database and shows them in the Agent Manager console.

Setup has three steps:

1. [Add your ClickHouse address](#step-1-add-your-clickhouse-address)
2. [Create the ClickHouse logins](#step-2-create-the-clickhouse-logins)
3. [Start it](#step-3-start-it)

If Agent Manager is already running, it keeps running while you do this.

## Before you start

You need:

- the Agent Manager release bundle, unpacked, with a `.env` file in its `standalone` folder (if there isn't one, run `cp .env.example .env`);
- a ClickHouse server that this machine can reach;
- an admin login for that ClickHouse, used once, in step 2;
- `clickhouse-client`, ClickHouse's command-line tool.

Run every command below in the `standalone` folder.

## Step 1: Add your ClickHouse address

Open `.env`, find this line and put your address after the `=`:

```bash
MODULE_OBSERVABILITY_CLICKHOUSE_URL=https://clickhouse.example.com:8443
```

Edit the line that's already there. Adding a new one at the end of the file doesn't work.

- **Which port?** ClickHouse's HTTP one: usually `8443` for `https`, or `8123` for `http`. Use `http` only on a private network: passwords and traces aren't encrypted.
- **Is ClickHouse on this same machine?** Use the machine's network address, such as `http://192.168.1.20:8123`. `localhost` doesn't work here.

## Step 2: Create the ClickHouse logins

You do this once. It gives Agent Manager its own ClickHouse logins, so it never needs your admin password.

**Make the SQL file:**

```bash
docker compose run --rm observability-init sql > observability-setup.sql
```

It may show a few warnings. That's normal.

**Run it on your ClickHouse:**

```bash
clickhouse-client --host clickhouse.example.com --secure --user <admin> --ask-password --multiquery < observability-setup.sql
```

After `--host`, put your ClickHouse's host name, without `https://` or the port. After `--user`, put your admin login. It asks for that login's password, which isn't saved anywhere.

- **Does your address start with `http://`?** Leave out `--secure`.
- **Can't connect?** This command uses a different port from step 1: usually `9440`, or `9000` without `--secure`. If yours is another one, add `--port`.
- **Does someone else manage your ClickHouse?** Send them `observability-setup.sql` to run. It has no passwords in it, only their hashes.
- **Is your ClickHouse outside your private network, such as a cloud service?** The logins work only from private network addresses, so [change the allowed addresses](observability.md#real-installs) in the file before you run it.
- **On Windows?** Use Command Prompt or WSL for this step, not PowerShell.

## Step 3: Start it

```bash
docker compose up -d --wait
```

Use this same command every time you start Agent Manager.

Then sign out of the console and sign in again, so you can see traces.

**Is Agent Manager on another machine, such as a VM?** Traces won't load in your browser until you [let other machines connect](#let-other-machines-connect).

## Check that it works

1. Run this. The status should be `ok` (until the first trace, it also says no spans have arrived):

   ```bash
   docker compose exec amp-api amp module health observability
   ```

2. In the console, open an agent, click **View API key** and follow the steps to send a trace.
3. Open the agent's **Traces** page. The trace is there.

## Let other machines connect

At first, only agents and browsers on the same machine can connect. To open it to others:

1. Put an HTTPS proxy with rate limiting in front of these two addresses:

   | Address on this machine | Used for | Example public address |
   |---|---|---|
   | `http://127.0.0.1:4318` | Agents send traces | `https://otel.example.com` |
   | `http://127.0.0.1:9098` | The console reads traces | `https://traces.example.com` |

2. In `.env`, find these three lines, remove the `#` in front, and put in your public addresses. The last one is the console's:

   ```bash
   MODULE_OBSERVABILITY_OTLP_ENDPOINT=https://otel.example.com
   MODULE_OBSERVABILITY_QUERY_URL=https://traces.example.com
   MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS=https://agent-manager.example.com
   ```

3. Apply them. This restarts Agent Manager briefly:

   ```bash
   docker compose up -d --wait
   docker compose restart observability-query
   ```

For production, also [set up a real certificate](observability.md#tls-to-amp-apis-internal-port).

## Turn it off

1. Remove the observability containers:

   ```bash
   docker compose rm -sf otel-collector observability-query key-refresher observability-init observability-migrate observability-credential
   ```

2. In `.env`, delete the address after `MODULE_OBSERVABILITY_CLICKHOUSE_URL=`, and keep the line.

Agents can't send traces now, and the console's **Traces** page can't load any. To hide that page too, run `docker compose exec amp-api amp module disable observability`.

Traces already saved stay in ClickHouse until they're 30 days old.

**To turn it on again,** put the address back and repeat [step 3](#step-3-start-it). If you hid the page, also run `docker compose exec amp-api amp module enable observability`.

## If something goes wrong

| What you see | What to do |
|---|---|
| `.env` doesn't have the line in step 1 | It came from an older version. Rename it to keep a copy, run `cp .env.example .env`, and make your own changes again in the new file. |
| Step 2 says `no trace store configured` | The address is missing from `.env`. Go back to step 1. |
| Step 3 runs, but nothing new starts | The address is on a new line at the end of `.env`. Move it to the line that was already there. |
| Step 3 says `observability-migrate` didn't complete | ClickHouse can't be reached or refused the login. Check the address, and that step 2's SQL ran. `docker compose logs observability-migrate` shows the reason. |
| Step 3 says `observability-credential` didn't complete | Run `docker compose logs observability-credential` to see why. If it says `not active`, observability is switched off: run `docker compose exec amp-api amp module install observability` and repeat step 3. If `amp.yaml` has a `modules:` list, add `observability` to it and run `docker compose restart amp-api` instead of that command. If it can't reach your PostgreSQL database, [give it the database password too](../../deployments/standalone/db/postgres/README.md). |
| The console has no Traces page | Sign out and sign in again. |
| An agent gets error 401 | Its key is wrong or expired. Make a new one: open the agent in the console and click **View API key**. |
| Traces stop loading after Agent Manager's database was reset or restored | Run `docker compose up -d --wait`, then `docker compose restart observability-query`. |

## Good to know

- **Traces are kept for 30 days.** To change that, set `MODULE_OBSERVABILITY_CLICKHOUSE_TTL_DAYS` in `.env` and repeat step 3.
- **Passwords never go in `.env`.** Agent Manager makes its own and keeps them in Docker volumes.
- **Repeat steps 2 and 3** if you delete the Docker volumes (`docker compose down -v`).
- **To move to another ClickHouse,** change the address, repeat steps 2 and 3, then run `docker compose restart otel-collector observability-query`.

More detail: [Traces](observability.md).
