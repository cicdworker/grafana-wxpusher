"""Optional helper for writing a single local secret on Linux or macOS."""
import getpass
import os
from pathlib import Path
import re
import stat
import sys
import warnings


def create(name, source="grafana"):
    if os.name != "posix" or source not in ("grafana", "alertmanager") or name not in ("bearer", "spt"):
        raise SystemExit("Usage: python3 -I save_secret.py bearer|spt [grafana|alertmanager]")
    home = Path.home()
    if not home.is_absolute():
        raise SystemExit("Check your home directory.")
    directory = home / f".{source}-wxpusher"
    directory.mkdir(mode=0o700, exist_ok=True)
    folder = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        info = os.fstat(folder)
        if info.st_uid != os.geteuid() or stat.S_IMODE(info.st_mode) != 0o700:
            raise SystemExit("Use a private directory owned by this user with mode 700.")
        with warnings.catch_warnings():
            warnings.simplefilter("error", getpass.GetPassWarning)
            value = getpass.getpass(name + " (hidden): ")
        if name == "bearer":
            ok = re.fullmatch(r"[A-Za-z0-9_-]{32,128}", value) and not value.startswith("SPT_")
        else:
            ok = re.fullmatch(r"SPT_[A-Za-z0-9_-]+", value) and len(value) <= 4096
        if not ok:
            raise SystemExit("Check the format of the value.")
        fd = os.open(name, os.O_CREAT | os.O_EXCL | os.O_WRONLY | os.O_NOFOLLOW,
                     0o600, dir_fd=folder)
        with os.fdopen(fd, "w", encoding="ascii") as stream:
            stream.write(value)
    finally:
        os.close(folder)


if __name__ == "__main__":
    try:
        if len(sys.argv) not in (2, 3):
            raise SystemExit("Usage: python3 -I save_secret.py bearer|spt [grafana|alertmanager]")
        create(*sys.argv[1:])
    except FileExistsError:
        raise SystemExit("Already configured. No overwrite.")
    except (OSError, EOFError, getpass.GetPassWarning):
        raise SystemExit("Use a private terminal and check file permissions.")
