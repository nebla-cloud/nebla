# Snapshots

A snapshot holds a copy of a server's boot disk or a disk image you import from a URL. You can use either kind to
build or rebuild servers. A snapshot taken from a server can also restore that server. Snapshots count against your
project's quota and stay in the project even if you delete the original server.

You can manage snapshots on the Snapshots page, on a server's Snapshots tab, with the API, or with the
[CLI](cli.md) (`nebla snapshot ...`).

## What a snapshot is

- It saves the boot disk only. Volumes are never included; they stay separate and keep their own data.
- It is a saved copy, not a rollback point. Taking one doesn't change the server, and later changes to the server don't
  change the snapshot.
- It stays in the location where you took or imported it. You can't move or copy it to another location.
- Snapshots can be taken in a location while at least one of its hosts is online. When none is, the panel hides
  Snapshots for that location and new snapshot requests are refused until a host is back.

## Take a snapshot

Open the server's Snapshots tab and choose Take snapshot. Give it a name, and a description if you like.

A running server is shut down cleanly, copied and started again, so expect it to be offline for a few minutes. The
panel warns you before you confirm. A server that is off stays off.

If the server hasn't shut down after 3 minutes, no snapshot is taken and the server keeps running. Nebla keeps watching
for a few more minutes, and if the server powers off late it starts it again. To go on anyway,
tick "Force stop if it doesn't shut down" (`--force-stop` in the CLI). Nebla then powers the server off, which can lose
data that was still in memory.

Nebla reserves the disk's real size from your quota before it touches the server, so a snapshot that doesn't fit fails
straight away with the server still running.

## Import an image

On **Snapshots**, choose **Import image**. Paste a direct HTTP or HTTPS link to a disk image, then choose a location.
The image needs cloud-init for SSH keys, networking and user data. The download server must send the file size in
`Content-Length`. If a location is greyed out, its entry explains why.

- **Name** defaults to the file name with a UTC timestamp. The snapshot shows the file name. Nebla clears the URL
  when the import finishes or fails.
- **Format** can be `qcow2`, `raw` or `vmdk`. Auto uses the URL's extension and treats `.img` as `raw`. Choose the
  format yourself if the URL has no extension or the extension doesn't match the disk format.
- **Checksum** lets you check the download against the publisher's digest. Enter `sha256:` followed by 64 hexadecimal
  digits or `sha512:` followed by 128. A mismatch stops the import. If you leave it blank, Nebla computes SHA-256.
  You can copy the checksum from the finished snapshot.
- **OS flavor** and **OS version** help Nebla choose the SSH user and network commands for servers you build from
  the image. You can also add labels and turn on delete protection.

Choose **Import image** to start the download. You can leave the page and check progress later by opening the snapshot.
Once it's available, look for **Imported** in the Snapshots group when you create or rebuild a server in that location.
An import has no source server to restore.

Each import uses one snapshot slot as soon as it starts. The download can be at most **200 GB** or your project's
remaining snapshot GB allowance, whichever is smaller. Once Proxmox reads the disk, Nebla checks its virtual size,
rounded up to whole GB, against the quota. A small download can still expand into a disk that's too large.

If the import fails, open the snapshot's **Activity** to see why. Nebla cleans up the temporary file and incomplete
disk. The failed snapshot stays in **Error** and uses one slot until you delete it. Fix the problem and start a new
import.

### Image import API

Send `POST /v1/snapshots` with `url` and `location` (ID or name). Leave out `server` and `force_stop`. Optional fields
are `name`, `format`, `checksum`, `os_flavor`, `os_version`, `description`, `labels` and `protection`. Omit `format` for
Auto. Check `image_import.available` and `image_import.reason` on each entry in `GET /v1/locations` before submitting.

A successful request returns HTTP 201 with a snapshot in `creating` and an `import_snapshot` action. Filter
`GET /v1/snapshots` with `source=import` or `source=server`. Imported snapshots have `source: import`, a null
`server` and an `import` object with `file`, `format` and `checksum`. Server snapshots have `source: server` and a
null `import`.

The request can fail with `import_disabled` (403), `import_unavailable` (409), or `import_url_forbidden`,
`invalid_input` or `quota_exceeded` (422). Check the action for later failures such as `download_failed`,
`import_url_forbidden`, `checksum_mismatch`, `image_too_large`, `image_invalid` or `quota_exceeded`.

## Build a server from a snapshot

When you create a server, pick a snapshot under Snapshots in the image step (`--snapshot` in the CLI). The new server
gets a new identity: new SSH host keys, and its user data runs again.

- Server types with a disk smaller than the snapshot are greyed out with the reason.
- Where a location keeps snapshots on storage that belongs to one host, servers built from a snapshot run on that host.
  An admin can point the location at shared storage to lift that.

You can also rebuild an existing server in the same location from a snapshot, from its Rebuild tab or with
`nebla server rebuild <server> --snapshot <snapshot>`.

## Restore a server

Restore rebuilds a snapshot's own server from it. Everything that changed on the boot disk since the snapshot is lost.
Volumes stay attached, with their current data.

A restore keeps the machine's identity: same SSH host keys, and user data doesn't run again. The exception is a network
change. If you added or removed a floating IP, or the server's network settings changed in any other way since the
snapshot, the server can't re-apply its network settings under the old identity. It then comes back with new SSH host
keys and runs its user data again. The Restore dialog and the CLI tell you before you confirm.

A snapshot whose server was deleted can't be restored, but you can still build a new server from it.

## Quota

Snapshots count against two limits: the number of snapshots and their total size in GB. A snapshot is counted from the
moment you ask for it, even while it's being taken. Your admin sets the limits per project.

## Delete a snapshot

Delete it from the snapshot's page, or with `nebla snapshot delete <snapshot>`. Type its name to confirm. A snapshot
can't be deleted while a server is being built from it; try again when that finishes. Deleting a project needs all its
snapshots deleted first.

A snapshot can be protected from deletion; see [Protection](protection.md).

## For admins

See [Image import settings](proxmox-setup.md#image-import-settings) to control which addresses members can use
and set up import storage.

Snapshots show up in Proxmox as template VMs named `nebla-snap-<id>`, tagged `nebla-snapshot`. Don't edit, move,
delete or start from them: Nebla manages them, and a snapshot whose template is gone can't be used. See
[Proxmox setup: Snapshots](proxmox-setup.md#12-snapshots).
