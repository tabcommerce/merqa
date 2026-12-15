"""Host-side only. Never install a Docker client or socket in the store."""

import fcntl
import hashlib
import json
import os
import re
import runpy
import subprocess as sp
import sys
import time
from pathlib import Path

project = Path(__file__).resolve().parent
api = runpy.run_path(str(project / "updates.py"))
root = project / ".merqa-updates"
marker = project / ".merqa-recovery"
env = project / ".env"
version_file = project / "update-version"
atomic = api["atomic"]
Failure = api["Failure"]


def validate_project(path):
    if os.getuid() != 0 or not re.fullmatch(r"/[a-zA-Z0-9_./-]+", str(path)):
        raise SystemExit("Use a trusted Linux installation directory")
    for item in [path, *path.parents]:
        info = item.stat()
        if info.st_uid != 0 or info.st_mode & 0o022:
            raise SystemExit("Update jobs require a root-controlled directory")
    for item in [env, *path.glob("*.yaml"), *path.glob("*.py"), root, version_file]:
        if (
            item.is_symlink()
            or item.exists()
            and (item.stat().st_uid or item.stat().st_mode & 0o022)
        ):
            raise SystemExit("Unexpected installation permissions")


def image(digest):
    host = os.environ.get("MERQA_UPDATE_REGISTRY", "ghcr.io")
    if not re.fullmatch("[a-f0-9]{64}", digest) or (
        host != "ghcr.io" and not re.fullmatch(r"127\.0\.0\.1:[0-9]{1,5}", host)
    ):
        raise SystemExit("Invalid registry or image")
    return host + "/tabcommerce/merqa-app@sha256:" + digest


def compose(*args, **options):
    return sp.run(["docker", "compose", *args], check=True, **options)


def sql(statement):
    return (
        compose(
            "exec",
            "-T",
            "postgres",
            "psql",
            "-v",
            "ON_ERROR_STOP=1",
            "-XAt",
            "-U",
            "postgres",
            "-d",
            "postgres",
            "-c",
            statement,
            stdout=sp.PIPE,
        )
        .stdout.decode()
        .strip()
    )


def ready():
    compose("up", "-d", "--no-deps", "--wait", "--wait-timeout", "120", "merqa")


def install(release, progress):
    if marker.exists():
        raise Failure("recovery_failed")
    target = image(release["digest"])
    size = int(sql("SELECT pg_database_size('merqa')"))
    media = int(
        compose(
            "exec", "-T", "merqa", "du", "-sb", "/var/lib/merqa/assets", stdout=sp.PIPE
        ).stdout.split()[0]
    )
    api["require_space"](project, size * 2 + media + 512 * 1024**2)
    sp.run(["docker", "pull", target], check=True, timeout=900)
    # Downgrade never resolves a mutable tag again.
    original = compose("images", "-q", "merqa", stdout=sp.PIPE).stdout.decode().strip()
    stamp = str(time.time_ns())
    previous = "merqa-backup-" + stamp + ":local"
    sp.run(["docker", "tag", original, previous], check=True)
    dest = project / "backups" / stamp
    dest.mkdir(mode=0o700, parents=True)
    old = env.read_bytes()
    atomic(dest / ".env", old)
    progress("backup")
    atomic(marker, json.dumps({"stamp": stamp, "previous": previous}).encode())
    compose("stop", "merqa")
    try:
        with (dest / "database.dump").open("xb") as f:
            compose(
                "exec",
                "-T",
                "postgres",
                "pg_dump",
                "-U",
                "postgres",
                "-Fc",
                "merqa",
                stdout=f,
            )
        with (dest / "assets.tar").open("xb") as f:
            compose(
                "run",
                "--rm",
                "-T",
                "--no-deps",
                "--entrypoint",
                "tar",
                "maintenance",
                "-C",
                "/var/lib/merqa",
                "-cf",
                "-",
                "assets",
                stdout=f,
            )
    except Exception as e:
        raise Failure("backup_failed") from e
    progress("migrating")
    sql(f"CREATE DATABASE candidate_{stamp} TEMPLATE merqa")
    sql(f"ALTER DATABASE merqa RENAME TO previous_{stamp}")
    sql(f"ALTER DATABASE candidate_{stamp} RENAME TO merqa")
    atomic(env, replace_image(old, target))
    compose(
        "run",
        "--rm",
        "-T",
        "--no-deps",
        "--entrypoint",
        "sh",
        "maintenance",
        "-ec",
        "merqa-server migrate up && merqa-server migrate roles",
    )
    progress("starting")
    ready()
    atomic(version_file, release["version"].encode())
    marker.unlink()


def replace_image(content, target):
    result, count = re.subn(
        rb"(?m)^MERQA_IMAGE=.*$", b"MERQA_IMAGE=" + target.encode(), content
    )
    if count != 1:
        raise Failure("incompatible")
    return result


def recover():
    if not marker.exists():
        return (
            "succeeded"
            if version_file.read_text().strip() == worker.s["latest"]
            else "failed"
        )
    data = json.loads(marker.read_text())
    stamp = data["stamp"]
    compose("stop", "merqa")
    if (
        sql(f"SELECT EXISTS(SELECT FROM pg_database WHERE datname='previous_{stamp}')")
        == "t"
    ):
        if sql("SELECT EXISTS(SELECT FROM pg_database WHERE datname='merqa')") == "t":
            sql(f"ALTER DATABASE merqa RENAME TO failed_{stamp}")
        sql(f"ALTER DATABASE previous_{stamp} RENAME TO merqa")
    old = (project / "backups" / stamp / ".env").read_bytes()
    atomic(env, replace_image(old, data["previous"]))
    ready()
    atomic(version_file, worker.s["current"].encode())
    marker.unlink()
    return "rolled_back"


def enable():
    # Only the installer edits COMPOSE_FILE. The job can change MERQA_IMAGE
    # but cannot take compose files or configuration from an update.
    api["configure"](worker, project / "update-public.pub", 10001)
    files = re.search(rb"(?m)^COMPOSE_FILE=([^\n]+)$", env.read_bytes())
    if not files:
        raise SystemExit("Missing Compose configuration")
    if b"updates.yaml" not in files[1].split(b":"):
        atomic(env, env.read_bytes().replace(files[0], files[0] + b":updates.yaml"))
    name = "merqa-update-" + hashlib.sha256(str(project).encode()).hexdigest()[:16]
    api["units"](name, root, f"/usr/bin/python3 -I {project}/update_compose.py tick")


if __name__ == "__main__":
    os.umask(0o077)
    validate_project(project)
    os.chdir(project)
    # Keep the calling installer's image selection out of subsequent operations.
    for key in ("MERQA_IMAGE", "COMPOSE_FILE", "COMPOSE_PROJECT_NAME"):
        os.environ.pop(key, None)
    fd = os.open(project, os.O_RDONLY)
    fcntl.flock(fd, fcntl.LOCK_EX)
    worker = api["Worker"](
        root, version_file.read_text().strip(), "compose", install, recover
    )
    if sys.argv[1:] == ["enable"]:
        enable()
    elif sys.argv[1:] == ["tick"]:
        worker.initialize()
        worker.tick()
    else:
        raise SystemExit("Expected enable or tick")
