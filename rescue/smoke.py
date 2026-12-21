#!/usr/bin/env python3
"""Local, disposable QEMU proof. Never connects to a hypervisor API."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import select
import socket
import subprocess
import tempfile
import time

HERE = Path(__file__).resolve().parent
ISO = HERE / "out/rescue.iso"


def wait_for(vm, marker, timeout=60):
    deadline = time.monotonic() + timeout
    output = b""
    while time.monotonic() < deadline:
        if not select.select([vm.stdout], [], [], 1)[0]:
            continue
        chunk = os.read(vm.stdout.fileno(), 4096)
        if not chunk:
            break
        output = (output + chunk)[-8192:]
        if marker in output:
            return
    raise RuntimeError(f"Guest did not reach {marker!r}")


def fixtures(directory):
    password = secrets.token_hex(16)
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", "key"],
                   cwd=directory, check=True)
    seed = {
        "version": 1,
        "keys": [" ".join((directory / "key.pub").read_text().split()[:2])],
        "interfaces": [{"mac": "52:54:00:12:34:56", "mtu": 1500,
                        "addresses": ["10.0.2.15/24", "fec0::15/64"],
                        "gateways": ["10.0.2.2", "fec0::2"]}],
        "dns": ["10.0.2.3"],
    }
    media = directory / "media"
    media.mkdir()
    (media / "input").write_text(json.dumps(seed))
    # Mount only the public portion. Password goes through stdin, never argv.
    image = (HERE / "base-image").read_text().strip()
    subprocess.run(["docker", "run", "--rm", "-i", "--platform", "linux/amd64",
                    "-v", f"{media}:/media", image, "sh", "-ec", """
        read -r password
        apt-get update -qq
        apt-get install -qq --no-install-recommends whois xorriso jq >/dev/null
        hash=$(printf '%s\\n' "$password" | mkpasswd -m yescrypt -s)
        jq --arg h "$hash" '.password_hash=$h' /media/input > /seed.jsn
        xorriso -as mkisofs -quiet -V NEBLARESCUE -o /media/seed.iso /seed.jsn
        xorriso -as mkisofs -quiet -V cidata -o /media/normal.iso /etc/issue
    """], input=password + "\n", text=True, check=True)
    return password


def check(directory):
    password = fixtures(directory)
    # Bootable MBR prints S on the debug port, then loops.
    sentinel = bytes.fromhex("b053e6e9ebfe").ljust(510, b"\0") + b"\x55\xaa"
    disk = directory / "disk.raw"
    disk.write_bytes(sentinel.ljust(1024 * 1024, b"\0"))
    digest = hashlib.sha256(disk.read_bytes()).digest()
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    args = [
        "qemu-system-x86_64", "-machine", "pc", "-accel", "tcg", "-cpu", "max",
        "-m", "256", "-display", "none", "-serial", "stdio", "-no-reboot",
        "-boot", "strict=on", "-debugcon", "file:boot.log",
        "-monitor", "unix:monitor,server=on,wait=off",
        "-device", "ich9-ahci,id=sata",
        "-drive", "file=disk.raw,format=raw,if=virtio",
        "-drive", "file=media/normal.iso,media=cdrom,index=2,if=ide",
        "-drive", f"file={ISO},id=live,media=cdrom,if=none",
        "-device", "ide-cd,drive=live,bus=sata.0,bootindex=1",
        "-drive", "file=media/seed.iso,id=seed,media=cdrom,if=none",
        "-device", "ide-cd,drive=seed,bus=sata.1",
        "-nic", f"user,restrict=on,model=virtio-net-pci,mac=52:54:00:12:34:56,hostfwd=tcp:127.0.0.1:{port}-:22",
    ]
    start = time.monotonic()
    with subprocess.Popen(args, cwd=directory, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE) as vm:
        try:
            wait_for(vm, b"rescue login:")
            print(f"Login prompt after {time.monotonic() - start:.1f}s")
            vm.stdin.write(b"root\n")
            vm.stdin.flush()
            wait_for(vm, b"Password:")
            vm.stdin.write(password.encode() + b"\n")
            vm.stdin.flush()
            wait_for(vm, b"# ")
            vm.stdin.write(b"ip -br a | grep -q '10.0.2.15/24.*fec0::15/64' && "
                           b"pidof sshd && echo rescue-$(id -u)-ready\n")
            vm.stdin.flush()
            wait_for(vm, b"rescue-0-ready")
            ssh = ["ssh", "-F", "/dev/null", "-o", "BatchMode=yes",
                   "-o", "UserKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=no",
                   "-o", "IdentitiesOnly=yes", "-i", str(directory / "key"), "-p", str(port)]
            target = ["root@127.0.0.1", "id -u"]
            if subprocess.check_output(ssh + target, timeout=20).strip() != b"0":
                raise RuntimeError("SSH key login failed")
            refused = subprocess.run(ssh + ["-o", "PreferredAuthentications=password"] + target,
                                     capture_output=True, timeout=20)
            if refused.returncode != 255 or b"Permission denied (publickey)" not in refused.stderr:
                raise RuntimeError("SSH must offer only public key authentication")
            with socket.socket(socket.AF_UNIX) as monitor:
                monitor.connect(str(directory / "monitor"))
                monitor.sendall(b"system_powerdown\n")
                if vm.wait(timeout=20) != 0:
                    raise RuntimeError("Guest failed to shut down")
        finally:
            if vm.poll() is None:
                vm.kill()
    if (directory / "boot.log").read_bytes() or hashlib.sha256(disk.read_bytes()).digest() != digest:
        raise RuntimeError("Sentinel booted or disk changed")
    print("Console, static addresses, SSH key login, password refusal, ACPI and disk checks passed")


if __name__ == "__main__":
    if not ISO.is_file():
        raise SystemExit("Run rescue/build first")
    with tempfile.TemporaryDirectory(prefix="rescue-test-") as tmp:
        check(Path(tmp).resolve())
