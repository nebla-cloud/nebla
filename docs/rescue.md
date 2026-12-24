# Repair a server in rescue mode

Use rescue mode if the installed operating system won't boot or you can no longer sign in.
Rescue requires Proxmox VE 9.2 or 9.3. You need write access to the project. Entry restarts the server, including one that was off.
If possible, take a backup before starting. The temporary Linux system gives root **write
access to every attached disk**. Delete and rebuild protection stay enabled but cannot
prevent writes from inside the guest. Nebla leaves filesystems unmounted.

## Connect

1. Open the server and choose **Enter rescue mode**. Select the project SSH keys you control.
   With no keys selected you can use only the console. Installed login credentials don't carry over.
2. Leave forced power off unchecked unless you accept losing unsaved writes after a shutdown timeout.
   Confirm entry. **Save the console password immediately**. Nebla returns it once, before the
   action finishes. A lost password requires exiting and starting another session.
3. Wait for **Rescue mode active**. This means the VM started. The guest may need more time to
   reach the login prompt. Open **Console** and sign in as `root` with the temporary password.
   It works through reboots until you exit. It does not change the installed password.
4. For SSH, connect as `root` using a selected private key. Compare the Ed25519 fingerprint
   against the console banner on **each boot**. Use a fresh known-hosts file so the rescue
   key stays separate from the installed system's key.

```sh
hosts=$(mktemp)
ssh -o UserKnownHostsFile="$hosts" -o StrictHostKeyChecking=ask -i ~/.ssh/id_ed25519 root@192.0.2.10
rm -f "$hosts"
```

The guest configures the assigned IPv4 and IPv6 addresses, floating addresses and attached
private networks. Existing firewall rules still apply. SSH needs port 22 from your address.
If the network or SSH is unavailable, use Console. SSH passwords are disabled. Project key
changes take effect on the next fresh entry.

## Inspect and repair

Run `lsblk -o NAME,SIZE,MODEL,SERIAL,MOUNTPOINTS` for the disks and `blkid` for their filesystem
types and UUIDs, which `lsblk` can't show here. Match them to the disk you intend to repair. Device names can change.
Encrypted disks require your own unlock key. Assemble RAID and activate LVM manually only
after identifying the members. Rescue does not automatically activate swap or storage groups.

For an initial inspection, create a directory with `mkdir -p /mnt/installed`. Replace
`DEVICE` with the identified filesystem. Choose **one** command for its type to avoid journal replay.

| Filesystem | Read-only inspection |
| --- | --- |
| ext4 | `mount -t ext4 -o ro,noload DEVICE /mnt/installed` |
| XFS | `mount -t xfs -o ro,norecovery DEVICE /mnt/installed` |
| Btrfs | `mount -t btrfs -o ro,nologreplay DEVICE /mnt/installed` |

An unclean filesystem can appear inconsistent. Copy important files first. Unmount before
running filesystem repair tools. For a login repair, mount the correct installed filesystem
read-write, check the intended account and repair its authorized keys or configuration.
Review the installed system's recovery guidance before using `chroot`. Programs on a
compromised disk may be unsafe to execute.

## Return to the installed disk

Run `sync`, unmount filesystems in reverse order, close encrypted mappings and deactivate
groups you opened. Choose **Exit rescue mode**. Clear the start option to leave the server off.
The normal boot settings return, and all files stored only in rescue memory disappear.
Verify the operating system boots and log in using its own credentials.

There is no timer. Reboot, reset and power cycling keep rescue mode selected. Scheduled backups
pause. Exit before changing addresses, networks, volumes, server type or the installed OS,
resetting its password, creating or restoring snapshots or backups, or deleting the server.
You can still edit firewall rules. If recovery is required, retry exit. If that fails, give
the administrator the server ID, action ID and error code. Never send the password.

## CLI, API and SDK

```sh
nebla server enter-rescue web1 --ssh-key laptop
nebla server describe web1
nebla server exit-rescue web1
```

Repeat `--ssh-key` for additional keys. Both commands support `--force-stop` and `--yes`.
Exit accepts `--no-start`. Keep command output, including JSON, out of logs.

POST `/v1/servers/{id}/actions/enter_rescue` with `{"ssh_keys":[7],"force_stop":false}`.
The 201 response contains `action` and `rescue_password`. Never automatically retry a lost POST.
Read `server.rescue.state` and follow the action. Exit with POST
`/v1/servers/{id}/actions/exit_rescue` and `{"start":true,"force_stop":false}`.
An empty object uses the defaults for either call. The states are `inactive`, `entering`,
`active`, `exiting` and `recovery_required`. A competing mutation can return HTTP 409 with
`locked`, `backup_in_progress`, `rescue_active`, `rescue_inactive` or `rescue_recovery_required`.

With an authenticated Go SDK client, handle entry and exit as separate actions.

```go
result, err := client.Servers.EnterRescue(ctx, id, nebla.ServerEnterRescueOpts{SSHKeys: []int64{7}})
if err != nil {
    return err
}
// Display result.RescuePassword privately once. Follow result.Action before connecting.
```

After repairs, call `client.Servers.ExitRescue(ctx, id, nebla.ServerExitRescueOpts{})`
and wait for the returned action. See the [operator guide](rescue-operations.md) for prerequisites.
