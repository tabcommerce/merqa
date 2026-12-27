"""One systemd invocation per maintenance intent or timer tick. No web listener."""

import fcntl
import hashlib
import json
import os
import re
import resource
import secrets
import shutil
import stat
import subprocess as sp
import tempfile
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from pathlib import Path

ORIGIN = "https://downloads.merqa.app"
BUSY = {"checking", "downloading", "backup", "migrating", "starting"}


class Failure(Exception):
    """Only these local codes may be copied to the public status snapshot."""


def atomic(path, content, mode=0o600):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(content)
        os.fchmod(f.fileno(), mode)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    sync_directory(path.parent)


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def version(value):
    m = re.fullmatch(
        r"v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:-rc\.([0-9]{1,8}))?",
        value,
    )
    if not m:
        raise Failure("invalid_release")
    major, minor, patch, rc = m.groups()
    return int(major), int(minor), int(patch), rc is None, int(rc or 0)


def download(name, dest, limit):
    # Only the local administrator can configure a loopback rehearsal.
    base = os.environ.get("MERQA_UPDATE_MIRROR", ORIGIN)
    if base != ORIGIN and not re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", base):
        raise Failure("invalid_release")

    def bound():
        resource.setrlimit(resource.RLIMIT_FSIZE, (limit, limit))

    result = sp.run(
        [
            "curl",
            "-q",
            "-fsS",
            "--max-time",
            "600" if limit > 65536 else "20",
            "--connect-timeout",
            "8",
            "--max-filesize",
            str(limit),
            "-o",
            dest,
            "-w",
            "%{http_code}",
            base + "/" + name,
        ],
        stdout=sp.PIPE,
        preexec_fn=bound,
        check=False,
    )
    if result.returncode or result.stdout != b"200":
        raise Failure("unavailable")


def sha256(path):
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def verify(path, public):
    if sp.run(
        [
            "openssl",
            "dgst",
            "-sha256",
            "-verify",
            public,
            "-signature",
            str(path) + ".sig",
            path,
        ],
        stdout=sp.DEVNULL,
        stderr=sp.DEVNULL,
        check=False,
    ).returncode:
        raise Failure("invalid_release")


class Worker:
    def __init__(self, root, current, target, install, recover):
        self.root = root
        self.current = current
        self.target = target
        self.install = install
        self.recover = recover
        self.state = root / "state.json"
        self.request = root / "inbox/request"
        self.fetch = download
        self.now = lambda: datetime.now(timezone.utc)

    @contextmanager
    def lock(self):
        d = os.open(self.root, os.O_RDONLY)
        try:
            fcntl.flock(d, fcntl.LOCK_EX)
            yield
        finally:
            os.close(d)

    def initialize(self):
        self.request.parent.mkdir(mode=0o700, exist_ok=True)
        with self.lock():
            if self.state.exists():
                self.s = json.loads(self.state.read_text())
                if (
                    self.s["current"] != self.current
                    and self.s["phase"] not in BUSY
                    and self.s["error"] != "recovery_failed"
                ):
                    self.save(
                        current=self.current,
                        latest="",
                        scheduled_at="",
                        phase="idle",
                        notes="",
                        security=False,
                        error="",
                        checked_at="",
                    )
                return
            self.s = {
                "history": [],
                "checks": True,
                "automatic": False,
                "latest": "",
                "current": self.current,
                "phase": "idle",
                "scheduled_at": "",
                "checked_at": "",
                "notes": "",
                "security": False,
                "error": "",
            }
            self.save()

    def save(self, **values):
        self.s.update(values, revision=secrets.token_hex(16))
        atomic(self.state, json.dumps(self.s).encode(), 0o644)

    def progress(self, phase):
        with self.lock():
            self.save(phase=phase)

    def read_request(self):
        try:
            info = self.request.lstat()
        except FileNotFoundError:
            return None
        try:
            if not stat.S_ISREG(info.st_mode) or info.st_size > 2048:
                return {}
            fd = os.open(self.request, os.O_NOFOLLOW | os.O_NONBLOCK | os.O_RDONLY)
            try:
                if not stat.S_ISREG(os.fstat(fd).st_mode):
                    return {}
                cmd = json.loads(os.read(fd, 2049))
                if (
                    isinstance(cmd, dict)
                    and cmd.pop("revision", None) == self.s["revision"]
                ):
                    return cmd
            finally:
                os.close(fd)
        except (OSError, ValueError, RecursionError):
            pass
        return {}

    def offer(self):
        with tempfile.TemporaryDirectory(dir=self.root) as d:
            file = Path(d) / "updates.json"
            self.fetch(file.name, file, 65536)
            self.fetch(file.name + ".sig", Path(str(file) + ".sig"), 1024)
            verify(file, self.root / "public.pem")
            data = json.loads(file.read_bytes())
        v = data["version"]
        offered = version(v)
        current = version(self.current)
        if (
            not isinstance(data["notes"], str)
            or len(data["notes"]) > 6000
            or type(data["security"]) is not bool
            or not self.now().timestamp()
            < data["expires"]
            <= self.now().timestamp() + 93 * 86400
        ):
            raise Failure("invalid_release")
        if offered <= current or (current[3] and not offered[3]):
            return {}
        digest = data["targets"].get(self.target, "")
        if not re.fullmatch("[0-9a-f]{64}", digest) or current < version(
            data.get("minimum", "0.0.0")
        ):
            raise Failure("incompatible")
        return {
            "version": v,
            "notes": data["notes"],
            "security": data["security"],
            "digest": digest,
        }

    def claim(self, cmd):
        s = self.s
        # Preserve the recovery record until a local administrator has
        # restored the store. A successful check must not mask a failed rollback.
        if s["error"] == "recovery_failed":
            return
        now = self.now()
        if cmd is None:
            if s["phase"] == "scheduled":
                if datetime.fromisoformat(s["scheduled_at"]) > now:
                    return
                return "install"
            if (
                not s["checks"]
                or s["checked_at"]
                and datetime.fromisoformat(s["checked_at"]) + timedelta(hours=12) > now
            ):
                return
            return "background"
        if s["phase"] == "scheduled":
            if cmd == {"action": "cancel"}:
                self.save(phase="idle", scheduled_at="", error="")
            return
        if cmd == {"action": "check"}:
            return "check"
        if cmd.get("action") == "preferences" and set(cmd) == {
            "action",
            "checks",
            "automatic",
        }:
            checks, auto = cmd["checks"], cmd["automatic"]
            if type(checks) is bool and type(auto) is bool and (checks or not auto):
                self.save(
                    checks=checks,
                    automatic=auto,
                    checked_at="" if checks and not s["checks"] else s["checked_at"],
                )
            return
        if not s["latest"] or cmd.get("version") != s["latest"]:
            return
        if cmd.get("action") == "install" and set(cmd) == {"action", "version"}:
            return "install"
        if cmd.get("action") == "schedule" and set(cmd) == {
            "action",
            "version",
            "scheduled_at",
        }:
            try:
                when = datetime.fromisoformat(
                    cmd["scheduled_at"].replace("Z", "+00:00")
                ).astimezone(timezone.utc)
            except (AttributeError, ValueError, OverflowError):
                return
            if now < when <= now + timedelta(days=366):
                self.save(phase="scheduled", scheduled_at=when.isoformat(), error="")
            else:
                self.save(phase="failed", error="stale")

    def tick(self):
        with self.lock():
            self.s = json.loads(self.state.read_text())
            s = self.s
            interrupted = s["phase"] in BUSY
            if not interrupted:
                cmd = self.read_request()
                action = self.claim(cmd)
                if action:
                    self.save(
                        phase="checking" if action != "install" else "downloading",
                        scheduled_at="",
                        error="",
                        checked_at=self.now().isoformat(),
                    )
                if cmd is not None:
                    try:
                        self.request.unlink(missing_ok=True)
                    except IsADirectoryError:
                        # Quarantine without following paths supplied by the store.
                        self.request.rename(
                            self.root / ("invalid-" + secrets.token_hex(8))
                        )
                if not action:
                    return
        if interrupted:
            return self.failed("interrupted")
        try:
            release = self.offer()
            if action == "install":
                if (
                    not release
                    or release["version"] != s["latest"]
                    or release["digest"] != s["digest"]
                ):
                    raise Failure("stale")
            else:
                auto = (
                    action == "background"
                    and s["automatic"]
                    and release.get("security")
                    and s.get("blocked") != release["version"]
                )
                with self.lock():
                    self.save(
                        phase="downloading" if auto else "idle",
                        latest=release.get("version", ""),
                        digest=release.get("digest", ""),
                        security=release.get("security", False),
                        notes=release.get("notes", ""),
                    )
                if not auto:
                    return
            self.install(release, self.progress)
        except Failure as e:
            return self.failed(str(e))
        except (Exception, SystemExit) as exc:  # noqa: BLE001 - always resolve interrupted maintenance, redact details
            print("Update stopped during", s["phase"], type(exc).__name__, flush=True)
            return self.failed(
                "invalid_release" if s["phase"] == "checking" else "upgrade_failed"
            )
        self.finish("succeeded", "")

    def retry_recovery(self):
        # Host CLI only, under the same outer install lock as the timer.
        # Never allow a remote request or a timer to clear recovery_failed.
        if self.s["error"] != "recovery_failed" or not self.s["latest"]:
            raise SystemExit("No failed update recovery to retry")
        phase = self.recover()
        if phase not in ("succeeded", "rolled_back"):
            raise SystemExit("Check the release and database before retrying")
        self.finish(phase, "" if phase == "succeeded" else "upgrade_failed")

    def failed(self, error):
        phase = "failed"
        if self.s["phase"] in ("backup", "migrating", "starting"):
            try:
                phase = self.recover()
                if phase == "succeeded":
                    error = ""
            except (Exception, SystemExit) as exc:  # noqa: BLE001 - always resolve interrupted maintenance, redact details
                print("Recovery failed", type(exc).__name__, flush=True)
                error = "recovery_failed"
        self.finish(phase, error)

    def finish(self, phase, error):
        s = self.s
        if s["phase"] != "checking" and s["latest"]:
            entry = {
                "version": s["latest"],
                "phase": phase,
                "error": error,
                "at": self.now().isoformat(),
            }
            s["history"] = [entry] + s["history"][:19]
            s["blocked"] = s["latest"]
        if phase == "succeeded":
            self.current = s["latest"]
            s.update(current=self.current, latest="", notes="", security=False)
        if error == "stale":
            s.update(latest="", notes="", security=False)
        with self.lock():
            self.save(phase=phase, error=error, scheduled_at="")


def configure(worker, public, uid):
    # Parent and state are controlled by the installer. Only the fixed inbox
    # is writable by the service account, including inside a Compose mount.
    root = worker.root
    root.mkdir(exist_ok=True)
    root.chmod(0o755)
    if not (root / "public.pem").exists():
        sp.run(["openssl", "pkey", "-pubin", "-in", public, "-noout"], check=True)
        atomic(root / "public.pem", public.read_bytes())
    worker.initialize()
    os.chown(root / "inbox", uid, -1)


def units(name, root, command, remove=False):
    directory = Path("/etc/systemd/system")
    definitions = {
        "service": f"""[Unit]
Description=Apply verified Merqa updates
After=network-online.target merqa-db.service docker.service
[Service]
Type=oneshot
UMask=0077
TimeoutStartSec=2h
ExecStart={command}
""",
        "path": f"""[Path]
PathExists={root}/inbox/request
[Install]
WantedBy=multi-user.target
""",
        "timer": """[Timer]
OnActiveSec=1min
OnUnitInactiveSec=1min
AccuracySec=5s
[Install]
WantedBy=timers.target
""",
    }
    targets = [name + ".path", name + ".timer"]
    if remove:
        sp.run(["systemctl", "disable", "--now", *targets], check=True)
    for suffix, text in definitions.items():
        path = directory / (name + "." + suffix)
        if remove:
            path.unlink(missing_ok=True)
        else:
            atomic(path, text.encode(), 0o644)
    sp.run(["systemctl", "daemon-reload"], check=True)
    if not remove:
        sp.run(["systemctl", "enable", "--now", *targets], check=True)


def require_space(path, amount):
    if shutil.disk_usage(path).free < amount + 256 * 1024**2:
        raise Failure("no_space")


def stage_native(dest, release, target):
    require_space(dest.parent, 512 * 1024**2)
    archive = dest.parent / ("merqa-" + release["version"] + "-" + target + ".tar.xz")
    download(archive.name, archive, 512 * 1024**2)
    if sha256(archive) != release["digest"]:
        raise Failure("invalid_release")
    # The signed digest is checked before extraction. Official builds contain
    # only plain files and directories, including the self-hosted Admin.
    import tarfile

    with tarfile.open(archive) as contents:
        total = 0
        for entry in contents:
            path = Path(entry.name)
            total += entry.size
            if (
                path.is_absolute()
                or ".." in path.parts
                or not (entry.isfile() or entry.isdir())
                or total > 2 * 1024**3
            ):
                raise Failure("invalid_release")
        require_space(dest.parent, total * 2)
        contents.extractall(
            dest, **({"filter": "data"} if hasattr(tarfile, "data_filter") else {})
        )
    if (dest / "VERSION").read_text().strip() != release["version"] or not all(
        (dest / f).is_file()
        for f in (
            "merqa",
            "merqa-server",
            "updates.py",
            "admin/index.html",
            "merqa-render",
        )
    ):
        raise Failure("incompatible")
    if (
        sha256(dest / "merqa-server")
        != (dest / "merqa-server.sha256").read_text().split()[0]
    ):
        raise Failure("invalid_release")
