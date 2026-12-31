"""Use two reviewed local binaries and a disposable, loopback-only Alertmanager.

No access to an existing server, real alerts, or personal push settings.
Run only on a trusted, single-user test host. The temporary local API has no auth.
"""
from argparse import ArgumentParser
from contextlib import closing, contextmanager, ExitStack
from datetime import datetime, timedelta, timezone
from hashlib import sha256
from http.client import HTTPConnection
import json
import os
from pathlib import Path
from queue import Empty, Queue
import secrets
import socket
import subprocess
from tempfile import TemporaryDirectory
from threading import Thread
import time

HERE = Path(__file__).resolve().parent
FIXTURE_DIGEST = "1ffc7771e6b72fa32b056a37e96eaa194db8cef9322a256c4a2c0fa3d0f19be0"


@contextmanager
def child(argv, work, output=False):
    env = dict(HOME=str(work), TMPDIR=str(work), PATH="/usr/bin:/bin")
    proc = subprocess.Popen(argv, cwd=work, env=env, stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE if output else subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL, text=True, encoding="utf-8")
    try:
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
        if proc.stdout:
            proc.stdout.close()


def local_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def request(port, items=None):
    with closing(HTTPConnection("127.0.0.1", port, timeout=2)) as c:
        if items is None:
            c.request("GET", "/-/ready")
        else:
            c.request("POST", "/api/v2/alerts", json.dumps(items), {"Content-Type": "application/json"})
        with c.getresponse() as response:
            return response.status


def until_ready(am, port):
    for _ in range(100):
        if am.poll() is not None:
            raise SystemExit("Alertmanager stopped. Check the binary and example configuration.")
        try:
            if request(port) == 200 and am.poll() is None:
                return
        except OSError:
            pass
        time.sleep(.1)
    raise SystemExit("Local Alertmanager did not become ready.")


def original_config():
    # Refuse a locally edited route or destination, including extra receivers.
    path = HERE / "alertmanager-preview.yml"
    if path.is_symlink() or not path.is_file() or path.stat().st_size > 8192:
        raise SystemExit("Use the unmodified local lab configuration from this version.")
    raw = path.read_bytes().replace(b"\r\n", b"\n")
    if sha256(raw).hexdigest() != FIXTURE_DIGEST:
        raise SystemExit("Configuration has changed. Please restore the original lab file.")
    return raw.decode("utf-8")


def demo(bridge, manager, limit):
    template = original_config()
    with TemporaryDirectory(prefix="batch-lab-") as root, ExitStack() as stack:
        work = Path(root)
        config = work / ".alertmanager-wxpusher"
        config.mkdir(mode=0o700)
        bearer = config / "bearer"
        bearer.write_text(secrets.token_hex(24), encoding="ascii")
        bearer.chmod(0o600)
        port = local_port()
        template = template.replace("127.0.0.1:19187", f"127.0.0.1:{port}")
        if limit:
            template = template.replace("max_alerts: 0", "max_alerts: 1")
        (config / "lab.yml").write_text(template, encoding="utf-8")

        proc = stack.enter_context(child(
            [bridge, "-source", "alertmanager", "-listen", "-port", str(port), "-alias", "演练"],
            work, output=True))
        out = Queue()

        def read_lines():
            for line in proc.stdout:
                out.put(line.rstrip())

        Thread(target=read_lines, daemon=True).start()

        def expect(value):
            try:
                got = out.get(timeout=14)
            except Empty:
                raise SystemExit("Preview timed out. Check versions, authentication and the local ports.")
            if got != "本地预览 " + value or proc.poll() is not None:
                raise SystemExit("Unexpected adapter response. Check the selected binaries and fixture.")
            print(got, flush=True)

        expect(f"· http://127.0.0.1:{port}/alertmanager")
        web = local_port()
        am = stack.enter_context(child(
            [manager, "--cluster.listen-address=", f"--web.listen-address=127.0.0.1:{web}",
             f"--web.external-url=http://127.0.0.1:{web}/", "--config.file=lab.yml",
             "--storage.path=./lab-data"], config))
        until_ready(am, web)
        # Alertmanager may flush immediately when startsAt is older than
        # group_wait. Give both fresh alerts a full grouping window.
        start = datetime.now(timezone.utc)

        def sample(instance, seconds, name="LocalBatchDemo"):
            end = datetime.now(timezone.utc) + timedelta(seconds=seconds)
            return {"labels": {"alertname": name, "instance": instance},
                    "annotations": {"summary": "synthetic detail stays local"},
                    "startsAt": start.isoformat(), "endsAt": end.isoformat()}

        def submit(*alerts):
            if am.poll() is not None or request(web, alerts) != 200:
                raise SystemExit("Synthetic alerts were not accepted by the local lab.")

        submit(sample("one", 180), sample("two", 180), sample("ignored", 180, "OtherDemo"))
        if limit:
            expect("【演练】已截断 1 条，当前可见触发 1 条，恢复 0 条。")
            return
        expect("【演练】触发 2 条，恢复 0 条。")
        submit(sample("one", -0.1))
        expect("【演练】触发 1 条，恢复 1 条。")
        submit(sample("two", -0.1))
        expect("【演练】本组恢复 1 条。")


if __name__ == "__main__":
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("bridge", type=Path, help="path to the adapter built from this source")
    parser.add_argument("alertmanager", type=Path, help="path to a verified Alertmanager binary")
    parser.add_argument("--truncate", action="store_true", help="show only one alert in the webhook")
    args = parser.parse_args()
    if os.name != "posix" or os.geteuid() == 0:
        parser.error("Use an unprivileged test account on Linux or macOS.")
    demo(args.bridge.resolve(strict=True), args.alertmanager.resolve(strict=True), args.truncate)
