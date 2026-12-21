# Nebla rescue image

Use the [release process](../docs/rescue-operations.md#image-security-releases) for amd64 SeaBIOS.
An absent boot device can leave SeaBIOS free to start the installed OS.
The probe below demonstrates this. The image proof passed on PVE 9.2.32
with the optical drive present and verified. PVE 8 remains untested.

On PVE 9.2.32 attach the CDs while stopped, then set the boot order in a
separate update. Combining both can leave the installed disk first. Verify
the exact order and device bindings before every start. Removing the only
boot device clears the order and permits disk boot. Never start between
removal and verified restoration of the prior settings, including legacy
bootdisk. Do not change boot devices outside the rescue workflow.

## Build and test

Run from the repository root with Docker supporting linux/amd64, Python 3.10+,
ssh-keygen and qemu-system-x86_64 with SeaBIOS. The boot probe also needs
xorriso on PATH.

```sh
./rescue/build
python3 rescue/smoke.py
python3 rescue/boot_probe.py
```

The unprivileged build uses a digest-pinned Debian 12 base and Debian's
signed package indexes. It compares the complete installed package list
against packages.lock and stops on drift. Compare out/packages.actual with
the lock before updating. The install and source scripts pin signed Debian
snapshots. Collect exact source versions including Built-Using and Static-Built-Using
entries. Source verification requires the Linux kernel source descriptor. Rebuild twice and
compare SHA-256 before considering an artifact for release. Output stays in
rescue/out/. The worker pins each release in internal/servers/rescue-image.json.

The recipe builds an optical-only initramfs, a read-only SquashFS root and a
RAM overlay. No systemd, udev daemon, cloud-init, automated array assembly,
LVM activation, resume or swap. Use lsblk to identify disks. Activate needed
volumes manually. All attached disks remain writable. Unmount and sync before
shutdown. Repair tools include e2fsprogs, XFS, Btrfs, mdadm, LVM and cryptsetup.
No guarantee that a given repair fits the RAM required just to log in.

The smoke test creates one ephemeral password and key pair. It tests a SATA
live CD, SATA configuration CD and IDE cidata together, root login, static
addresses, SSH key login, SSH password refusal, ACPI poweroff and unchanged sentinel bytes. It uses
an isolated QEMU user network. The separate boot probe uses a VirtIO SCSI
disk, IDE cidata, SATA optical devices and boot index 100 as observed on the
test host. Its missing-drive and non-strict cases are negative controls.
It intentionally returns
1 if firmware reaches the disk under any tested failure. Each negative case
is time bounded. A silent sentinel alone cannot prove safe boot.

## Seed protocol v1

Generate a plain ISO9660 volume named NEBLARESCUE with one file SEED.JSN
(8.3 so Rock Ridge is unnecessary). UTF-8 JSON, at most 65536 bytes. Example
structure with deliberately invalid placeholder credentials:

```json
{
  "version": 1,
  "password_hash": "<yescrypt verifier>",
  "keys": ["ssh-ed25519 <base64 public key>"],
  "interfaces": [{
    "mac": "52:54:00:12:34:56",
    "mtu": 1500,
    "addresses": ["192.0.2.10/24", "2001:db8::10/64"],
    "gateways": ["192.0.2.1", "2001:db8::1"]
  }],
  "dns": ["192.0.2.53"]
}
```

All fields required. Empty lists are valid. Use a fresh high-entropy console
password with a Debian yescrypt verifier ($y$j9T$, 22-character salt, 43-character
hash). Keep the seed private. Do not supply plaintext, private keys, user-data
or commands. Keys use OpenSSH public type and blob only, without comments or
options. Supported types are Ed25519, RSA and NIST ECDSA. Empty keys disable
SSH. The SSH host key changes on each boot. Verify it against the console.

Use lowercase unique MACs, MTUs from 1280 to 65535 and CIDR addresses including
any floating aliases. Supply at most one default gateway per family across
all interfaces. Private NICs use an empty gateways list. A missing interface
does not prevent local login. Missing, ambiguous or invalid seed leaves root
locked. Console passwords remain usable until the rescue session ends.
