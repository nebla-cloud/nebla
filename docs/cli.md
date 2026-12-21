# nebla CLI

`nebla` is a command line client for the Nebla panel. It talks to the panel API with a project token.

## Install

With Homebrew on macOS or Linux:

```sh
brew install nebla-cloud/tap/nebla
```

Or download the archive for your platform from [GitHub Releases](https://github.com/nebla-cloud/nebla/releases),
along with `checksums.txt`. Builds exist for Linux, macOS and Windows on amd64 and arm64. Check the download, then put
`nebla` on your `PATH`:

```sh
sha256sum --ignore-missing -c checksums.txt    # macOS: shasum -a 256 --ignore-missing -c checksums.txt
tar -xzf nebla_*_linux_amd64.tar.gz nebla
sudo install nebla /usr/local/bin/
```

The binaries are not signed. If you download by hand on macOS, run `xattr -d com.apple.quarantine nebla` before the
first run. Homebrew does this for you.

With Go:

```sh
go install github.com/nebla-cloud/nebla/cmd/nebla@latest
```

From a checkout, run `make build`, which writes `bin/nebla`.

The CLI and the panel share version numbers. A CLI works best with a panel of the same version. `nebla version` prints
the version, commit and build date.

## Contexts

A context is a panel endpoint plus a project token. Contexts are stored in `cli.yaml` under your user config directory
(`~/.config/nebla` on Linux, `~/Library/Application Support/nebla` on macOS). The file is mode 0600 and the token is
never printed after it is stored. The file is not locked, so avoid running `context` commands concurrently.

```sh
nebla context create home --endpoint https://panel.example.com   # asks for the token
nebla context list
nebla context use home
nebla context delete home
```

`context create` checks the endpoint and token before saving. The first context becomes active; pass `--activate` to
switch to a later one. A 401 from the panel names the context and endpoint in the error, so you know which one to
recreate. Ctrl-C at the prompts exits with 130. When stdin is not a terminal, the token is read from `NEBLA_TOKEN` or from one line of stdin.

### Which context is used

The first match wins:

1. `--context NAME`
2. `NEBLA_ENDPOINT` and `NEBLA_TOKEN`, both set. The config file is not read. Use this in CI.
3. `NEBLA_CONTEXT`
4. The active context in the config file

If only one of `NEBLA_ENDPOINT` and `NEBLA_TOKEN` is set, commands fail with `NEBLA_ENDPOINT and NEBLA_TOKEN must be set
together`. A lone `NEBLA_TOKEN` is only read by `context create`.

`--config PATH` or `NEBLA_CONFIG` points the CLI at a different config file.

## Commands

```sh
# SSH keys
nebla ssh-key create --name laptop --public-key-from-file ~/.ssh/id_ed25519.pub
nebla ssh-key list
nebla ssh-key delete laptop

# Catalog
nebla image list
nebla server-type list
nebla location list

# Servers
nebla server create --name web1 --type small --image ubuntu --location eu-1 --ssh-key laptop
nebla server list --status running
nebla server describe web1
nebla server rename web1 web2
nebla server update web2 --name web3 --label env=prod --protect-delete --protect-rebuild
nebla server enter-rescue web2 --ssh-key laptop
nebla server exit-rescue web2
nebla server poweroff web2        # also: poweron, reboot, reset, shutdown
nebla server rebuild web2 --image debian
nebla server rebuild web2 --snapshot before-upgrade
nebla server change-type web2 --type medium --upgrade-disk
nebla server reset-password web2   # prints a new root password once; --yes skips the prompt
nebla server ssh web2 -u admin -p 2222 -- -A
nebla server backup enable web2 --keep 7   # also: disable, now, list, delete, restore
nebla server delete web2
nebla server delete web2 --keep-ips   # keep its primary IPs; or --keep-ip web2-ipv4

# Snapshots
nebla snapshot create web2 --name before-upgrade --description "pre 24.04 upgrade" --label env=prod
nebla snapshot import https://images.example.org/debian-13.qcow2 --location eu-1 --name debian-13 --checksum sha256:<hex>
nebla snapshot import ./debian-13.qcow2 --location eu-1 --wait   # a local file is uploaded
nebla snapshot list --server web2   # also: --source import
nebla snapshot describe before-upgrade
nebla snapshot update before-upgrade --name keep --description "known good"
nebla snapshot update keep --protect-delete
nebla snapshot restore keep       # rebuilds the source server from the snapshot
nebla snapshot delete keep
nebla server create --name web3 --type small --snapshot keep --location eu-1

# Firewalls
nebla firewall create --name web --label env=prod
nebla firewall list
nebla firewall add-rule web --direction in --protocol tcp --port 22 --source-ips 0.0.0.0/0
nebla firewall apply-to-resource web --type server --server web2
nebla firewall apply-to-resource web --type label_selector --label-selector role=web
nebla firewall delete web

# Floating IPs
nebla floating-ip create --type ipv4 --location home --name web-vip
nebla floating-ip create --type ipv6 --server web1
nebla floating-ip list --server web1
nebla floating-ip assign web-vip web2      # prints the commands to run on the server
nebla floating-ip describe web-vip
nebla floating-ip unassign web-vip
nebla floating-ip delete web-vip

# Private networks
nebla network create --name backend --location home            # the first free 10.N.0.0/16
nebla network create --name db --location home --ip-range 192.168.50.0/24
nebla network list --location home
nebla network describe backend
nebla network update backend --name internal
nebla server create --name db1 --type small --image debian-13 --location home --network backend=10.0.0.5
nebla server attach-to-network web1 --network backend    # prints the commands to run on the server
nebla server detach-from-network web1 --network backend
nebla network delete backend

# Primary IPs
nebla primary-ip create --type ipv4 --location home --name web-ip --keep
nebla primary-ip list --server web2
nebla primary-ip describe web-ip
nebla primary-ip update web-ip --auto-delete=false
nebla primary-ip update web-ip --protect-delete
nebla primary-ip assign web-ip web3        # the server must be stopped
nebla primary-ip unassign web-ip
nebla primary-ip delete web-ip
nebla server create --name web3 --type small --image ubuntu --location home --ipv4 web-ip

nebla version
nebla completion zsh              # also: bash, fish, powershell
```

Servers, keys and other objects can be named by id or by name. A number is tried as an id first, then as a name.

Firewalls are allow-lists that filter the public network only. A server can have up to five firewalls and
250 rules across them. IPv4 and IPv6 portions of a rule count separately, and long address lists can
split into multiple rules.

Backups copy a server's boot disk every day and restore it in place; see [Backups](backups.md).

A snapshot saves a server's boot disk only; volumes are not included. `snapshot create` shuts a running server down,
saves it and starts it again, so it prints a warning first. On a terminal it asks before going ahead; `--yes` skips
the question. `--force-stop` powers the server off if it doesn't shut down in time. `snapshot restore` rebuilds the
source server from the snapshot. If the server's network changed since the snapshot, it warns that the server comes
back with new SSH host keys and runs its user data again. A snapshot whose server is deleted can't be restored, but
`server create --snapshot` builds a new server from it. `--snapshot` and `--image` can't be combined.
`snapshot import <url> --location <loc>` downloads a disk image (qcow2, raw or vmdk) as a snapshot with source
`import`; it waits like `snapshot create`. Give it a file path instead of a URL and it uploads the file in chunks, with
a progress bar on stderr when that is a terminal; see [Upload an image](snapshots.md#upload-an-image). `snapshot list`
has a SOURCE column, and `describe` shows an import's file, format and
checksum. See [Snapshots](snapshots.md).

A floating IP is one address that you can move between servers in its location. `assign` and `create --server` wait,
then print the commands to run inside the server; see [Floating IPs](floating-ips.md).

A private network connects servers in one location over their own addresses, apart from the public network. Attach
and detach wait, then print the commands to run inside the server; see [Private networks](networks.md). `--ip` on
`attach-to-network` picks the address, and `--network` on `server create` takes a network and an optional `name=ip`
(repeatable, up to 3).

A primary IP is a server's own public address, kept in your project. `assign` and `unassign` work on a stopped server,
wait, then print when the new address takes effect, and print any warning on stderr. `server create --ipv4` and
`--ipv6` take `true`, `false` or an existing primary IP; see [Primary IPs](primary-ips.md).

`server create` also takes `--user-data-from-file`, `--label key=value`, `--ipv4`, `--ipv6` (or the older `--without-ipv4` and `--with-ipv6`) and
`--start-after-create=false`. `server list` takes `--selector key=value`.

## Protection

Protection stops a resource being deleted (and a server being rebuilt or restored from a backup) until you turn it
off. `server create` and `server update` take `--protect-delete` and `--protect-rebuild`. `volume`, `floating-ip`,
`primary-ip` and `snapshot` take `--protect-delete` on `create` and `update`. The flags are sent only when you pass
them, so `--protect-delete=false` turns protection off and an update without them leaves it alone. `server update`
also takes `--name` and `--label key=value` (replaces all labels). `describe` shows a `Protection:` line (`none`,
`delete`, `rebuild` or `delete, rebuild`).

A delete-protected primary IP survives its server's delete even with auto-delete on: it is unassigned and stays in the
project. `server delete` lists it as kept, and `--keep-ips` leaves its auto-delete setting alone.

## Waiting for actions

Commands that start an action (create, delete, power, rebuild, change-type) wait until it finishes. Progress goes to
stderr, so stdout stays clean for `-o json`.

- `--no-wait` prints the action id and returns.
- `--timeout 5m` stops waiting after that long. The default is to wait forever. The action keeps running on the panel.
  Both flags exist only on the commands that wait.
- Ctrl-C stops waiting and exits with 130. The CLI prints the action id.

## Output

`-o table` (default), `-o json` or `-o yaml`. List commands print all pages. Add `--no-header` to a list to drop the
table header.

With `-o json` or `-o yaml`, `context list` prints an array of `name`, `endpoint` and `active` (never the token),
`context create` prints that object for the new context, and `ssh-key delete` prints the deleted key.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Any error, including a failed action |
| 130 | Interrupted while waiting for an action |

## server ssh

`server ssh <server>` runs your system `ssh`. It uses the server's IPv4 address, or IPv6 with `--ipv6` or when the
server has no IPv4. Arguments after `--` are ssh options, placed before the host (for example `-- -A -L 8080:localhost:80`). They are not a remote command: a first argument that does not start with `-` is rejected. Without `-u`, the user comes from the image's OS:

| Image OS | User |
| --- | --- |
| `debian` | `debian` |
| `ubuntu` | `ubuntu` |
| `rocky` | `rocky` |
| `almalinux`, `alma` | `almalinux` |
| `fedora` | `fedora` |
| `centos` | `cloud-user` |
| anything else | `root` |

Cloud-init installs the project's SSH keys for that user.
