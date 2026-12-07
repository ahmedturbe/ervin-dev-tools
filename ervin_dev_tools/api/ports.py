"""Ports: what listens on this computer and who it is (a container, Metro, a dev server…), for the "port 8081 is
already in use" moments. Read only: the panel never kills a process it didn't start."""

from __future__ import annotations

import csv
import io
import re

from ..core import compose, plat
from . import route

WELL_KNOWN = {80: "HTTP", 443: "HTTPS", 3000: "dev server", 5173: "Vite", 8081: "Metro", 8000: "API", 8025: "Mailpit",
              8080: "HTTP / WebSocket", 5432: "Postgres", 3306: "MySQL", 6379: "Redis", 27017: "MongoDB", 1025: "SMTP (Mailpit)",
              9000: "PHP-FPM / MinIO", 4200: "Angular", 19000: "Expo", 5037: "adb server", 5554: "Android emulator", 5555: "adb (emulator / Wi-Fi)"}


def parse_ss(text: str) -> list[dict]:
    """`ss -ltnpH`: State Recv-Q Send-Q Local:Port Peer:Port Process."""
    found = []
    for line in text.splitlines():
        parts = line.split()
        if len(parts) < 5:
            continue
        local = parts[3]
        address, _, port = local.rpartition(":")
        if not port.isdigit():
            continue
        process = re.search(r'users:\(\("([^"]+)",pid=(\d+)', line)
        found.append({"port": int(port), "address": address.strip("[]"), "process": process.group(1) if process else "",
                      "pid": int(process.group(2)) if process else None})
    return found


def parse_lsof(text: str) -> list[dict]:
    """`lsof -nP -iTCP -sTCP:LISTEN -Fpcn`: p<pid>, c<command>, n<address:port> lines."""
    found, pid, command = [], None, ""
    for line in text.splitlines():
        if line.startswith("p"):
            pid = int(line[1:]) if line[1:].isdigit() else None
        elif line.startswith("c"):
            command = line[1:]
        elif line.startswith("n"):
            address, _, port = line[1:].rpartition(":")
            if port.isdigit():
                found.append({"port": int(port), "address": address.strip("[]"), "process": command, "pid": pid})
    return found


def parse_netstat(text: str, names: dict[int, str]) -> list[dict]:
    """Windows `netstat -ano -p TCP` (and TCPv6) LISTENING lines."""
    found = []
    for line in text.splitlines():
        parts = line.split()
        if len(parts) >= 5 and parts[0].upper().startswith("TCP") and parts[3].upper() == "LISTENING":
            address, _, port = parts[1].rpartition(":")
            if port.isdigit() and parts[4].isdigit():
                pid = int(parts[4])
                found.append({"port": int(port), "address": address.strip("[]"), "pid": pid, "process": names.get(pid, "")})
    return found


def container_ports() -> dict[int, str]:
    """Published port → container name, from `docker ps`."""
    if not compose.engine()["ok"]:
        return {}
    result = plat.run(compose.cli() + ["ps", "--format", "{{.Names}}\t{{.Ports}}"], timeout=8)
    mapping = {}
    for line in result.out.splitlines():
        name, _, ports = line.partition("\t")
        for match in re.finditer(r":(\d+)(?:-(\d+))?->", ports):
            first, last = int(match.group(1)), int(match.group(2) or match.group(1))
            for port in range(first, min(last, first + 50) + 1):
                mapping[port] = name
    return mapping


def listening() -> list[dict]:
    if plat.LINUX:
        rows = parse_ss(plat.run(["ss", "-ltnpH"], timeout=6).out)
    elif plat.MAC:
        rows = parse_lsof(plat.run(["lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn"], timeout=10).out)
    elif plat.WINDOWS:
        names = {}
        for row in csv.reader(io.StringIO(plat.run(["tasklist", "/FO", "CSV", "/NH"], timeout=10).out)):
            if len(row) >= 2 and row[1].isdigit():
                names[int(row[1])] = row[0]
        rows = parse_netstat(plat.run(["netstat", "-ano", "-p", "TCP"], timeout=10).out, names)
        rows += parse_netstat(plat.run(["netstat", "-ano", "-p", "TCPv6"], timeout=10).out, names)
    else:
        rows = []
    containers = container_ports()
    merged: dict[int, dict] = {}
    for row in rows:
        entry = merged.setdefault(row["port"], {"port": row["port"], "addresses": [], "process": row["process"], "pid": row["pid"]})
        if row["address"] not in entry["addresses"]:
            entry["addresses"].append(row["address"])
        if not entry["process"] and row["process"]:
            entry["process"], entry["pid"] = row["process"], row["pid"]
    for entry in merged.values():
        entry["container"] = containers.get(entry["port"], "")
        entry["known"] = WELL_KNOWN.get(entry["port"], "")
        entry["local_only"] = all(a in ("127.0.0.1", "::1", "localhost") for a in entry["addresses"])
    return sorted(merged.values(), key=lambda e: e["port"])


@route("GET", "/api/ports")
def ports(_request):
    return {"ports": listening(), "system": plat.SYSTEM}
