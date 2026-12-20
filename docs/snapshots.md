# Snapshots

A snapshot holds a copy of a server's boot disk or a disk image you import from a URL or upload from your computer.
You can use either kind to build or rebuild servers. A snapshot taken from a server can also restore that server.
Snapshots count against your project's quota and stay in the project even if you delete the original server.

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

## Upload an image

To use a disk image that's on your computer, open **Import image** on **Snapshots** and switch to **Upload a file**.
Choose a `.qcow2`, `.img`, `.raw` or `.vmdk` file, then a location. The name, format, checksum, OS and label fields work
as for [Import an image](#import-an-image), except that the name and Auto format come from the file name. The image
needs cloud-init, as for a URL import.

Choose **Import image** and the upload starts. The dialog closes and the upload carries on in the background, so you
can browse the panel while it runs. The snapshot shows "Uploading" with a percentage, and a tray at the bottom right
lists the file with its speed, time left and a Cancel button. Cancel stops the upload and deletes the snapshot.

**Keep the tab open.** Your browser sends the file, so closing the tab, reloading or leaving the panel stops the upload
(the browser warns you first). If a request fails, the panel asks Nebla how much it already has and sends the rest, up
to 5 tries in a row, then stops and shows the error.

**Idle rule.** If Nebla gets no bytes for **5 minutes**, it fails the upload with `upload_interrupted`. It does the
same if the panel restarts while an upload is running. The snapshot stays in **Error** and uses one slot until you
delete it. Start a new upload; Nebla can't resume a failed one.

From the command line, give `nebla snapshot import` a file path instead of a URL:

```sh
nebla snapshot import ./debian-13.qcow2 --location eu-1 --name debian-13 --wait
```

Anything that doesn't start with `http://` or `https://` is a local file. On a terminal the CLI shows a progress
bar on stderr; `--quiet` hides it, and so does redirecting stderr. It sends 32 MiB at a time and retries like the
panel. Ctrl-C cancels the upload, deletes the snapshot and exits with an error. Without `--wait` it returns once every
byte is in and Nebla is checking the image and building the template.

An upload counts against your quota like a URL import. It takes one snapshot slot as soon as you start, and the file can
be at most **200 GiB** or your project's remaining snapshot GB allowance, whichever is smaller. A file that's too big is
refused before any bytes are sent. Nebla checks the disk's virtual size against the quota once Proxmox has read it.
Uploads follow the same location rules and the same failure handling as imports. An admin can turn them off with the
`off` setting for [image imports](proxmox-setup.md#image-import-settings); `public` and `any` both allow uploads, since
they only limit which addresses a URL may point at.

### Image upload API

Send `POST /v1/snapshots` with `upload` instead of `url`: `{"file_name": "debian-13.qcow2", "size": 412345678}`. Send
exactly one of `server`, `url` and `upload`. `file_name` is 1 to 255 characters and gives the default name and format;
`size` is in bytes and must be above 0. The other fields are the ones the URL import takes, and `location` is required.
`force_stop` is refused.

The response is HTTP 201 with the snapshot (`creating`, `source: import`), the `import_snapshot` action and an `upload`
object: `{"offset": 0, "size": ..., "chunk_max": 67108864}`. The upload lives at `/v1/snapshots/{id}/upload`.

- `PUT /v1/snapshots/{id}/upload` sends one chunk. The body is `application/octet-stream`, at most 64 MiB, with the
  header `Upload-Offset: <n>` set to the byte where the chunk starts. `n` must equal Nebla's current offset. Send chunks
  one at a time, in order. A `200` returns `{"offset": ..., "size": ...}`. The chunk that reaches `size` returns after
  Proxmox has taken the whole file and the checksum has been compared, so it can carry `checksum_mismatch` or
  `image_invalid`. A dropped connection is fine: the offset advances by what arrived, so read it and resend from there.
- `GET /v1/snapshots/{id}/upload` returns `{"offset": ..., "size": ..., "state": ...}`. `state` is `waiting`,
  `receiving`, `processing` (every byte is in and the job is running) or `closed`.
- `DELETE /v1/snapshots/{id}/upload` cancels the upload and returns 204. The action then fails with `upload_cancelled`.
  Delete the snapshot afterwards to free its slot. Once every byte is in there is nothing left to cancel: the call
  returns 410 `upload_closed` and the import carries on.

The routes take the same tokens as the rest of the API. The SDK's `Snapshots.Upload` does the `POST` and all the chunks,
and resumes from the reported offset after a network error, a 5xx or `upload_offset_mismatch`. It waits out
`upload_not_ready` for up to 4 minutes. When a chunk's reply is lost and `GET` then shows `closed`, it returns
`upload_closed` unless the snapshot is already `available`; the action says why the upload failed.

Errors from the upload routes:

| Code | Status | Meaning |
| --- | --- | --- |
| `upload_offset_mismatch` | 409 | `Upload-Offset` isn't Nebla's offset. The message gives the current one. Read it with `GET` and resend from there. |
| `upload_not_ready` | 409 | Nebla hasn't opened the stream to Proxmox yet. Retry after the `Retry-After` header. |
| `upload_closed` | 410 | The snapshot isn't an upload in progress any more: it finished, failed or was deleted. |
| `invalid_input` | 422 | The chunk is over 64 MiB or runs past `size`. |

The action fails with one of these codes if the upload can't finish:

- `upload_interrupted`: no bytes for 5 minutes, or the panel restarted during the upload.
- `upload_cancelled`: you cancelled it.
- `upload_failed`: Proxmox refused the stream for another reason.

It can also fail with the import codes `checksum_mismatch`, `image_invalid`, `image_too_large` and `quota_exceeded`.
The create request itself can fail with `import_disabled` (403), `import_unavailable` (409), or `image_too_large`,
`invalid_input` and `quota_exceeded` (422).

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
