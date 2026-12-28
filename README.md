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
panel ships in the binary, and the `nebla` CLI works from a terminal (see [Status](#status)). Read the
[docs](https://nebla.dev/docs), or see more at [nebla.dev](https://nebla.dev).

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/server-detail-dark.webp">
  <img src="docs/assets/screenshots/server-detail-light.webp" alt="The overview for web-1 shows live CPU, memory, network and disk graphs, IP addresses and recent activity.">
</picture>
</p>

## Quick start

1. Configure and start the panel:

   ```sh
   cp deploy/.env.example deploy/.env
   # Fill in PANEL_BASE_URL, PANEL_SECRET_KEY (openssl rand -base64 48) and POSTGRES_PASSWORD.
   docker compose -f deploy/compose.yaml up -d
   curl -fs localhost:8080/v1/healthz
   ```

   This runs the published image `ghcr.io/nebla-cloud/nebla:0.7`. To upgrade to a later minor release, change the
   tag in `deploy/compose.yaml` (or set `NEBLA_IMAGE` in `deploy/.env`), then run
   `docker compose -f deploy/compose.yaml pull` and `up -d` again. To build from your checkout instead, run
   `NEBLA_IMAGE=nebla:dev docker compose -f deploy/compose.yaml up -d --build`.

2. Open the panel at your `PANEL_BASE_URL` (`http://localhost:8080` for a local run), create the first admin account,
   and follow Get Nebla ready. It walks you through [connecting Proxmox](https://nebla.dev/docs/proxmox), turning on OS
   images, adding server types and adding an IP pool.
3. To use the panel from a terminal, install the CLI with `brew install nebla-cloud/tap/nebla` or a binary from
   [GitHub Releases](https://github.com/nebla-cloud/nebla/releases). See the [CLI guide](https://nebla.dev/docs/cli#install).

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

### Everything else

- [Configuration](https://nebla.dev/docs/configuration): every setting, project quotas, reverse proxies and the health check
- [Email](https://nebla.dev/docs/email): SMTP setup, verification and notifications
- [Sign-in and SSO](https://nebla.dev/docs/sign-in): sign-ups, required two-factor and single sign-on
- [Connect Proxmox](https://nebla.dev/docs/proxmox): one-line setup, and storages for servers, volumes, snapshots and backups
- [Upgrade and back up](https://nebla.dev/docs/upgrade)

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

To preview every email with sample data, run
`NEBLA_MAIL_PREVIEW=/tmp/nebla-emails.html go test -count=1 ./internal/mail -run TestPreviewMessages` and open the
generated file. This sends no mail.

Run the panel on `:8080` first (the compose setup above works) so `pnpm dev` has an API to talk to.

The end-to-end smoke test in [internal/e2e](internal/e2e/smoke_test.go) creates real VMs, so point it only at a
disposable or nested Proxmox VE. It skips unless `E2E_PVE_URL` is set, and then needs `E2E_PVE_TOKEN_ID`,
`E2E_PVE_SECRET`, `E2E_PVE_FINGERPRINT` (or `E2E_PVE_INSECURE=1`), `E2E_TEMPLATE_VMID`, `E2E_NODE`, `E2E_POOL_CIDR`,
`E2E_GATEWAY`, `E2E_RANGE` (`<start>-<end>`) and `E2E_BRIDGE`. `E2E_DISK_STORAGE` and `E2E_ISO_STORAGE` default to
`local-lvm` and `local`, and `E2E_DNS` to public resolvers. `TestBackups` also needs `E2E_BACKUP_STORAGE`, a Proxmox Backup Server storage with the backup
content type that the token can back up to (`VM.Backup` on the VMs, `Datastore.AllocateSpace` and `Datastore.Audit` on
`/storage/<name>`), and the guest agent: the token needs `VM.GuestAgent.Audit` and `VM.GuestAgent.Unrestricted`.
`TestVolumesFileStorage` runs only when `E2E_FILE_VOLUME_STORAGE` names a file storage (dir, nfs, ...).

```sh
go test -tags e2e -timeout 60m -v ./internal/e2e/
```

## Status

The API, jobs, reconciler, console proxy and metrics are done, and the web panel covers them:

- first-admin setup, login with passwords, TOTP, passkeys and [single sign-on](https://nebla.dev/docs/sign-in#single-sign-on), and account settings
- projects, members and invites, API tokens and SSH keys
- servers: create, power actions, rebuild, change type, the web console, metrics graphs and activity
- volumes: extra disks that attach to servers and keep their data when detached ([guide](https://nebla.dev/docs/volumes))
- backups: daily copies of a server's boot disk that you can restore in place ([guide](https://nebla.dev/docs/backups))
- an audit log of who changed what, for project owners and panel admins, with CSV and JSON Lines export
  ([guide](https://nebla.dev/docs/audit-log))
- webhooks: signed messages to your own tools when something changes, for a project or the whole panel
  ([guide](https://nebla.dev/docs/webhooks))
- alerts: emails, webhooks and a notice in the panel when a server's CPU, memory, network or disk speed stays over a limit you set, when its disk is almost full, and for panel admins when a node or storage runs short
  ([guide](https://nebla.dev/docs/alerts))
- [Rescue mode](https://nebla.dev/docs/rescue) boots a temporary Linux system for disk repairs. See [operator setup](https://nebla.dev/docs/rescue-operations).
- snapshots: saved copies of a server's boot disk, to build servers from or restore ([guide](https://nebla.dev/docs/snapshots))
- firewalls: inbound and outbound rules, applied to servers directly or by label
- floating IPs: addresses that belong to the project and move between servers ([guide](https://nebla.dev/docs/floating-ips))
- private networks: servers in one location reach each other over their own addresses, apart from the public network
  ([guide](https://nebla.dev/docs/networks))
- primary IPs: a server's public address as a project resource, kept when the server is deleted or reused on another one
  ([guide](https://nebla.dev/docs/primary-ips))
- placement: spread servers across nodes or fill nodes up, and keep a group's servers on different nodes
  ([guide](https://nebla.dev/docs/placement-groups))
- moving servers to another node, most of them while they run, and emptying a node before maintenance
  ([guide](https://nebla.dev/docs/moving-servers))
- an OS store: add systems from a signed list that updates without a new release, and see when an image has an update
  ([guide](https://nebla.dev/docs/admin#os-images))
- the admin area: one-line Proxmox setup, locations, OS images, server types, IP pools, users, projects, settings and
  activity

All guides and the API reference are at [nebla.dev/docs](https://nebla.dev/docs). The spec is in
[api/openapi.yaml](api/openapi.yaml). The `nebla` CLI is described in the [CLI guide](https://nebla.dev/docs/cli).

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and pull request flow. Contributors sign the
[CLA](CLA.md) once, before their first pull request is merged. Report security issues as described in
[SECURITY.md](SECURITY.md).

## License

[AGPL-3.0](LICENSE).
