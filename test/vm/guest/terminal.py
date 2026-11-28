#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-or-later
"""Runs one command in a session's terminal, as the signed-in user would from the chat app, and prints
what it printed. The terminal is a WebSocket; this speaks just enough of it (no extra packages).

  terminal.py <session id> <command>

The sign-in is the cookie jar adminapi.py keeps in $HOME/.syx-admin. The address is SYNTAXIS_ADMIN_URL
or http://127.0.0.1:8080. Exits non-zero when the terminal cannot be opened or does not answer.
"""
import base64
import http.cookiejar
import os
import socket
import struct
import sys
import time
import urllib.parse

BASE = os.environ.get("SYNTAXIS_ADMIN_URL", "http://127.0.0.1:8080").rstrip("/")
JAR = os.path.join(os.path.expanduser("~"), ".syx-admin", "cookies.txt")


def cookie_header(host):
    jar = http.cookiejar.MozillaCookieJar(JAR)
    jar.load(ignore_discard=True, ignore_expires=True)
    return "; ".join("%s=%s" % (c.name, c.value) for c in jar if c.domain in (host, "." + host))


def send_frame(sock, opcode, payload):
    head = bytes([0x80 | opcode])
    n = len(payload)
    if n < 126:
        head += bytes([0x80 | n])
    elif n < 65536:
        head += bytes([0x80 | 126]) + struct.pack(">H", n)
    else:
        head += bytes([0x80 | 127]) + struct.pack(">Q", n)
    mask = os.urandom(4)
    sock.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(payload)))


def read_exact(sock, n):
    buf = b""
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise EOFError("the terminal closed")
        buf += chunk
    return buf


def read_frame(sock):
    b1, b2 = read_exact(sock, 2)
    n = b2 & 0x7F
    if n == 126:
        n = struct.unpack(">H", read_exact(sock, 2))[0]
    elif n == 127:
        n = struct.unpack(">Q", read_exact(sock, 8))[0]
    return b1 & 0x0F, read_exact(sock, n)


def main(argv):
    if len(argv) != 3:
        print(__doc__)
        return 2
    sid, command = argv[1], argv[2]
    u = urllib.parse.urlparse(BASE)
    host, port = u.hostname, u.port or 80
    sock = socket.create_connection((host, port), timeout=120)
    key = base64.b64encode(os.urandom(16)).decode()
    sock.sendall(("GET /api/sessions/%s/terminal HTTP/1.1\r\nHost: %s:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                  "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nOrigin: %s\r\nCookie: %s\r\n\r\n"
                  % (sid, host, port, key, BASE, cookie_header(host))).encode())
    resp = b""
    while b"\r\n\r\n" not in resp:
        chunk = sock.recv(4096)
        if not chunk:
            break
        resp += chunk
    status = resp.split(b"\r\n", 1)[0].decode(errors="replace")
    if " 101 " not in status:
        print(status, file=sys.stderr)
        return 1
    # the marker is built so that the shell's echo of what was typed does not contain it
    send_frame(sock, 2, ("%s; echo; echo __EN''D__\n" % command).encode())
    out = b""
    deadline = time.time() + 120
    while time.time() < deadline:
        op, data = read_frame(sock)
        if op == 8:
            break
        if op in (1, 2):
            out += data
            if b"\n__END__" in out.replace(b"\r", b"") or out.replace(b"\r", b"").endswith(b"__END__"):
                break
    text = out.decode(errors="replace").replace("\r", "")
    # the typed command is echoed first; what follows it up to the marker is the output
    lines = [l for l in text.split("\n") if "echo __EN" not in l and "__END__" not in l]
    print("\n".join(lines))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
