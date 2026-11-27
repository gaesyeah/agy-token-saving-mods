#!/usr/bin/env python3
"""Minimal stdlib PTY bridge between the Node supervisor and agy."""

import fcntl
import json
import os
import pty
import select
import signal
import struct
import sys
import termios


def set_winsize(fd: int, cols: int, rows: int) -> None:
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))


def main() -> int:
    if "--" not in sys.argv:
        sys.stderr.write("usage: pty-bridge.py <cols> <rows> -- <cmd...>\n")
        return 2
    sep = sys.argv.index("--")
    cols = int(sys.argv[1]) if sep > 1 else 80
    rows = int(sys.argv[2]) if sep > 2 else 24
    cmd = sys.argv[sep + 1 :]
    if not cmd:
        return 2

    pid, master_fd = pty.fork()
    if pid == 0:
        os.execvp(cmd[0], cmd)
        return 127

    try:
        set_winsize(master_fd, cols, rows)
    except OSError:
        pass

    os.set_blocking(master_fd, False)
    ctl_fd = 3
    has_ctl = False
    try:
        os.fstat(ctl_fd)
        os.set_blocking(ctl_fd, False)
        has_ctl = True
    except OSError:
        ctl_fd = -1

    stdin_open = True
    ctl_buf = b""

    def forward_sig(_signum, _frame):
        try:
            os.kill(pid, signal.SIGTERM)
        except OSError:
            pass

    signal.signal(signal.SIGTERM, forward_sig)

    while True:
        rlist = [master_fd]
        if stdin_open:
            rlist.append(0)
        if has_ctl:
            rlist.append(ctl_fd)

        try:
            readable, _, _ = select.select(rlist, [], [], 0.25)
        except InterruptedError:
            continue

        if 0 in readable:
            try:
                data = os.read(0, 8192)
                if not data:
                    stdin_open = False
                else:
                    os.write(master_fd, data)
            except OSError:
                stdin_open = False

        if has_ctl and ctl_fd in readable:
            try:
                c = os.read(ctl_fd, 4096)
                if not c:
                    has_ctl = False
                else:
                    ctl_buf += c
                    while b"\n" in ctl_buf:
                        line, ctl_buf = ctl_buf.split(b"\n", 1)
                        try:
                            msg = json.loads(line.decode("utf-8"))
                            if "resize" in msg:
                                nc, nr = int(msg["resize"][0]), int(msg["resize"][1])
                                set_winsize(master_fd, nc, nr)
                                os.kill(pid, signal.SIGWINCH)
                        except Exception:
                            pass
            except OSError:
                has_ctl = False

        if master_fd in readable:
            try:
                out = os.read(master_fd, 16384)
                if not out:
                    break
                os.write(1, out)
            except OSError:
                break

        try:
            wpid, status = os.waitpid(pid, os.WNOHANG)
            if wpid == pid:
                # Drain any trailing output.
                while True:
                    try:
                        out = os.read(master_fd, 16384)
                        if not out:
                            break
                        os.write(1, out)
                    except OSError:
                        break
                os.close(master_fd)
                if os.WIFEXITED(status):
                    return os.WEXITSTATUS(status)
                if os.WIFSIGNALED(status):
                    return 128 + os.WTERMSIG(status)
                return 0
        except ChildProcessError:
            break

    try:
        os.close(master_fd)
    except OSError:
        pass
    try:
        _, status = os.waitpid(pid, 0)
        if os.WIFEXITED(status):
            return os.WEXITSTATUS(status)
    except ChildProcessError:
        pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
