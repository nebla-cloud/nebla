#!/usr/bin/python3
"""Apply a v1 optical rescue seed. Treat every field as data."""
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def run(*args, **kwargs):
    return subprocess.run(args, check=True, text=True, **kwargs)


def require(condition):
    if not condition:
        raise ValueError("invalid seed")


def read_seed():
    devices = []
    for dev in Path("/dev").glob("sr[0-9]*"):
        try:
            with dev.open("rb", buffering=0) as stream:
                stream.seek(32808)
                if stream.read(32).rstrip() == b"NEBLARESCUE":
                    devices.append(dev)
        except OSError:
            continue
    require(len(devices) == 1)
    mount = Path("/run/seed")
    mount.mkdir()
    run("mount", "-t", "iso9660", "-o", "ro,nodev,nosuid,noexec,norock", devices[0], mount)
    try:
        with (mount / "seed.jsn").open("rb") as stream:
            data = stream.read(65537)
        require(len(data) <= 65536)
        return json.loads(data)
    finally:
        run("umount", mount)


def validate(seed):
    require(set(seed) == {"version", "password_hash", "keys", "interfaces", "dns"})
    require(type(seed["version"]) is int and seed["version"] == 1)
    require(re.fullmatch(r"\$y\$j9T\$[./A-Za-z0-9]{22}\$[./A-Za-z0-9]{43}", seed["password_hash"]))
    require(isinstance(seed["keys"], list))
    for key in seed["keys"]:
        require(re.fullmatch(r"(ssh-(ed25519|rsa)|ecdsa-sha2-nistp(256|384|521)) [A-Za-z0-9+/]+=*", key))
        run("ssh-keygen", "-lf", "-", input=key + "\n", capture_output=True)
    require(isinstance(seed["dns"], list))
    for addr in seed["dns"]:
        require(isinstance(addr, str) and "%" not in addr)
        ipaddress.ip_address(addr)
    require(isinstance(seed["interfaces"], list))
    seen = set()
    routes = set()
    for nic in seed["interfaces"]:
        require(set(nic) == {"mac", "mtu", "addresses", "gateways"})
        mac = nic["mac"]
        require(re.fullmatch(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}", mac) and mac not in seen)
        seen.add(mac)
        require(type(nic["mtu"]) is int and 1280 <= nic["mtu"] <= 65535)
        require(isinstance(nic["addresses"], list) and isinstance(nic["gateways"], list))
        for addr in nic["addresses"]:
            require("/" in addr and "%" not in addr)
            ipaddress.ip_interface(addr)
        for addr in nic["gateways"]:
            require(isinstance(addr, str) and "%" not in addr)
            family = ipaddress.ip_address(addr).version
            require(family not in routes)
            routes.add(family)


def network(seed):
    Path("/etc/resolv.conf").write_text("".join("nameserver " + a + "\n" for a in seed["dns"]))
    for nic in seed["interfaces"]:
        try:
            dev = next(p.name for p in Path("/sys/class/net").iterdir()
                       if (p / "address").read_text().strip() == nic["mac"])
            Path(f"/proc/sys/net/ipv6/conf/{dev}/accept_ra").write_text("0")
            run("ip", "link", "set", dev, "mtu", str(nic["mtu"]), "up")
            for addr in nic["addresses"]:
                run("ip", "addr", "add", addr, "dev", dev)
            for gw in nic["gateways"]:
                run("ip", "route", "add", "default", "via", gw, "dev", dev, "onlink")
        except (StopIteration, OSError, subprocess.CalledProcessError):
            print("Network configuration incomplete for", nic["mac"])


def main():
    os.umask(0o077)
    seed = read_seed()
    validate(seed)
    run("chpasswd", "-e", input="root:" + seed["password_hash"] + "\n")
    issue = "Nebla rescue v1 | console login: root\n"
    Path("/etc/issue").write_text(issue)
    network(seed)
    if seed["keys"]:
        ssh = Path("/root/.ssh")
        ssh.mkdir()
        (ssh / "authorized_keys").write_text("\n".join(seed["keys"]) + "\n")
        host = "/run/hostkey"
        run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", host)
        fingerprint = run("ssh-keygen", "-lf", host + ".pub", capture_output=True).stdout.split()[1]
        run("/usr/sbin/sshd", "-f", "/dev/null", "-h", host,
            "-oAuthenticationMethods=publickey", "-oPasswordAuthentication=no",
            "-oKbdInteractiveAuthentication=no", "-oPermitRootLogin=prohibit-password")
        Path("/etc/issue").write_text(issue + "SSH Ed25519 " + fingerprint + "\n")


if __name__ == "__main__":
    try:
        main()
    except Exception:
        # Console diagnostics must never include untrusted seed values.
        sys.exit("Rescue setup incomplete. Check the seed and console login status.")
