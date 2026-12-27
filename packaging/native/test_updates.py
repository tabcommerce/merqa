"""Exercise the same worker as the systemd path and timer, without a network."""

import json
import os
import runpy
import subprocess as sp
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch

api = runpy.run_path(str(Path(__file__).resolve().parents[1] / "compose/updates.py"))
Worker = api["Worker"]
Failure = api["Failure"]


class Updates(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.key = self.root / "test.key"
        sp.run(
            ["openssl", "genrsa", "-out", self.key, "2048"],
            check=True,
            stderr=sp.DEVNULL,
        )
        sp.run(
            [
                "openssl",
                "rsa",
                "-in",
                self.key,
                "-pubout",
                "-out",
                self.root / "public.pem",
            ],
            check=True,
            stderr=sp.DEVNULL,
        )
        self.calls = []
        self.clock = datetime.now(timezone.utc)
        self.worker = Worker(
            self.root, "1.0.0", "linux-arm64", self.install, self.recover
        )
        self.worker.now = lambda: self.clock
        self.worker.fetch = lambda name, dest, limit: dest.write_bytes(
            (self.root / name).read_bytes()
        )
        self.worker.initialize()
        self.request = self.root / "inbox/request"
        self.offer()

    def install(self, release, progress):
        self.calls.append(release["version"])
        for phase in ("backup", "migrating", "starting"):
            progress(phase)
        if self.fail_install:
            raise Failure("upgrade_failed")

    def recover(self):
        self.calls.append("restore")
        return "rolled_back"

    def offer(self, version="1.1.0", security=False, **extra):
        self.fail_install = False
        raw = json.dumps(
            dict(
                version=version,
                security=security,
                notes="Fix",
                expires=int(self.clock.timestamp() + 86400),
                targets={"linux-arm64": "b" * 64},
                **extra,
            )
        ).encode()
        (self.root / "updates.json").write_bytes(raw)
        sp.run(
            [
                "openssl",
                "dgst",
                "-sha256",
                "-sign",
                self.key,
                "-out",
                self.root / "updates.json.sig",
            ],
            input=raw,
            check=True,
        )

    def state(self):
        return json.loads((self.root / "state.json").read_text())

    def command(self, action, **fields):
        self.request.write_text(
            json.dumps(dict(action=action, revision=self.state()["revision"], **fields))
        )
        self.worker.tick()
        self.assertFalse(self.request.exists())
        return self.state()

    def test_failed_recovery_cannot_be_cleared_by_a_timer(self):
        self.command("check")
        self.fail_install = True
        with patch.object(self.worker, "recover", side_effect=OSError):
            state = self.command("install", version="1.1.0")
        self.assertEqual(state["error"], "recovery_failed")
        self.clock += timedelta(days=1)
        self.offer("1.2.0", security=True)
        self.worker.tick()
        self.assertEqual(self.state(), state)
        self.assertEqual(self.command("check"), state)

    def test_schedule_cancel_upgrade(self):
        self.assertEqual(self.command("check")["latest"], "1.1.0")
        when = (self.clock + timedelta(hours=1)).isoformat()
        self.command("schedule", version="1.1.0", scheduled_at=when)
        self.worker.tick()
        self.assertEqual(self.state()["phase"], "scheduled")
        self.command("cancel")
        self.assertFalse(self.calls)
        self.command("schedule", version="1.1.0", scheduled_at=when)
        self.clock += timedelta(hours=2)
        self.worker.tick()
        self.assertEqual(self.state()["current"], "1.1.0")
        self.assertEqual(self.state()["history"][0]["phase"], "succeeded")
        self.assertEqual(self.calls, ["1.1.0"])

    def test_auto_security_only(self):
        self.command("preferences", checks=False, automatic=False)
        self.worker.tick()
        self.assertFalse(self.state()["checked_at"])
        self.command("preferences", checks=True, automatic=True)
        self.worker.tick()
        self.assertFalse(self.calls)
        self.clock += timedelta(days=1)
        self.offer(security=True)
        self.fail_install = True
        self.worker.tick()
        self.assertEqual(self.state()["phase"], "rolled_back")
        self.assertEqual(self.state()["current"], "1.0.0")
        self.clock += timedelta(hours=15)
        self.worker.tick()
        self.assertEqual(self.calls, ["1.1.0", "restore"])
        self.fail_install = False
        self.assertEqual(self.command("install", version="1.1.0")["phase"], "succeeded")

    def test_authentic_fresh_release(self):
        self.command("check")
        self.offer("1.2.0")
        self.assertEqual(self.command("install", version="1.1.0")["error"], "stale")
        self.offer("0.9.0")
        self.assertFalse(self.command("check")["latest"])
        for version in ("1.0.0", "1.0.0-rc.4", "../1.2.0", "-o"):
            self.offer(version)
            self.assertFalse(self.command("check")["latest"])
        self.offer()
        self.clock += timedelta(days=2)
        self.assertEqual(self.command("check")["error"], "invalid_release")
        self.offer()
        with (self.root / "updates.json").open("ab") as f:
            f.write(b" ")
        self.assertEqual(self.command("check")["error"], "invalid_release")
        self.assertFalse(self.calls)

    def test_reject_inbox_injection_and_interruption(self):
        self.command("check")
        self.command("install", version="1.1.0", url="https://untrusted.example")
        self.assertFalse(self.calls)
        self.request.symlink_to(self.key)
        self.worker.tick()
        self.assertTrue(self.key.is_file())
        self.assertFalse(self.request.is_symlink())
        os.mkfifo(self.request)
        self.worker.tick()
        self.assertFalse(self.request.exists())
        self.command("check")
        with (
            patch.object(self.worker, "install", side_effect=KeyboardInterrupt),
            self.assertRaises(KeyboardInterrupt),
        ):
            self.command("install", version="1.1.0")
        self.worker.tick()
        self.assertIn(self.state()["phase"], ["failed", "rolled_back"])
        self.assertEqual(self.state()["error"], "interrupted")

    def test_compose_requires_trusted_project(self):
        module = runpy.run_path(
            str(Path(__file__).resolve().parents[1] / "compose/update_compose.py")
        )
        check = module["validate_project"]
        bad = self.root / "bad"
        bad.mkdir()
        bad.chmod(0o777)
        with self.assertRaises(SystemExit):
            check(bad)
        with self.assertRaises(SystemExit):
            check(self.root / "not safe")
        with self.assertRaises(SystemExit):
            module["image"]("abc:latest")

    def test_archive_bound_to_signed_digest(self):
        import hashlib
        import io
        import tarfile

        target = "linux-arm64"
        raw = self.root / "file"
        with tarfile.open(raw, "w:xz") as package:
            entry = tarfile.TarInfo("../escape")
            entry.size = 3
            package.addfile(entry, io.BytesIO(b"bad"))
        release = {"version": "1.1.0", "digest": "a" * 64}
        stage = api["stage_native"]
        with patch.dict(
            stage.__globals__,
            download=lambda name, dest, limit: dest.write_bytes(raw.read_bytes()),
        ):
            with self.assertRaisesRegex(Failure, "invalid_release"):
                stage(self.root / "stage", release, target)
            release["digest"] = hashlib.sha256(raw.read_bytes()).hexdigest()
            with self.assertRaisesRegex(Failure, "invalid_release"):
                stage(self.root / "stage", release, target)
        self.assertFalse((self.root / "escape").exists())
        with self.assertRaisesRegex(Failure, "no_space"):
            api["require_space"](self.root, 10**20)


class Cutover(unittest.TestCase):
    """Run the installed hooks. A start may accept writes before it times out."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.package = Path(__file__).resolve().parents[1]
        self.release = {"version": "1.1.0", "digest": "a" * 64}
        self.worker = Worker(self.root, "1.0.0", "compose", None, None)
        self.worker.initialize()
        self.worker.save(latest="1.1.0", digest="a" * 64)
        self.assets = self.root / "volume"
        self.assets.mkdir()
        self.files = {
            "assets/cover": b"public",
            "assets.private/downloads/file": b"book",
            "assets.private/support/store/file": b"chat",
            "cache/secret": b"not part of a backup",
            "run/lease": b"not part of a backup",
        }
        for path, body in self.files.items():
            file = self.assets / path
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_bytes(body)

    def compose(self, start, atomic=api["atomic"]):
        module = runpy.run_path(str(self.package / "compose/update_compose.py"))
        self.version = self.root / "update-version"
        self.version.write_text("1.0.0")
        env = self.root / ".env"
        env.write_text("MERQA_IMAGE=old\n")
        self.marker = self.root / ".merqa-recovery"
        self.databases = {"merqa": ["order 1"]}
        self.sql_log = []
        run = sp.run

        def sql(statement):
            self.sql_log.append(statement)
            if statement.startswith("SELECT pg_database_size"):
                return "123"
            if statement.startswith("SELECT EXISTS"):
                return "t" if statement.split("'")[1] in self.databases else "f"
            words = statement.split()
            if words[0] == "CREATE":
                self.databases[words[2]] = self.databases[words[-1]].copy()
            elif words[0] == "ALTER":
                self.databases[words[-1]] = self.databases.pop(words[2])
            else:
                self.fail(statement)

        def compose(*args, **kwargs):
            if args[0] == "images":
                return sp.CompletedProcess(args, 0, b"old")
            if "du" in args or args[0] == "exec" and "pg_dump" not in args:
                return sp.CompletedProcess(args, 0, b"42")
            if "pg_dump" in args:
                kwargs["stdout"].write(b"dump")
            elif args[0] == "run" and "stdout" in kwargs:
                cmd = list(args[args.index("maintenance") + 1 :])
                cmd = [args[args.index("--entrypoint") + 1], *cmd]
                cmd = [v.replace("/var/lib/merqa", str(self.assets)) for v in cmd]
                run(cmd, check=True, **kwargs)
            elif args[0] == "run":
                self.assertIn("merqa-server store export --out", args[-1])
                self.assertNotIn("merqa-server serve", args[-1])
                self.migrate()
            elif args[0] != "stop":
                self.fail(args)

        self.migrate = lambda: None
        self.worker.install = module["install"]
        self.worker.recover = module["recover"]
        self.worker.install.__globals__.update(
            project=self.root,
            marker=self.marker,
            env=env,
            version_file=self.version,
            worker=self.worker,
            compose=compose,
            ready=start,
            sql=sql,
            atomic=atomic,
        )
        mock = patch.object(sp, "run")
        mock.start()
        self.addCleanup(mock.stop)

    def test_compose_backup_restores_both_asset_trees(self):
        import tarfile

        self.compose(lambda: None)
        self.worker.install(self.release, self.worker.progress)
        (archive,) = (self.root / "backups").glob("*/assets.tar")
        restored = self.root / "restored"
        with tarfile.open(archive) as tar:
            tar.extractall(
                restored,
                **({"filter": "data"} if hasattr(tarfile, "data_filter") else {}),
            )
        self.assertEqual(
            {
                str(p.relative_to(restored)): p.read_bytes()
                for p in restored.rglob("*")
                if p.is_file()
            },
            {k: v for k, v in self.files.items() if k.startswith("assets")},
        )

    def test_compose_interruption_after_first_write_only_recovers_forward(self):
        def start():
            if (
                any(k.startswith("previous_") for k in self.databases)
                and len(self.databases["merqa"]) == 1
            ):
                self.databases["merqa"].extend(["order 2", "payment confirmed"])
                raise KeyboardInterrupt

        self.compose(start)
        with self.assertRaises(KeyboardInterrupt):
            self.worker.install(self.release, self.worker.progress)
        self.worker.tick()
        self.assertEqual(
            self.databases["merqa"], ["order 1", "order 2", "payment confirmed"]
        )
        self.assertEqual(self.worker.s["phase"], "succeeded")
        self.assertEqual(self.version.read_text(), "1.1.0")
        self.assertFalse(self.marker.exists())

    def test_compose_version_write_failure_precedes_start(self):
        def write(path, content):
            if path == self.version and content == b"1.1.0":
                raise OSError("disk full")
            api["atomic"](path, content)

        def start():
            if any(k.startswith("previous_") for k in self.databases):
                self.fail("candidate accepted traffic before a durable decision")

        self.compose(start, write)
        with self.assertRaises(OSError):
            self.worker.install(self.release, self.worker.progress)
        self.worker.failed("upgrade_failed")
        self.assertEqual(self.worker.s["phase"], "rolled_back")
        self.assertEqual(self.databases["merqa"], ["order 1"])

    def test_compose_timeout_never_downgrades_or_claims_success(self):
        def timeout():
            if any(k.startswith("previous_") for k in self.databases):
                self.databases["merqa"].append("payment")
                raise TimeoutError

        self.compose(timeout)
        with self.assertRaises(TimeoutError):
            self.worker.install(self.release, self.worker.progress)
        self.worker.failed("upgrade_failed")
        self.assertIn("payment", self.databases["merqa"])
        self.assertEqual(self.worker.s["error"], "recovery_failed")
        self.assertTrue(self.marker.exists())
        self.worker.recover.__globals__["ready"] = lambda: None
        self.worker.retry_recovery()
        self.assertEqual(self.worker.s["phase"], "succeeded")
        self.assertIn("payment", self.databases["merqa"])
        self.assertFalse(self.marker.exists())

    def test_compose_decision_write_failure_restores_old_version(self):
        def write(path, content):
            if path == self.marker and json.loads(content)["committed"]:
                raise OSError("disk full")
            api["atomic"](path, content)

        started = []
        self.compose(lambda: started.append(self.version.read_text()), write)
        with self.assertRaisesRegex(OSError, "disk full"):
            self.worker.install(self.release, self.worker.progress)
        self.worker.failed("upgrade_failed")
        self.assertEqual(self.worker.s["phase"], "rolled_back")
        self.assertEqual(started, ["1.0.0"])

    def test_compose_legacy_interruption_requires_reconciliation(self):
        self.compose(lambda: self.fail("ambiguous writer"))
        self.marker.write_text('{"stamp":"123","previous":"old"}')
        self.databases["previous_123"] = ["order 1"]
        self.databases["merqa"].append("payment")
        with self.assertRaisesRegex(
            self.worker.recover.__globals__["Failure"], "recovery_failed"
        ):
            self.worker.recover()
        self.assertIn("payment", self.databases["merqa"])
        self.assertTrue(self.marker.exists())
        self.assertFalse(self.sql_log)

    def test_compose_candidate_validation_fails_before_cutover(self):
        self.compose(lambda: None)

        def missing_object():
            raise OSError("missing required object")

        self.migrate = missing_object
        with self.assertRaisesRegex(OSError, "missing required object"):
            self.worker.install(self.release, self.worker.progress)
        self.worker.failed("upgrade_failed")
        self.assertEqual(self.worker.s["phase"], "rolled_back")
        self.assertEqual(self.version.read_text(), "1.0.0")
        self.assertEqual(self.databases["merqa"], ["order 1"])

    def native(self, start):
        import argparse
        import hashlib

        mask = os.umask(0o077)
        try:
            with patch.dict(os.environ):
                module = runpy.run_path(str(self.package / "native/merqa"))
        finally:
            os.umask(mask)
        old = self.root / "old"
        old.mkdir()
        current = self.root / "current"
        current.symlink_to(old)
        self.settings = self.root / "settings.json"
        self.cfg = {
            "external": True,
            "owner": "postgres://test@localhost/old",
            "keys": {},
        }
        self.settings.write_text(json.dumps(self.cfg))
        self.runtime = self.root / "runtime.env"
        self.runtime.write_text(self.cfg["owner"])
        (old / "VERSION").write_text("1.0.0")
        (old / "merqa-server").write_bytes(b"server")
        (old / "merqa-server.sha256").write_text(hashlib.sha256(b"server").hexdigest())
        (self.root / "updates").mkdir()

        def stage(path, *_):
            path.mkdir()
            (path / "VERSION").write_text("1.1.0")

        module["replace_store"].__globals__.update(
            root=self.root,
            current=current,
            server=current / "merqa-server",
            settings=self.settings,
            cfg=self.cfg,
            keys=self.cfg["keys"],
            local=False,
            data=self.assets,
            stop=lambda: None,
            start=start,
            ready=lambda: False,
            runtime=lambda: self.runtime.write_text(self.cfg["owner"]),
            query=lambda *_: "42",
            backup=lambda *_: None,
            maintenance=lambda *args, **kwargs: None,
        )
        self.native_args = argparse.Namespace(action="restore", path=self.root)
        (self.root / "keys.json").write_text("{}")
        (self.root / "store.zip").write_bytes(b"test")
        self.replace_store = module["replace_store"]
        for target in ("shutil.chown", "subprocess.call"):
            mock = patch(target, return_value=0)
            mock.start()
            self.addCleanup(mock.stop)
        with patch("platform.machine", return_value="x86_64"):
            worker = module["update_worker"](dict(api, stage_native=stage))
        worker.initialize()
        worker.save(latest="1.1.0")
        return worker

    def test_native_interruption_after_first_write_recovers_forward(self):
        accepted = []

        def start():
            accepted.append(self.runtime.read_text())
            if len(accepted) == 1:
                raise KeyboardInterrupt

        worker = self.native(start)
        with self.assertRaises(KeyboardInterrupt):
            worker.install(self.release, worker.progress)
        worker.tick()
        self.assertEqual(worker.s["phase"], "succeeded")
        self.assertNotIn("/old", accepted[0])
        self.assertEqual(json.loads(self.settings.read_text())["owner"], accepted[0])
        self.assertEqual(self.runtime.read_text(), accepted[0])

    def test_native_version_write_failure_allows_only_previous_store(self):
        started = []
        worker = self.native(lambda: started.append(self.runtime.read_text()))
        with (
            patch.dict(
                self.replace_store.__globals__, save=lambda: self.fail("disk full")
            ),
            self.assertRaises(Failure),
        ):
            worker.install(self.release, worker.progress)
        worker.failed("upgrade_failed")
        self.assertEqual(worker.s["phase"], "rolled_back")
        self.assertEqual(started, ["postgres://test@localhost/old"])

    def test_native_manual_start_failure_keeps_new_database(self):
        accepted = []

        def start():
            accepted.append(self.runtime.read_text())
            if len(accepted) == 1:
                raise TimeoutError

        self.native(start)
        self.replace_store(self.native_args)
        self.assertEqual(accepted, [accepted[0]] * 2)
        self.assertNotIn("/old", accepted[0])
        self.assertEqual(json.loads(self.settings.read_text())["owner"], accepted[0])
        self.assertEqual(self.runtime.read_text(), accepted[0])


if __name__ == "__main__":
    unittest.main()
