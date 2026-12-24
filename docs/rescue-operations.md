# Operate rescue mode

See [Repair a server](rescue.md) for the member workflow. Treat project write access as root
access to the server and every attached disk. Protect the panel database, backups, ISO
storage and console. Disable proxy request and response body capture for API actions.

## Prerequisites and upgrades

- The initial image targets amd64 SeaBIOS with the default PC/i440fx machine, 256 MiB of
  RAM or more, a recognized boot disk and empty `sata0` and `sata1` slots. Nebla checks
  for PVE 9.2 or 9.3. The tested hosts ran 9.2.32 and 9.3.1. HA, UEFI, external boot overrides and
  concurrent out-of-band changes are unsupported. Keep the VM on its original node.
- Configure ISO storage on every eligible node. Reserve at least 100 MiB per cached
  release plus room for concurrent session seeds. Use the normal enrollment permissions.
  The token needs VM audit, console, power, CD-ROM, options, firewall and storage access.
  The storage role includes Datastore.Audit, Datastore.Allocate, Datastore.AllocateSpace
  and Datastore.AllocateTemplate. The cold download needs Sys.AccessNetwork on the node.
  Allow HTTPS to GitHub Releases and its asset redirects from PVE.
- Allow up to 20 additional PostgreSQL sessions per panel for boot and media locks at full
  worker concurrency. Use direct or session-pooled database connections.
- Drain all old panels, workers and reconcilers before deploying. Apply migrations at
  startup. Existing servers start inactive. To roll back, first exit all sessions,
  verify normal boot settings, finish jobs and drain seed cleanup. Never remove a
  recovery journal to permit a downgrade.

## Storage and boot safety

The panel embeds [an immutable image manifest](../internal/servers/rescue-image.json).
First entry downloads the ISO through Proxmox before shutdown, checks task success and
the SHA-256 supplied to PVE, and validates the storage listing. An unpublished or unreachable
release fails before downtime. Local storage needs a copy per node. Shared storage can
reuse a completed download visible to the target. A trusted receipt and matching size
are required. Protect cached files against replacement. Nebla cannot detect same-size
tampering at rest. Recheck the published digest manually if storage integrity is in doubt.

A separate per-session seed contains a yescrypt password verifier, public keys and network
settings. Never copy it between guests. The normal cloud-init CD stays attached. Nebla
disables host autostart, attaches the two rescue CDs while stopped, then sets the exact
boot order in another write. Combining those writes can put the installed disk first.
Autostart stays disabled throughout rescue. A host restart can leave a rescue guest off.
Exiting removes only the verified CDs, restores the previous boot fields and autostart,
and normally starts the VM. Do not eject media, move the VM or use host-side power
commands. Removing a boot device can make firmware start the installed OS.

The reconciler removes confirmed, released session seeds after scanning current and
pending VM configurations for references. Failed or ambiguous transfers may remain.
Inspect the `rescue_media` table, task history, all node storage listings, current and
pending VM configs and running jobs before manually retiring an obsolete image or an
unconfirmed transfer. Check the full volume ID and ownership. Never delete files by
prefix. Keep all images still in use. Finish cleanup before changing ISO storage.
A replacement URL must lead to the same cluster. Nebla verifies each rescue VM's
node, ID and ownership tags there. Nebla checks the saved VM generation ID and network interfaces too.
If no active VM can establish continuity, pending cleanup receipts become
`quarantined`. Inspect the original cluster and retire the old seed manually.

## Investigate an interrupted action

At startup and every 30 seconds on a timer independent of location jobs, Nebla looks for rescue jobs that have run for
over one minute. A live worker holds the server lock. If the lock is free, Nebla
requeues the job and fences the previous attempt in one transaction. Allow one
to two minutes for a replacement worker to pick up the journal. A request with
an uncertain outcome may still require operator review.

Check Activity, the VM's actual power, tags, node, locks, pending changes and task log.
A successful start task alone does not establish guest readiness. For
`rescue_media_unavailable`, check the release, space, permissions and network. For
`rescue_unsupported`, check the prerequisites. For `rescue_config_conflict` or
`rescue_recovery_required`, inspect the journal locally using the panel environment.

```sh
nebla-server rescue --server 42
```

Compare the original and last observed mappings with both Proxmox config views.
Verify the Nebla tags, VMID, MAC, installed disks and volumes before proceeding.
If another operator changed boot fields, resolve the conflict with the VM off and
restore a recognized checkpoint. Keep the guest off if its identity or disk layout
is uncertain. Never detach an installed disk to clear a conflict. Retry exit in Nebla.

If a power request lost its reply before the task ID was recorded, check the node's
task history for that VM and verify the operation is settled and no related task is
running. Only then acknowledge the exact unresolved request, substituting actual values.

```sh
nebla-server rescue --server 42 --ack --session SESSION --action 123 --intent shutdown \
  --actor OPERATOR --reason 'Lost task response' --evidence 'Node task log reference'
```

If the node has already purged a recorded task, confirm completion independently
and include `--upid` with the exact task ID shown by inspection. Never acknowledge
an operation that may still be running. Connection setup failures (595) can retry.
A 596 response can follow transmission and needs evidence.

The command logs the operator and evidence. It cannot issue a VM command, clear a
configuration conflict or finish the session. Retry exit for a fresh inspection.

## Permanently lost VM

Delete can release a lost server after an online cluster inventory with audit
access confirms the VM is absent and the cluster registry independently reports
the VMID free. Incomplete listings or restricted VMID ranges can prevent this
check from succeeding. Delete protection still applies. For permanent
node loss, fence the node and any copies of the VM first. Confirm no tasks remain,
record the inventory evidence, inspect the journal above and run locally.

```sh
nebla-server rescue --server 42 --abandon --session SESSION --action 123 \
  --actor OPERATOR --reason 'Node permanently lost' --evidence 'Fencing record'
```

The command refuses a listed VMID or matching ownership tag.
This audited operation forgets the VM and marks the server missing. It leaves
the disk and seed on the lost node. Delete the missing server separately to
release allocations. Never return the old guest to service. Securely retire
the seed and disks before reconnecting recovered storage.

## Image security releases

Monitor Debian advisories, especially kernel, SSH, filesystem and authentication fixes.
For a security update, review the pinned base image and packages, refresh the complete
package lock from signed indexes, review the diff and archive matching sources. Keep
a snapshot of the package mirror. An unavailable package version must fail the build.
Review changes to seed parsing and optical-only boot separately. Bump the seed protocol
for incompatible changes. Existing sessions retain their original images. Notify
affected operators to arrange a safe exit and fresh entry for security fixes.

1. Run `./rescue/build` twice, compare the outputs, and run `python3 rescue/smoke.py`
   and `python3 rescue/boot_probe.py`. See the [recipe](../rescue/README.md) for the
   expected negative controls. Repeat the real disposable-VM boot, interrupted transition
   and repair tests before approving a release.
2. Choose a new immutable `rescue-vMAJOR.MINOR.PATCH` tag. Update the embedded URL,
   SHA-256, size, protocol and minimum memory, then review and merge the change. The
   initial tag is `rescue-v1.0.0`. Never replace an existing asset.
3. On the reviewed main commit, create and push just that annotated tag. For example,
   `git tag -a rescue-v1.0.0 REVIEWED_SHA -m "Nebla Rescue 1.0.0"`, then
   `git push origin refs/tags/rescue-v1.0.0`. The separate rescue workflow verifies
   the pin, repeatability, smoke boot and disk probes. It publishes the ISO, manifest,
   package list, recipe, Debian source archives, licenses and SHA256SUMS with Latest
   disabled. It does not build a panel image or CLI.
4. Download the published assets to an empty directory, run `sha256sum -c SHA256SUMS`,
   compare the ISO hash and byte count with the reviewed manifest, verify Latest still
   points at a panel release and test cold staging before deploying that panel version.
