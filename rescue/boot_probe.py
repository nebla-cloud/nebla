#!/usr/bin/env python3
"""Demonstrate why SeaBIOS boot ordering alone is insufficient.

Exit 1 if any negative case reaches the sentinel. This is a safety probe,
not a substitute for inspecting a real PVE VM's generated QEMU command.
"""
from pathlib import Path
import subprocess
import tempfile
import time


def probe(directory, case, strict):
    args = [
        "qemu-system-x86_64", "-machine", "pc", "-accel", "tcg", "-m", "256",
        "-display", "none", "-nic", "none", "-debugcon", "file:result",
        "-device", "ich9-ahci,id=sata",
        "-device", "virtio-scsi-pci,id=scsihw0",
        "-drive", "file=disk.raw,format=raw,if=none,id=d",
        "-device", "scsi-hd,bus=scsihw0.0,drive=d" + (",bootindex=100" if case == "control" else ""),
        "-drive", "file=normal.iso,media=cdrom,index=2,if=ide",
    ]
    # Like the PVE fixture, retain a second, unindexed SATA seed drive.
    args += ["-drive", "media=cdrom,id=seed,if=none,file=normal.iso",
             "-device", "ide-cd,drive=seed,bus=sata.1"]
    if strict:
        args += ["-boot", "menu=on,strict=on,reboot-timeout=1000"]
    if case not in ("absent", "control"):
        medium = "" if case == "empty" else ",file=" + case + ".iso"
        args += ["-drive", "media=cdrom,id=c,if=none" + medium,
                 "-device", "ide-cd,drive=c,bus=sata.0,bootindex=100"]
    result = directory / "result"
    result.unlink(missing_ok=True)
    with subprocess.Popen(args, cwd=directory) as vm:
        try:
            deadline = time.monotonic() + 8
            while time.monotonic() < deadline:
                if vm.poll() is not None:
                    raise RuntimeError("QEMU exited before the observation window ended")
                if result.exists() and result.read_bytes() == b"S":
                    return True
                time.sleep(0.1)
            return False
        finally:
            if vm.poll() is None:
                vm.terminate()


def main(directory):
    # Bootable MBR writes S to the QEMU debug port and then loops.
    code = bytes.fromhex("b053e6e9ebfe").ljust(510, b"\0") + b"\x55\xaa"
    (directory / "disk.raw").write_bytes(code.ljust(1024 * 1024, b"\0"))
    (directory / "corrupt.iso").write_bytes(bytes(1024 * 1024))
    subprocess.run(["xorriso", "-as", "mkisofs", "-quiet", "-V", "cidata",
                    "-o", "normal.iso", "corrupt.iso"], cwd=directory, check=True)
    if not probe(directory, "control", True):
        raise RuntimeError("Positive control did not boot")
    failures = 0
    for case, strict in [("corrupt", True), ("normal", True), ("empty", True),
                         ("absent", True), ("empty", False)]:
        booted = probe(directory, case, strict)
        print(case, "strict" if strict else "default",
              "DISK BOOTED" if booted else "no disk boot observed", flush=True)
        failures += int(booted)
    return int(failures > 0)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="rescue-test-") as tmp:
        raise SystemExit(main(Path(tmp)))
