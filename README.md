<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo-light.svg" alt="Nebla" height="64">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/nebla-cloud/nebla/actions/workflows/ci.yml"><img src="https://github.com/nebla-cloud/nebla/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-15181D" alt="License: AGPL-3.0"></a>
  <a href="https://github.com/nebla-cloud/nebla/releases"><img src="https://img.shields.io/github/v/release/nebla-cloud/nebla?filter=v*&include_prereleases&color=15181D" alt="Latest release"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/nebla-cloud/nebla?color=15181D" alt="Go version"></a>
</p>

# Nebla

Nebla is an open-source cloud console for Proxmox VE. Users get projects, API tokens, SSH keys and servers with fixed
types, images and IP pools, with quotas and tenant isolation built in. Nebla drives Proxmox only through its API, runs as
one container next to Postgres and installs nothing on the host. The core is AGPL-3.0 with no limit on nodes. A web
panel ships in the binary, and the `nebla` CLI works from a terminal (see [Status](#status)). More at [nebla.dev](https://nebla.dev).

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/server-detail-dark.webp">
  <img src="docs/assets/screenshots/server-detail-light.webp" alt="The overview for web-1 shows live CPU, memory, network and disk graphs, IP addresses and recent activity.">
</picture>
</p>

## Quick start

1. Prepare Proxmox: create the role, user, API token and a cloud-init template as described in
   [docs/proxmox-setup.md](docs/proxmox-setup.md).
2. Configure and start the panel:

   ```sh
   cp deploy/.env.example deploy/.env
   # Fill in PANEL_BASE_URL, PANEL_SECRET_KEY (openssl rand -base64 48) and POSTGRES_PASSWORD.
   docker compose -f deploy/compose.yaml up -d
   curl -fs localhost:8080/v1/healthz
   ```

   This runs the published image `ghcr.io/nebla-cloud/nebla:0.4`. To upgrade to a later minor release, change the
   tag in `deploy/compose.yaml` (or set `NEBLA_IMAGE` in `deploy/.env`), then run
   `docker compose -f deploy/compose.yaml pull` and `up -d` again. To build from your checkout instead, run
   `NEBLA_IMAGE=nebla:dev docker compose -f deploy/compose.yaml up -d --build`.

3. Open the panel at your `PANEL_BASE_URL` (`http://localhost:8080` for a local run), create the first admin account,
   and follow Get Nebla ready. It walks you through connecting Proxmox, turning on OS images, adding server types and
   adding an IP pool. The API is described in [api/openapi.yaml](api/openapi.yaml).
4. To use the panel from a terminal, install the CLI with `brew install nebla-cloud/tap/nebla` or a binary from
   [GitHub Releases](https://github.com/nebla-cloud/nebla/releases). See the [CLI guide](docs/cli.md#install).

## Screenshots

<table>
<tr>
<td width="50%">

**Servers**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/server-list-dark.webp">
  <img src="docs/assets/screenshots/server-list-light.webp" alt="The server list: six servers with their image, type, address, location and a CPU sparkline.">
</picture>

</td>
<td width="50%">

**Create server**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/create-server-dark.webp">
  <img src="docs/assets/screenshots/create-server-light.webp" alt="Creating web-3 with Debian 13, the medium-4 server type and one SSH key. The summary shows the selected options and project quota.">
</picture>

</td>
</tr>
<tr>
<td width="50%">

**Volumes**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/volumes-dark.webp">
  <img src="docs/assets/screenshots/volumes-light.webp" alt="Home lab has 500 GB of allocated storage across two attached volumes and one spare.">
</picture>

</td>
<td width="50%">

**Firewalls**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/firewall-dark.webp">
  <img src="docs/assets/screenshots/firewall-light.webp" alt="A firewall with SSH, HTTP and HTTPS inbound rules, applied to every server labelled role=web.">
</picture>

</td>
</tr>
<tr>
<td width="50%">

**Floating IPs**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/floating-ips-dark.webp">
  <img src="docs/assets/screenshots/floating-ips-light.webp" alt="The floating IP list: one address assigned to web-1 and one spare.">
</picture>

</td>
<td width="50%">

**Command palette**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/command-palette-dark.webp">
  <img src="docs/assets/screenshots/command-palette-light.webp" alt="The command palette, opened with Cmd+K or Ctrl+K, listing pages to jump to.">
</picture>

</td>
</tr>
</table>

The screenshots follow your GitHub theme. They show demo data on a fake Proxmox.

## Configuration

The panel reads its settings from environment variables. With compose they go in `deploy/.env`.

### Required

- **`PANEL_DATABASE_URL`**: Postgres URL. Compose sets it for the bundled database.
- **`PANEL_BASE_URL`**: Public URL of the panel. It builds console URLs, is the allowed websocket origin, and its
  scheme and host are the trusted origin for API requests.
  - Passkeys need it on https with a domain name (or `http://localhost`).
  - Changing its host makes existing passkeys stop working, though passwords still work.
- **`PANEL_SECRET_KEY`**: At least 32 bytes. Seals Proxmox token secrets. Generate it with `openssl rand -base64 48`
  and keep it: losing it makes stored secrets unreadable.

### Optional

| Variable | Default |
| --- | --- |
| `PANEL_LISTEN` | `:8080` |
| `PANEL_SMTP_URL` | none |
| `PANEL_TRUSTED_PROXIES` | none |
| `PANEL_DEFAULT_QUOTA` | `servers=5,vcpu=8,memory_mb=16384,disk_gb=200,ips=5,volumes=5,volume_gb=100,backups=35,networks=3,snapshots=10,snapshot_gb=200` |
| `PANEL_MAX_PROJECTS_PER_USER` | `3` |

- **`PANEL_LISTEN`**: HTTP listen address.
- **`PANEL_SMTP_URL`**: `smtp://user:pass@host:587?from=panel@example.com` or `smtps://...`. See [Email](#email) for verification and notifications.
- **`PANEL_TRUSTED_PROXIES`**: Comma-separated CIDRs of reverse proxies. When a request comes from one, the client IP
  for rate limits is the rightmost `X-Forwarded-For` address that isn't a trusted proxy. Leave it empty when nothing
  sits in front of the panel.
- **`PANEL_DEFAULT_QUOTA`**: Quota given to projects created by non-admin users, as comma-separated `key=value` pairs.
  Keys left out keep their default, and `0` in a field means unlimited. Projects created by panel admins are always
  unlimited, and admins can change any project's quota.
- **`PANEL_MAX_PROJECTS_PER_USER`**: How many projects a non-admin user may own. `0` means unlimited. Panel admins are
  never capped.

### Email

Leave `PANEL_SMTP_URL` empty to run without email. Signup and invitation links still work, and admins can change
email addresses immediately. Set it to enable mail and use a `PANEL_BASE_URL` that recipients can reach.

`PANEL_SMTP_URL` is the default for Settings > Email. Settings saved there win and apply at once, and removing them
returns to `PANEL_SMTP_URL`. Email verification follows whichever is set. "Forgot password?" appears on the login
page only once email is set up.

- New users verify their inbox before choosing a password, including people using a shared project invite.
  Users created by an admin must verify before login. The first admin and existing users keep access.
- For address changes, the original address stays active until the new one is confirmed. Confirmation signs
  the user out on all devices and sends a notice to the old address.
- Verification links work once and expire after 24 hours. Requests are rate-limited per address and IP.
  If delivery fails, request a new link. An admin can resubmit a pending address change.
- Nebla also sends welcome emails, project invitations, role and access updates, and notices for password,
  two-factor authentication and passkey changes. Passwords are never emailed.

To preview every HTML and plain-text message locally with sample data, run
`NEBLA_MAIL_PREVIEW=/tmp/nebla-emails.html go test -count=1 ./internal/mail -run TestPreviewMessages`
and open the generated file. This sends no mail.

### Sign-in rules

Admins set these under **Admin → Settings → Sign-in**. Both start off.

- **Two-factor authentication** can be required for admins or for everyone. A password sign-in then needs an
  authenticator app, and signing in with a passkey or single sign-on counts on its own. Anyone without an app is asked to set one up
  the next time they load a page. API tokens keep working.
- **Allowed email domains** limits new accounts to the domains you list, including invitations and accounts an admin
  creates. Subdomains aren't included, and existing accounts keep access. Without email set up, addresses aren't
  verified, so set up email first if you rely on this.

### Single sign-on

People can log in with your own OpenID Connect provider, such as Authentik, Keycloak, Authelia or Pocket ID. Set it up
under **Admin → Settings → Sign-in**; there are no environment variables. See the [single sign-on guide](docs/sso.md).

### Backup storage

Backups need no environment variable either. Each location has a `backup_storage` setting (Backup storage on the admin
location page, with a backup window in UTC) that names a Proxmox Backup Server storage. Leave it empty to turn backups
off there. New non-admin projects get `backups=35` from `PANEL_DEFAULT_QUOTA`. See
[Proxmox setup: Backups](docs/proxmox-setup.md#10-backups) for admins and the [backups guide](docs/backups.md).

### Volume storage

Volumes need no environment variable. Each location has a `volume_storage` setting (Volume storage on the admin location
page, or `volume_storage` in the admin API) that names the Proxmox storage volumes go to. It must have `images` content.
Left empty, volumes go to each node's disk storage. The token needs `NeblaISO` on that storage; the setup command grants
it. See [Proxmox setup: Volumes](docs/proxmox-setup.md#9-volumes) for admins and the [volumes guide](docs/volumes.md)
for users.

### Snapshot storage

Snapshots need no environment variable. Each location has a `snapshot_storage` setting (Snapshot storage on the admin
location page, or `snapshot_storage` in the admin API) that names the Proxmox storage snapshots go to. It must have
`images` content. Left empty, snapshots go to the same storage as server disks. Snapshots appear in Proxmox as templates
named `nebla-snap-<id>`; leave them alone. See [Proxmox setup: Snapshots](docs/proxmox-setup.md#12-snapshots) for admins
and the [snapshots guide](docs/snapshots.md) for users.

### Reverse proxy

Image uploads (`PUT /v1/snapshots/{id}/upload`) send at most 64 MiB per request, so a proxy body limit of 100 MB is
enough (`client_max_body_size 100m` in nginx). Set the proxy's read timeout so one chunk can finish at your slowest
expected uplink: 64 MiB at 1 Mbit/s takes about 9 minutes. The panel itself allows 10 minutes per chunk. The CLI, SDK
and web panel send 32 MiB chunks by default.

The `PUT` that completes the file answers only once Proxmox has stored it, which can take minutes for a large image, so
the proxy's response timeout can cut it off (`proxy_read_timeout` in nginx, 60 seconds by default). The upload carries on
when that happens, and the CLI, SDK and web panel recover by asking for its state with `GET /v1/snapshots/{id}/upload`.

Authenticated chunk `PUT`s don't count against the API rate limit, so a large upload doesn't use up the hourly budget.

### Healthcheck

`nebla-server healthcheck` exits 0 when `/v1/healthz` on the local listen port answers 200. The image and compose use it
as their healthcheck.

## Development

```sh
make generate   # ent and oapi-codegen output
make test       # go test ./..., needs Docker for the Postgres test containers
make build      # bin/nebla-server
docker build -t nebla:dev .
```

The web panel is a Vue app in [web](web), embedded in the binary at build time. It needs Node 26 or newer and pnpm.
`go build` works without Node: the binary then serves a placeholder page instead of the panel.

```sh
cd web && pnpm install
pnpm dev     # Vite dev server, proxies API calls to the panel on :8080
pnpm test    # unit tests
pnpm build   # type-checks and writes web/dist, which the Go build embeds
pnpm e2e     # Playwright against a fake Proxmox
```

Run the panel on `:8080` first (the compose setup above works) so `pnpm dev` has an API to talk to.

The end-to-end smoke test in [internal/e2e](internal/e2e/smoke_test.go) creates real VMs, so point it only at a
disposable or nested Proxmox VE. It skips unless `E2E_PVE_URL` is set, and then needs `E2E_PVE_TOKEN_ID`,
`E2E_PVE_SECRET`, `E2E_PVE_FINGERPRINT` (or `E2E_PVE_INSECURE=1`), `E2E_TEMPLATE_VMID`, `E2E_NODE`, `E2E_POOL_CIDR`,
`E2E_GATEWAY`, `E2E_RANGE` (`<start>-<end>`) and `E2E_BRIDGE`. `E2E_DISK_STORAGE` and `E2E_ISO_STORAGE` default to
`local-lvm` and `local`. `TestBackups` also needs `E2E_BACKUP_STORAGE`, a Proxmox Backup Server storage with the backup
content type that the token can back up to (`VM.Backup` on the VMs, `Datastore.AllocateSpace` and `Datastore.Audit` on
`/storage/<name>`), and the guest agent: the token needs `VM.GuestAgent.Audit` and `VM.GuestAgent.Unrestricted`.
`TestVolumesFileStorage` runs only when `E2E_FILE_VOLUME_STORAGE` names a file storage (dir, nfs, ...).

```sh
go test -tags e2e -timeout 60m -v ./internal/e2e/
```

## Status

The API, jobs, reconciler, console proxy and metrics are done, and the web panel covers them:

- first-admin setup, login with passwords, TOTP, passkeys and [single sign-on](docs/sso.md), and account settings
- projects, members and invites, API tokens and SSH keys
- servers: create, power actions, rebuild, change type, the web console, metrics graphs and activity
- volumes: extra disks that attach to servers and keep their data when detached ([guide](docs/volumes.md))
- backups: daily copies of a server's boot disk that you can restore in place ([guide](docs/backups.md))
- [Rescue mode](docs/rescue.md) boots a temporary Linux system for disk repairs. See [operator setup](docs/rescue-operations.md).
- snapshots: saved copies of a server's boot disk, to build servers from or restore ([guide](docs/snapshots.md))
- firewalls: inbound and outbound rules, applied to servers directly or by label
- floating IPs: addresses that belong to the project and move between servers ([guide](docs/floating-ips.md))
- private networks: servers in one location reach each other over their own addresses, apart from the public network
  ([guide](docs/networks.md))
- primary IPs: a server's public address as a project resource, kept when the server is deleted or reused on another one
  ([guide](docs/primary-ips.md))
- the admin area: one-line Proxmox setup, locations, OS images, server types, IP pools, users, projects, settings and
  activity

The `nebla` CLI is described in the [CLI guide](docs/cli.md).

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and pull request flow. Contributors sign the
[CLA](CLA.md) once, before their first pull request is merged. Report security issues as described in
[SECURITY.md](SECURITY.md).

## License

[AGPL-3.0](LICENSE).
