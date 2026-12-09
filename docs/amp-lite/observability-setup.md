# Set up observability

Observability saves your agents' traces in your own ClickHouse database and shows them in the Agent Manager console.

You can run it in two places:

- [On Agent Manager's machine](#on-agent-managers-machine): three lines in `.env`.
- [On another machine](#on-another-machine): three commands that the console gives you.

## Before you start

You need:

- **a ClickHouse server** that the machine can reach, and an admin login for it. Only the first start needs the admin login, to create observability's own four logins. Agent Manager never sees it. If you'd rather not share one, [create the logins yourself](#create-the-clickhouse-logins-yourself). No ClickHouse yet? [Start one to try things out](#start-a-clickhouse-to-try-things-out).
- **to be an admin**, if you use the console: an Agent Manager Admin in the first organization. There's one observability for every organization, so the admins of the others can't change it. If people sign in with your own identity provider, name that first organization in [`platform.admin_ou_id`](configuration.md#identity-provider).

## On Agent Manager's machine

Do this when you first install Agent Manager, or later. A running Agent Manager keeps running.

1. In the `standalone` folder, fill in these lines in `.env`. If there's no `.env`, run `cp .env.example .env` first.

   ```bash
   MODULE_OBSERVABILITY_CLICKHOUSE_URL=https://clickhouse.example.com:8443
   MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=admin
   MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD='your password'
   ```

   Then let only yourself read the file: `chmod 600 .env`.

2. Start it:

   ```bash
   docker compose up -d
   ```

3. In the console, open **Observability**, under **Infrastructure**. It says **Connected**.

About the three lines:

- **The address** is ClickHouse's HTTP one: usually port `8443` for `https`, or `8123` for `http`. Use `http` only on a private network, because it doesn't encrypt passwords and traces.
- **If ClickHouse is on this same machine,** use the machine's network address, such as `http://192.168.1.20:8123`. `localhost` doesn't work here.
- **The password** goes between single quotes. If it has a `'` in it, write `\'`.

## On another machine

You need Docker on that machine, and:

- **a way to reach Agent Manager**: its address, usually port `9000`, and its internal port, `9243`;
- **an https address for observability**, such as `https://observability.example.com`, called the Public URL. Agents send traces to it, and browsers read traces from it. Your https proxy, which should also limit how often it can be called, sends:

  | Path | To, on that machine |
  |---|---|
  | `/v1/traces` | `http://127.0.0.1:4318` |
  | Everything else | `http://127.0.0.1:9098` |

Then:

1. In the console, open **Observability**, under **Infrastructure**, and click **Set up observability**.
2. Type the Public URL and click **Continue**.
3. Open the **Another machine** tab and copy its commands, **Download**, **Configure** and **Start**, to that machine. Before you start it, fill in the three ClickHouse lines in `.env`, [as above](#on-agent-managers-machine).

The page then changes to **Connected**.

Agent Manager's own certificate is self-signed, so `.env` says not to check it. That trusts whoever answers at Agent Manager's address. On a network you don't trust, [give Agent Manager a real certificate](observability.md#tls-to-amp-apis-internal-port), use `https` in both `AGENT_MANAGER` lines, and set `MODULE_OBSERVABILITY_QUERY_CORE_INSECURE_SKIP_VERIFY` to `false`.

Copy the Configure command before you leave the page. It holds the credential, a secret that isn't shown again. If you lose it, do these steps again or, once observability has connected, click [Reconfigure](#get-a-new-credential).

## After the first start

- **Delete the admin login** from `.env`, if you like: the `ADMIN_USER` and `ADMIN_PASSWORD` lines. Keep the address, and run `docker compose up -d` again.
- **See a trace.** Open an agent in the console, click **View API key** and follow the steps. The trace is on the agent's **Traces** page.

## Change it later

This is on the console's **Observability** page.

### Turn it off or on

Use the switch. While it's off, new spans are refused and nobody can read traces, but saved traces are kept. It takes up to 20 seconds.

### Let other machines connect

On Agent Manager's machine, only agents and browsers on that machine can reach observability at first. To open it to others:

1. Put an https proxy in front of it, as [on another machine](#on-another-machine).
2. Click **Edit** and type the proxy's address as the Public URL.
3. If people don't open the console at `http://localhost:9000`, add its address to `.env`, and run `docker compose up -d`:

   ```bash
   MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS=https://agent-manager.example.com
   ```

To use two addresses instead of one, set `MODULE_OBSERVABILITY_OTLP_ENDPOINT`, where agents send traces, and `MODULE_OBSERVABILITY_QUERY_URL`, where people read them, in Agent Manager's `.env`, and run `docker compose up -d`. The page then shows them, and you can't edit them there.

For production, also [set up a real certificate](observability.md#tls-to-amp-apis-internal-port).

### Get a new credential

Click **Reconfigure**. The old credential stops working at once.

- **On Agent Manager's machine**, observability gets the new one by itself.
- **On another machine**, run the commands on the page. The ClickHouse lines in `.env` stay as they are. Until you run them, spans and traces carry on, but the page says **Not connected** and the switch has no effect.

### Move it to another ClickHouse

Change the address in `.env`, put an admin login back, and run `docker compose up -d`. Traces in the old ClickHouse stay there.

### Move it to another machine

1. [Remove it](#remove-it) from the machine it's on now.
2. Run this on ClickHouse, as an admin, because the new machine makes its own logins:

   ```sql
   DROP USER amp_migrator, amp_writer, amp_reader, amp_cleaner;
   ```

3. Click **Edit** and type the new machine's Public URL.
4. Click **Reconfigure** and **Show all the setup steps**, and run them on the new machine.
5. Turn it on again.

### Remove it

First [turn it off](#turn-it-off-or-on), so that the Traces pages say so instead of failing. Then, in `.env`, delete the address after `MODULE_OBSERVABILITY_CLICKHOUSE_URL=`, and run `docker compose up -d --remove-orphans`. On another machine, run `docker compose down -v` in the `amp-observability` folder instead.

Saved traces stay in ClickHouse until they're 30 days old.

## Start a ClickHouse to try things out

If you have no ClickHouse, this command starts one with Docker. Put a password of your own in it. It's only for trying things out: anyone on the network can reach it, without https, and nothing is backed up.

```bash
docker run -d --name amp-clickhouse --restart unless-stopped -p 8123:8123 \
  -v amp-clickhouse:/var/lib/clickhouse \
  -e CLICKHOUSE_USER=admin -e CLICKHOUSE_PASSWORD='your password' \
  -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
  clickhouse/clickhouse-server:25.8.33.6
```

Then fill in `.env` like this, with the machine's network address instead of `192.168.1.20`:

```bash
MODULE_OBSERVABILITY_CLICKHOUSE_URL=http://192.168.1.20:8123
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_USER=admin
MODULE_OBSERVABILITY_CLICKHOUSE_ADMIN_PASSWORD='your password'
```

## Create the ClickHouse logins yourself

Do this instead of putting an admin login in `.env`. Don't do it on a ClickHouse that another Agent Manager uses: it replaces that one's logins.

1. Put only the address in `.env`.
2. Make the SQL file. It holds hashes of the logins' passwords, not the passwords.

   ```bash
   docker compose run --rm observability-init sql > observability-setup.sql
   ```

   On Windows, use Command Prompt or WSL, not PowerShell.

3. Run it on your ClickHouse, as an admin. For plain `http`, remove `--secure`. If ClickHouse is outside your private network, such as a cloud service, first [change the addresses the logins work from](observability.md#clickhouses-logins).

   ```bash
   clickhouse-client --host clickhouse.example.com --secure --user <admin> --ask-password --multiquery < observability-setup.sql
   ```

4. Start it: `docker compose up -d`.

## If something goes wrong

| What you see | What to do |
|---|---|
| `docker compose up -d` says `observability-migrate` didn't complete | Run `docker compose logs observability-migrate`. It says what's wrong with ClickHouse and what to do. Then run `docker compose up -d` again. Agent Manager itself works meanwhile. |
| `docker compose up -d` says `observability-init` didn't complete | A setting in `.env` is wrong. `docker compose logs observability-init` says which. Correct it, and run `docker compose up -d` again. Agent Manager itself works meanwhile. |
| The page says **Not connected** | `docker compose logs amp-observer` says why. On another machine, check that it can reach Agent Manager. |
| The page says your browser can't reach observability | Check the Public URL, your https proxy, and `MODULE_OBSERVABILITY_QUERY_ALLOWED_ORIGINS` in observability's `.env`. |
| Agent Manager's database was reset | On Agent Manager's machine, observability connects again by itself. On another machine, click **Set up observability**, run the commands, and put the ClickHouse address back in `.env`. |
| The console has no **Observability** page | Sign out and in again. If `amp.yaml` has a `modules:` list, it must name `observability`. |
| An agent gets error 401 | Its key is wrong or expired, or observability is off. |

## Good to know

- **Traces are kept for 30 days.** To change that, set `MODULE_OBSERVABILITY_CLICKHOUSE_TTL_DAYS` in `.env` and run `docker compose up -d`.
- **If Agent Manager goes down,** spans are still saved and `amctl` still reads traces.
- **If ClickHouse goes down,** spans wait on disk, up to 1 GB of them and for up to a day, and are saved when it's back.
- **`docker compose down -v` deletes the passwords of observability's ClickHouse logins.** The next start then says which logins to drop from ClickHouse.

More detail: [Traces](observability.md).
