# Siloscope

A monitoring and statistics dashboard for **Silo** and **Plex** in one place: live streams, server health, full playback history and Tautulli-style stats per user, with Silo and Plex accounts linked to the same person. Access is behind your Silo administrator sign-in, two-step included. Built mobile-first, it runs comfortably on a phone.

> Siloscope started as a fork of [safetyp1/siloscope](https://github.com/safetyp1/siloscope) and has since grown a history database, a stats section, account linking, Silo sign-in and themes. Thanks to the original author for the foundation.

<p>
  <img src="docs/images/playing.png" alt="Now Playing with Silo and Plex streams side by side" width="230">
  <img src="docs/images/stats.png" alt="Stats overview with totals and plays over time" width="230">
  <img src="docs/images/user.png" alt="A person's stats page with their Silo and Plex accounts" width="230">
</p>

## Features

| | |
| --- | --- |
| **Now Playing** | Silo and Plex streams together: poster, user, client, quality, direct play or transcode (including hardware), bitrate and progress. Terminate one or several streams. |
| **History** | Every play from both servers, kept indefinitely in SQLite: measured watch and pause time, progress, client, platform, quality, LAN/WAN and IP. Imports Silo's full history and Plex's watch history on first start. |
| **Stats** | Plays and watch time over time, concurrent streams and the peak, plays by weekday and hour, stream quality, top platforms, most watched and most popular movies and shows, most active users, for a week, month, year or all time. |
| **Users** | Everyone who watches, on either server, with a page per person: their accounts, charts, top titles, devices and IP addresses. |
| **Linked accounts** | Silo and Plex accounts of the same person are matched automatically (by Plex sign-in or email) and can be linked, unlinked or renamed by hand, so one person is one row in the stats. |
| **Server health** | CPU, memory, bandwidth and top processes on the Silo host; disk free space with the size of each Silo library; Silo remote stream nodes. |
| **Themes** | Rose, Midnight, Light, High contrast, Console, Matrix and Synthwave, any accent colour, and per-device layout: reorder or hide tabs and panels. |
| **Sign-in** | Sign in with your Silo administrator account, including Silo's two-step sign-in. Other Silo accounts are refused, and sessions end if an account loses admin. |
| **Optional extras** | Push alerts, InfiniDysk throughput, Sonarr/Radarr file replacement and Silo transcoder settings. |

## Screenshots

All screenshots use a demo server with made-up users and titles.

| System | Bandwidth and memory | Now Playing |
| --- | --- | --- |
| <img src="docs/images/system.png" alt="System tab: disk usage with per-library sizes and CPU" width="250"> | <img src="docs/images/system-network.png" alt="Bandwidth and memory charts" width="250"> | <img src="docs/images/playing.png" alt="Now Playing" width="250"> |

| History | Stats | Charts |
| --- | --- | --- |
| <img src="docs/images/history.png" alt="Playback history across Silo and Plex" width="250"> | <img src="docs/images/stats.png" alt="Stats overview" width="250"> | <img src="docs/images/stats-charts.png" alt="Concurrent streams, plays by weekday and peak hours" width="250"> |

| Top titles | Users | A person |
| --- | --- | --- |
| <img src="docs/images/stats-top.png" alt="Most watched and most popular shows, most active users" width="250"> | <img src="docs/images/users.png" alt="Users list with plays and watch time" width="250"> | <img src="docs/images/user.png" alt="Person page with linked Silo and Plex accounts" width="250"> |

| Stream nodes | Appearance | Sign-in |
| --- | --- | --- |
| <img src="docs/images/nodes.png" alt="Silo remote stream nodes" width="250"> | <img src="docs/images/appearance.png" alt="Appearance settings with theme choices" width="250"> | <img src="docs/images/login.png" alt="Sign-in page asking for a Silo administrator's username and password" width="250"> |

**Themes**

<img src="docs/images/themes.png" alt="The Stats tab in each theme: Rose, Midnight, Light, High contrast, Console, Matrix and Synthwave">

## Compatible with

| Silo | Plex |
| --- | --- |
| <a href="https://github.com/Silo-Server/silo-server"><img src="docs/images/silo-logo.png" alt="Silo logo" width="64" height="64"></a> | <a href="https://www.plex.tv/"><img src="docs/images/plex-logo.svg" alt="Plex logo" width="64" height="64"></a> |
| Required: health, playback, history, nodes and transcoder settings | Optional: playback, history and stats |

Logos identify compatible services; no affiliation or endorsement is implied. See [logo sources](docs/images/LOGOS.md).

## Requirements

- Silo with the **v2 administrator API**. Older v1-only servers are not supported.
- A Silo API key with **Full access**, owned by an enabled administrator.
- Optional, recommended: a second Silo key with only the **`admin:monitor:read`** scope, for live session events (see [Silo API keys](#silo-api-keys)).
- Optional: a Plex server-owner token, and outbound HTTPS to plex.tv for account linking.
- Docker on AMD64 or ARM64, or any Linux machine for the release binary.

**Sign-in uses your Silo administrator account** (see [Sign-in](#sign-in)). Anyone signed in can stop streams, change Silo settings, restart Silo, and delete media files when replacements are enabled. Serve it over HTTPS if it is reachable from outside your network.

## Install

### Docker, next to Silo (recommended)

Run Siloscope on the machine that runs Silo. It can then reach Silo over Silo's own Docker network, and its CPU, process and bandwidth panels measure the Silo host itself.

1. Clone the repository on the Silo host and create the environment file:

   ```sh
   git clone https://github.com/neilmc78/siloscope /opt/siloscope && cd /opt/siloscope
   cp .env.example .env && chmod 600 .env
   ```

2. Find Silo's container, its network and the host's network interface:

   ```sh
   docker ps --format '{.Names}  {.Networks}  {.Ports}'
   ip route show default
   ```

3. Edit `.env`:

   | Setting | Value |
   | --- | --- |
   | `SILO_URL` | Silo's container name and **internal** port, for example `http://silo-silo-1:8080` |
   | `SILO_API_KEY` / `SILO_MONITOR_API_KEY` | Your two Silo keys |
   | `PLEX_URL` / `PLEX_TOKEN` | For example `http://192.168.1.50:32400` and your server-owner token |
   | `HOST_NETWORK_INTERFACE` | The name after `dev`, for example `eth0` |
   | `MONITOR_BIND` / `MONITOR_PORT` | `0.0.0.0` (or the host's LAN or Tailscale IP) and a free port, to open it from other devices |

4. Attach Siloscope to Silo's network: create `compose.override.yaml` with the network name from step 2:

   ```yaml
   services:
     silo-monitor:
       networks: [silo]
   networks:
     silo:
       external: true
       name: silo_default
   ```

5. Start it with host bandwidth and process monitoring:

   ```sh
   docker compose -f compose.yaml -f compose.override.yaml -f compose.host-network.yaml -f compose.host-processes.yaml up -d
   docker compose logs --tail 50
   ```

Rerun the same `up -d` after editing `.env`; a restart alone does not reload it. To update, `pull`, then `up -d` with the same files. If a pull is refused, make the `silo-monitor` package public on GitHub or `docker login ghcr.io`.

### Portainer

Set `SILO_URL`, `SILO_API_KEY`, and `HOST_NETWORK_INTERFACE` in your stack's environment variables. Add optional integrations as needed.

<details>
<summary>Complete Portainer stack</summary>

```yaml
services:
   silo-monitor:
      image: ghcr.io/neilmc78/silo-monitor:latest
      pull_policy: always
      restart: unless-stopped
      environment:
         SILO_URL: ${SILO_URL:?Set SILO_URL}
         SILO_API_KEY: ${SILO_API_KEY:?Set SILO_API_KEY}
         SILO_MONITOR_API_KEY: ${SILO_MONITOR_API_KEY:-}
         AUTH_MODE: ${AUTH_MODE:-silo}
         PLEX_URL: ${PLEX_URL:-}
         PLEX_TOKEN: ${PLEX_TOKEN:-}
         IFD_URL: ${IFD_URL:-}
         IFD_API_KEY: ${IFD_API_KEY:-}
         SONARR_URL: ${SONARR_URL:-}
         SONARR_API_KEY: ${SONARR_API_KEY:-}
         RADARR_URL: ${RADARR_URL:-}
         RADARR_API_KEY: ${RADARR_API_KEY:-}
         ARR_REPLACEMENTS_ENABLED: ${ARR_REPLACEMENTS_ENABLED:-false}
         REPLACEMENT_DATA_DIR: /data/replacements
         PUSH_CONTACT: ${PUSH_CONTACT:-}
         PUSH_DATA_DIR: /data/push
         DISCORD_WEBHOOK_URL: ${DISCORD_WEBHOOK_URL:-}
         DISCORD_MENTION_ROLE_ID: ${DISCORD_MENTION_ROLE_ID:-}
         DISCORD_STATUS_INTERVAL: ${DISCORD_STATUS_INTERVAL:-60}
         DISCORD_DATA_DIR: /data/discord
         ACTIVITY_DATA_DIR: /data/activity
         HOST_PROC_DIR: /host/proc
         HOST_NETWORK_STATS_DIR: /host/network
         LISTEN_ADDR: :8080
         GOMAXPROCS: "1"
         GOMEMLIMIT: 32MiB
      volumes:
         - notification-data:/data
         - /proc:/host/proc:ro
         - /sys/class/net/${HOST_NETWORK_INTERFACE:?Set HOST_NETWORK_INTERFACE}/statistics:/host/network:ro
      ports:
         - "${MONITOR_BIND:-127.0.0.1}:${MONITOR_PORT:-8091}:8080"
      read_only: true
      tmpfs:
         - /tmp:size=1m,mode=1777
      cap_drop:
         - ALL
      security_opt:
         - no-new-privileges:true
      pids_limit: 32
      mem_limit: 48m
      cpus: 0.10

volumes:
   notification-data:
```

</details>

Deploy the stack. Apply later configuration changes with **Update the stack**.

#### Preserve existing data

Keep `/data` writable and persistent to retain history, notifications, and replacement records. Back it up securely. **Do not delete the volume or run `docker compose down -v` during updates.**

When moving or renaming a stack, reuse its existing volume. For example:

```yaml
volumes:
   notification-data:
      external: true
      name: silo-performance_notification-data
```

Replace the example name with your actual volume name and keep the service mount as `notification-data:/data`.

### Without Docker

Each version tag (`v*`) publishes static Linux binaries for AMD64 and ARM64 on the Releases page, with a systemd unit and an example configuration. Any Linux machine or container that can reach Silo works, including a small LXC container.

```sh
VERSION=v0.1.0   # a tag from the Releases page
ARCH=amd64       # or arm64
BASE=https://github.com/neilmc78/siloscope/releases/download/$VERSION

useradd --system --no-create-home --shell /usr/sbin/nologin siloscope
wget -O /usr/local/bin/siloscope "$BASE/siloscope-linux-$ARCH" && chmod 755 /usr/local/bin/siloscope
wget -O /etc/systemd/system/siloscope.service "$BASE/siloscope.service"
install -d -m 700 /etc/siloscope
wget -O /etc/siloscope/siloscope.env "$BASE/siloscope.env.example" && chmod 600 /etc/siloscope/siloscope.env
```

Edit `/etc/siloscope/siloscope.env`, then `systemctl daemon-reload && systemctl enable --now siloscope`. Data is kept in `/var/lib/siloscope`. On a different machine from Silo, CPU, memory, disk and bandwidth come from Silo's own statistics and the top-processes panel is unavailable.

## Sign-in

| Password | Two-step sign-in |
| --- | --- |
| <img src="docs/images/login.png" alt="Sign-in page with username and password" width="250"> | <img src="docs/images/login-2fa.png" alt="Two-step sign-in asking for an authenticator code, with a recovery-code option" width="250"> |

Siloscope asks you to sign in with a **Silo administrator** account. It sends the username and password to Silo's own sign-in, and for accounts with two-step sign-in, the authenticator or recovery code as well. Any account that isn't an administrator is refused. Siloscope then signs straight back out of Silo, keeps no password and no Silo session, and gives the browser its own session cookie for 30 days.

- Every 15 minutes Siloscope checks with Silo that each signed-in account still exists, is enabled and is still an administrator, and signs out any that isn't.
- Sign-in attempts are limited per name (5 wrong passwords in 15 minutes) and per address (20 in 10 minutes). Silo locks a name for 15 minutes after 10 failures, and that lock refuses even the right password everywhere, so Siloscope stops first: wrong passwords sent through Siloscope can't lock an account out of Silo. A correct password clears the count, as in Silo. [Open from Silo](#open-siloscope-from-silo) still works while a name is locked here.
- Behind a reverse proxy (nginx, Tailscale serve or Funnel), Siloscope reads the visitor's address from `X-Forwarded-For`, but only from proxies listed in `TRUSTED_PROXIES`. The default covers a proxy on the same machine: `127.0.0.0/8,::1/128` for the binary, plus Docker's private range `172.16.0.0/12` in `compose.yaml`, because a proxy on the host reaches the container from Docker's gateway address. Set `TRUSTED_PROXIES` yourself if your proxy runs on another machine. Siloscope passes the visitor's address on to Silo, so Silo's own per-address limits apply to the visitor rather than to Siloscope.
- Requests that change anything are refused when they come from another website.
- **Settings** shows who is signed in, with a **Sign out** button.
- Plex sign-in and passkeys aren't supported here: sign in with the account's Silo password. An account that uses passkeys can add an authenticator app in Silo.

**Two-step sign-in and break-glass accounts.** Two-step sign-in applies to any administrator that signs in with a Silo password and isn't break-glass. Silo never asks a break-glass account for a second step, so it stays a password-only way back in, and the server Owner is break-glass by default. To protect Siloscope with two-step sign-in, keep the Owner as the emergency account and sign in to Siloscope with a second administrator that has a password and an authenticator app; only the Owner can make an account an administrator. An administrator that signs in to Silo with Plex has no Silo password and can't sign in to Siloscope.

If an authenticating reverse proxy already guards Siloscope, set `AUTH_MODE=none` to turn sign-in off.

## Open Siloscope from Silo

| Admin sidebar | Plugin settings in Silo | Siloscope Settings |
| --- | --- | --- |
| <img src="docs/images/silo-plugin-sidebar.png" alt="Silo admin sidebar with Siloscope under Plugin Apps" width="200"> | <img src="docs/images/silo-plugin-settings.png" alt="Siloscope plugin settings in Silo with the Siloscope URL and Launch secret fields" width="330"> | <img src="docs/images/silo-launch-card.png" alt="Open from Silo card in Siloscope Settings with the launch secret, Show and Copy" width="330"> |

A small Silo plugin adds **Siloscope** under **Plugin Apps** in Silo's admin sidebar, and can sign you in to Siloscope with one click. It doesn't change Silo itself.

1. From the [latest release](https://github.com/neilmc78/siloscope/releases/latest), download `siloscope-silo-plugin-linux-amd64` (or `-arm64`) to match the machine Silo runs on.
2. In Silo, go to **Admin → Integrations → Plugins**, upload the file, and open **Siloscope**.
3. Enter the address you use to open Siloscope in a browser, for example `https://silo.example.ts.net:8443`.
4. For one-click sign-in, open **Settings → Open from Silo** in Siloscope, press **Copy**, paste the secret into **Launch secret** in Silo, and press **Save**.

**Which address.** Your browser opens it, not Silo, so `127.0.0.1` or `localhost` only works in a browser on the Silo machine itself. Use an address every device you use can reach: your Tailscale name with Siloscope's port works at home and away. When you open Silo over `https`, give Siloscope an `https` address too, or the browser warns before sending the sign-in.

**How the one-click sign-in works.** Silo tells the plugin who opened the link. Silo strips any such header a browser sends, and sets the administrator role only for an acting admin. The plugin signs a one-minute, single-use token with the shared secret, and your browser posts it to Siloscope. Siloscope checks the signature, the expiry and that the token hasn't been used, then asks Silo with its API key that the account is still an enabled administrator before opening a session. No password is involved. The secret is kept in Siloscope's database, or set it with `SILO_LAUNCH_SECRET`. **Make a new secret** stops the old one working at once. If the secrets don't match, Siloscope shows its sign-in page and says so.

The plugin's version in Silo matches the Siloscope release it came from. Upload a new one only when the release notes say the plugin changed.

Only Silo administrators see the link. It opens in the same tab, so Back returns to Silo. Silo marks the plugin **Unverified** because it comes from an upload rather than a plugin catalog. **Check Connection** says it isn't supported: Silo only runs connection checks for metadata and marker plugins (see [docs/upstream/silo-notes.md](docs/upstream/silo-notes.md)). The plugin's source is in [`silo-plugin/`](silo-plugin/).

## Silo API keys

Siloscope uses two keys:

| Key | Access | Used for |
| --- | --- | --- |
| `SILO_API_KEY` | **Full access** | Everything that reads or changes Silo: health, sessions, history, users, libraries, transcoder settings, restarts and stopping streams |
| `SILO_MONITOR_API_KEY` | **Selected scopes → `admin:monitor:read`** only | The live session events socket, which Silo only opens for this scope |

Create both under **Admin → API Keys → Create Key** in Silo. Builds without the scope choice on that page can create the monitoring key with the full key instead:

```sh
curl -sS -X POST "$SILO_URL/api/v2/admin/api-keys" \
  -H "Authorization: Bearer $SILO_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"label":"Siloscope monitor","scopes":["admin:monitor:read"]}'
```

Without the monitoring key, live Silo plays are picked up by a 15-second poll instead.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `SILO_URL` | required | Silo base URL reachable by the monitor container |
| `SILO_API_KEY` | required | Silo admin API key |
| `SILO_MONITOR_API_KEY` | unset | Optional second Silo admin key with only the `admin:monitor:read` scope. Enables live session events for history; without it Siloscope polls Silo's session list every 15 seconds |
| `PLEX_URL` | unset | Optional Plex Media Server base URL, usually `http://plex:32400` |
| `PLEX_TOKEN` | unset | Plex server-owner token; required with `PLEX_URL` ([find your token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/)) |
| `IFD_URL` | unset | Optional InfiniDysk 2.x base URL, for example `http://infinidysk:3000` on a shared private Docker network |
| `IFD_API_KEY` | unset | InfiniDysk 2.x **Admin API** key (`auth.api_key`), not its SABnzbd API key; required with `IFD_URL`, kept server-side |
| `SONARR_URL` / `SONARR_API_KEY` | unset | TV library integration; configure together, usually `http://sonarr:8989` |
| `RADARR_URL` / `RADARR_API_KEY` | unset | Movie library integration; configure together, usually `http://radarr:7878` |
| `ARR_REPLACEMENTS_ENABLED` | `false` | Explicit opt-in to destructive Library actions; requires administrator-only proxy access |
| `REPLACEMENT_DATA_DIR` | `/data/replacements` in Docker/Compose | Persistent replacement records; required when replacements are enabled |
| `AUTH_MODE` | `silo` | `silo` requires signing in with a Silo administrator account; `none` turns sign-in off for use behind an authenticating proxy |
| `LISTEN_ADDR` | `:8080` | Address used by the Go server |
| `MONITOR_BIND` | `127.0.0.1` | Host address published by Compose |
| `MONITOR_PORT` | `8091` | Host port published by Compose |
| `HOST_NETWORK_INTERFACE` | `eth0` | Host NIC used by the optional bandwidth override |
| `HOST_NETWORK_STATS_DIR` | unset | Host network statistics path; supplied by the network override |
| `HOST_PROC_DIR` | unset | Host process statistics path; supplied by the process override |
| `PUSH_CONTACT` | unset | Enables Web Push when set to a real `mailto:` address or HTTPS contact URL |
| `PUSH_DATA_DIR` | `/data/push` in Compose | Persistent notification data; required when push is enabled |
| `DISCORD_WEBHOOK_URL` | unset | Discord channel webhook; enables Discord alerts and the status card |
| `DISCORD_MENTION_ROLE_ID` | unset | Role pinged on outage and recovery alerts only |
| `DISCORD_STATUS_INTERVAL` | `60` | Seconds between status card updates, 30 to 600 |
| `DISCORD_DATA_DIR` | `/data/discord` in Compose | Status card state; falls back to `PUSH_DATA_DIR`, then `ACTIVITY_DATA_DIR` |
| `ACTIVITY_DATA_DIR` | `/data/activity` in Docker/Compose | Playback history database (`siloscope.db`); set explicitly for standalone binaries |

The image is published for AMD64 and ARM64 at `ghcr.io/neilmc78/silo-monitor`. Every merge to `main` is released automatically as the next patch version, with release binaries and the Silo plugin attached; its release notes say whether the plugin changed. A pull request titled with `[minor]` or `[major]` bumps that part of the version instead. Changes to docs, tests or workflows alone make no release.

| Image tag | What it is |
| --- | --- |
| `latest` | The newest release |
| `0.3`, `0.3.2`, … | A release line (patch updates only) or one exact release |

## How it works

### Playback history

History is stored in SQLite at `ACTIVITY_DATA_DIR/siloscope.db` and kept indefinitely. Back up the data volume to keep it.

| Source | How plays are recorded |
| --- | --- |
| Silo | Silo's own finalized playback log is the authority for ended plays, with measured watch and pause time, client, device, IP and stream decisions. On first start Siloscope imports all of it. Live plays follow Silo's session events (with `SILO_MONITOR_API_KEY`) or a 15-second poll. |
| Plex | Siloscope listens on Plex's notification websocket. Each play records the source file (codec, resolution, HDR, bitrate) and the stream (decisions, hardware transcoding, subtitle burn-in, bandwidth, LAN/WAN). Watch and pause time are measured from Plex's position updates; seeks are not counted. A play counts as watched at 85%. On first start, Plex's own watch history is imported for earlier views; Plex keeps only finished views, so those rows have no duration or stream details. |

Silo posters are cached in the data directory the first time they are seen, so history keeps its artwork after Silo's signed image links expire.

### Stats

Stats cover a week, month, year or all time, for Silo, Plex or both. A resumed play counts once, and unfinished attempts under 30 seconds are ignored, as in Tautulli. A show watched on both servers is one title. Concurrent streams are worked out from play start and end times, so imported history counts too. Weekday and hour use the viewing device's time zone.

### Linked accounts

Every Silo and Plex account belongs to a person. Siloscope links a Silo account and a Plex account to the same person automatically when either:

1. the Silo account was signed in through the [Plex sign-in plugin](https://github.com/neilmc78/silo-plugin-auth-plex) and carries the same plex.tv account ID, or
2. both accounts have the same email address, ignoring case, unless they carry different plex.tv IDs.

Plex account names come from the Plex server; plex.tv supplies the IDs and emails, so allow outbound HTTPS to plex.tv. Silo doesn't verify the emails people enter, so check new matches on the Users page.

To fix a match by hand, open a person in **Stats → Users**. **Link another account** moves any other account to this person, **Unlink** splits an account off into its own person, and **Rename** changes the name shown. Automatic matching never undoes a manual change. The same actions are available through `POST /api/people` (`{"action":"link","account_ids":[1,2]}`, `{"action":"unlink","account_id":1}`, `{"action":"rename","person_id":1,"display_name":"Sam"}`), and `GET /api/people` lists people and their accounts.

### Disk usage and library sizes

Silo reports disk usage per mount. Library folders on one shared mount, such as a NAS share, are shown once and named after their Silo libraries. Each library's size and file count are totalled from Silo's catalog every six hours, without scanning the share.

### Stream nodes

The **Nodes** tab shows Silo's remote stream nodes: transcode workers that convert streams live on another machine, and proxies that relay streams to viewers. A single-server Silo has none; hide the tab under Settings → Navigation.

## Settings

- **Appearance:** theme, accent colour (presets or any colour) and animated effects: Console scanlines and cursor, Matrix code rain. Reduced-motion devices always get still versions.
- **Navigation:** reorder the bottom tabs or hide the ones you don't use. Settings always stays.
- **System, Playing, Nodes:** choose which panels and details appear, reorder System panels, and set chart height and time range.
- **Transcoder:** Silo's transcoding and 4K permissions, hardware acceleration, HDR tone mapping, buffering, throttling and playback routing.
- **Restart:** see pending restart requirements and restart Silo after confirmation.
- **Notifications:** push alerts; see below.

Display settings are saved per device.

## Optional integrations

### Push notifications

Choose the alerts you want under **Settings > Notifications**:

| Alert | Scenario |
| --- | --- |
| CPU | Sustained high usage and recovery, with configurable thresholds and cooldown |
| Disk | Usage exceeds your selected threshold |
| Playback | A new Silo or Plex session starts |
| Transcoding | A new session is transcoding at its one-time check around one minute after discovery; includes audio-only transcoding |
| Service | Silo, Plex, or an enabled node is unavailable for 2 minutes, and when it recovers. Shorter outages, such as a scheduled restart, raise no alert |

Set `PUSH_CONTACT`, open Siloscope over HTTPS, and enable notifications on each device. On iOS 16.4 or later, first add Siloscope to the Home Screen and open it there. Titles and usernames are optional notification details.

Alerts can arrive with the dashboard closed. Delivery depends on connectivity and device permissions; Siloscope cannot alert while it is down.

### Discord

Siloscope can send the same alerts to a Discord channel, and keep one status card there that it edits in place.

1. In Discord, open the channel's settings, then **Integrations → Webhooks**, create a webhook and copy its URL.
2. Set `DISCORD_WEBHOOK_URL` in `.env`. Optionally set `DISCORD_MENTION_ROLE_ID` to a role to ping on outages (the role's ID, digits only: turn on Developer Mode in Discord, then right-click the role and choose **Copy Role ID**), and `DISCORD_STATUS_INTERVAL`.
3. If you use your own `compose.yaml` rather than the one in this repository, add the four `DISCORD_*` lines from the [example](#portainer) to its `environment:` section. Docker passes a `.env` setting into the container only when `compose.yaml` lists it.
4. Rerun `docker compose up -d`.

The status card appears within a minute. It shows whether Silo (and Plex) are online and since when, the last outage and how long it lasted, host CPU, memory and network, disk use per library, how many streams are playing, up to five titles now playing, and the last title watched. A restart too short to raise an alert still shows as the last outage. The card opens with "As of" and the time it last updated, in each reader's time zone, so a card that has stopped updating is easy to spot. Discord keeps the time a message was first posted, so the post itself keeps its original time.

By default Discord gets outage and recovery, sustained CPU above 90% for 5 minutes, and full disk alerts. Change them, send a test, or repost the card under **Settings → Notifications → Discord**.

Only titles go to Discord: never usernames, profiles, IP addresses, devices, players or locations. Mentions in titles never ping anyone. The webhook URL is never logged or shown in Siloscope.

Siloscope runs next to Silo, so if the whole machine goes down, the card simply stops updating and no alert is sent. Watch for that with a monitor on another machine, such as Uptime Kuma.

### InfiniDysk

> InfiniDysk 2.x support is ported from [upstream Siloscope](https://github.com/safetyp1/siloscope) and hasn't been tested against a real InfiniDysk in this fork. Reports welcome.

**InfiniDysk 2.x only.** Its UI and API share port **3000**. Use the base address
reachable from the Siloscope container, without an `/api/v1` suffix.
In InfiniDysk's Settings, find **Admin API → API key** (`auth.api_key`) and set
that value as `IFD_API_KEY` in Siloscope. This is separate from the SABnzbd API key
used by Arr apps. The old `FRONTEND_BACKEND_API_KEY` setting from IFD 1.x is not
used. No extra backend port, WebSocket secret, or Prometheus setting is needed.

For Dockhand or Portainer, supply the key through each stack's environment configuration. Both containers must share a private Docker network. In the Siloscope service, use:

```yaml
environment:
   IFD_URL: http://infinidysk:3000
   IFD_API_KEY: ${IFD_API_KEY}
```

Replace `infinidysk` with your IFD service's network name if different. Keep
secrets out of Git and recreate Siloscope after changing its environment.
Leave both Siloscope IFD variables unset to disable the integration.

Siloscope polls the authenticated `/api/v1/live` endpoint every two seconds.
Fetched and served throughput use IFD's live `fetch_bps` and `read_bps` rates.
Connections in use sum each provider's `active` connections. Per-file fetching
speed and bytes sum the read's provider sources; cache hits and shared fetches
are not counted as new provider fetches. Provider names, client identities, and
full file paths are not sent to the dashboard. Idle values are zero; failed or
stale samples appear as `--` with gaps in the chart.

Under **Settings > System**, move the InfiniDysk panel up or down, toggle its individual elements, or change the shared graph height and time window. These preferences are saved per device. Existing saved panel orders are preserved, with InfiniDysk appended until repositioned.

### Library: find and replace media

**Library** searches titles already managed by Sonarr or Radarr; it does not add new titles. Search is available without enabling replacements.

| Search | Result |
| --- | --- |
| Movie or series title | Matching library items |
| `the simpsons s05e19` | The exact episode |
| `the simpsons s05` | Episodes from season five |

If multiple series match, choose one to continue.

Enable `ARR_REPLACEMENTS_ENABLED=true` to use **Replace**. Review the file and release, then confirm **Delete and search** to delete the file, blocklist its release, and search for a replacement. Recent operations show progress and offer **Retry search** when available.

An individually stored episode from a season pack can be replaced: only that episode's file is deleted, the whole pack release is blocklisted, and a replacement search is requested for that episode.

**Replacement can interrupt playback and does not guarantee a new or better file.** Files containing multiple episodes and files without identifiable download history must be handled directly in Arr. If an operation is uncertain, check Arr before retrying; do not clear replacement records to bypass the warning.

### Terminate playback

Select one or more Silo or Plex sessions in **Playing**, then choose **Terminate**. This acts immediately without a confirmation dialog.
