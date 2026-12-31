"""Exercise the same worker as the systemd path and timer, without a network."""

import fcntl
import io
import json
import os
import runpy
import subprocess as sp
import sys
import zipfile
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


class NativeMove(unittest.TestCase):
    """Use the installed management entry point without starting any services."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.data = self.root / "data"
        self.data.mkdir()
        self.dest = self.root / "backup"
        self.runtime = self.root / "runtime.env"
        self.runtime.write_text("runtime")
        self.store = "00000000-0000-4000-8000-000000000001"
        self.receipt = dict(
            store_id=self.store, job="snapshot", manifest_sha256="a" * 64,
            format_version=2, schema_version=92,
        )
        self.cfg = dict(
            initialized=True, external=False, owner="postgres://test@localhost/source",
            keys={"MERQA_STORE_ID": self.store, "DB_OWNER_PASSWORD": "secret"},
        )
        self.calls = []
        self.serving = True
        self.allowed = True
        self.fence_steps = []
        self.lease = "1"
        self.errors = {}
        mask = os.umask(0o077)
        try:
            with patch.dict(os.environ):
                self.script = runpy.run_path(str(Path(__file__).with_name("merqa")))
        finally:
            os.umask(mask)
        (self.root / "release").mkdir()
        (self.root / "current").symlink_to("release")
        self.env = self.script["manage"].__globals__
        self.env.update(
            root=self.root, data=self.data, local=False, current=self.root / "current",
            settings=self.root / "settings.json", keys=self.cfg["keys"], cfg=self.cfg,
            pgdata=self.root / "pgdata",
            stop=lambda: self.service(False), start=lambda: self.service(True),
            read=lambda *args, **kw: "active" if self.serving else "inactive",
            query=self.query,
            runtime=lambda: self.runtime.write_text("runtime"),
            maintenance=self.maintenance,
        )
        self.script["save"]()
        self.real_run = sp.run
        for target in ("shutil.chown", "subprocess.run", "subprocess.call"):
            mock = patch(target, side_effect=AssertionError("unexpected OS call")
                         if target != "shutil.chown" else None)
            mock.start()
            self.addCleanup(mock.stop)

    def service(self, running):
        self.serving = running
        self.calls.append("start" if running else "stop")

    def query(self, statement):
        if statement == "SHOW data_directory":
            return str(self.root / "pgdata")
        if "FROM pg_database" in statement:
            return json.dumps([self.store, 42])
        if "FROM pg_roles" in statement:
            return json.dumps([self.store, [[10, self.allowed], [11, self.allowed]]])
        if "ALTER ROLE" in statement:
            self.assertIn("ALTER ROLE mq_runtime", statement)
            self.assertIn("ALTER ROLE mq_payments", statement)
            self.allowed = "NOLOGIN" not in statement
            self.fence_steps.append("login" if self.allowed else "deny")
        if "UPDATE public.runtime_lease" in statement:
            self.assertIn("fence=fence+1", statement)
            self.fence_steps.append("retire")
        return "1024" if "pg_database_size" in statement else self.lease

    def maintenance(self, *args, **kw):
        op = args[1]
        self.calls.append(op)
        if op in self.errors:
            raise self.errors[op]
        if op == "export":
            self.assertNotIn("--job", args, "native one-shot backups must bypass the persistent replay cache")
            if "--check" in args:
                self.assertNotIn("--out", args)
                return sp.CompletedProcess(args, 0, json.dumps(dict(self.receipt, bytes=1024)))
            path = Path(args[args.index("--out") + 1])
            receipt = dict(self.receipt)
            if "--move-challenge" in args:
                receipt["move_challenge"] = args[args.index("--move-challenge") + 1]
            with zipfile.ZipFile(path, "w") as z:
                z.writestr("manifest.json", json.dumps(receipt))
        if op in ("verify", "restore"):
            with zipfile.ZipFile(args[args.index("--in") + 1]) as archive:
                receipt = json.loads(archive.read("manifest.json"))
            if op == "verify":
                return sp.CompletedProcess(args, 0, json.dumps(receipt))
            challenge = args[args.index("--move-challenge") + 1] if "--move-challenge" in args else ""
            if challenge != receipt.get("move_challenge", ""):
                raise OSError("move challenge mismatch")
            return sp.CompletedProcess(args, 0, json.dumps(dict(
                quarantined=True, source_store_id=self.store, job="snapshot",
                manifest_sha256=self.receipt["manifest_sha256"],
                discarded_mail=2, discarded_webhooks=3, rebuilt_payment_tasks=[],
            )))

    def command(self, *args):
        with patch.object(sys, "argv", ["merqa", *map(str, args)]):
            self.script["manage"]()

    def test_guided_directory_choice(self):
        from html.parser import HTMLParser
        import setup_wizard
        from unittest.mock import Mock

        class DirectoryChoice(HTMLParser):
            checked = None

            def handle_starttag(self, tag, attrs):
                attrs = dict(attrs)
                if tag == "input" and attrs.get("id") == "directory" and attrs.get("type") == "checkbox":
                    self.checked = "checked" in attrs

        html = (setup_wizard.HERE / "setup.html").read_text()
        choice = DirectoryChoice()
        choice.feed(html)
        self.assertIs(choice.checked, True)
        chosen = []

        def serve(launch):
            for value in (choice.checked, False):
                launch("shop.example.org", "shop.example.org/admin", False, None, value)

        with patch.dict(self.env, settings=self.root / "missing", require_port=Mock(),
                        install=lambda argv, release: chosen.append(argv)), \
                patch.object(Path, "is_dir", return_value=True), \
                patch.object(runpy, "run_path", return_value={"serve": serve}):
            self.script["guided_install"]()
        self.assertEqual(chosen, [["shop.example.org", "--directory", v] for v in ("official", "off")])
        self.assertIn(self.env["official_directory"], html)

    def test_directory_settings_survive_runtime_regeneration(self):
        self.cfg.update(shop="shop.example.org", proxy=False)
        self.cfg["keys"].update(RUNTIME_PASSWORD="test", PAYMENT_PASSWORD="test")
        self.env["runtime"] = self.script["runtime"]
        self.env["runtime"]()
        self.assertNotIn("MERQA_APP_DIRECTORY_URL=", self.runtime.read_text())
        official = "https://host.merqa.app/directory/v1/catalog.json"
        custom = "https://catalog.example.org/apps?version=1&lang=en"
        for value, expected in (("official", official), (custom, custom), ("off", "")):
            self.command("directory", value, "--themes", "off")
            persisted = json.loads((self.root / "settings.json").read_text())
            self.env["cfg"] = persisted
            self.runtime.write_text("old release")
            self.env["runtime"]()
            lines = self.runtime.read_text().splitlines()
            self.assertIn("MERQA_APP_DIRECTORY_URL=" + expected, lines)
            self.assertIn("THEME_CATALOG_ENABLED=false", lines)
        for value in ("http://example.org", "https://a@b.com", "https://a.com/#f",
                      "https://a.com/path\\", "https://a.com/\nOTHER=1", "https://a.com:1234"):
            with self.assertRaises(SystemExit):
                self.command("directory", value)
            self.assertEqual(json.loads((self.root / "settings.json").read_text()), persisted)
        self.command("directory", "official")
        self.assertIn("THEME_CATALOG_ENABLED=false", self.runtime.read_text())
        self.command("directory", "official", "--themes", "on")
        self.assertIn("THEME_CATALOG_ENABLED=true", self.runtime.read_text())

    def test_private_uncached_atomic_delivery(self):
        other = self.data / "cache/merqa/store-export/other.zip"
        other.parent.mkdir(parents=True)
        other.write_bytes(b"other job")
        for index in range(3):
            dest = self.root / str(index)
            self.command("backup", dest)
            self.assertEqual(set(p.name for p in dest.iterdir()), {"keys.json", "store.zip"})
            self.assertEqual(dest.stat().st_mode & 0o077, 0)
            self.assertEqual(json.loads((dest / "keys.json").read_text()), {"MERQA_STORE_ID": self.store})
            with zipfile.ZipFile(dest / "store.zip") as archive:
                self.assertIsNone(archive.testzip())
            with self.assertRaises((SystemExit, FileExistsError)):
                self.command("backup", dest)
            dest.rename(self.root / ("delivered-" + str(index)))
        self.assertEqual(other.read_bytes(), b"other job")
        self.assertEqual(self.calls.count("verify"), 3)
        self.assertFalse(list(self.root.rglob(".merqa-backup-*")))
        self.errors["verify"] = OSError("invalid media")
        with self.assertRaises(OSError):
            self.command("backup", self.dest)
        self.assertFalse(self.dest.exists())
        self.assertFalse(list(self.root.rglob(".merqa-backup-*")))

    def test_crash_cleanup_never_removes_a_live_or_unrelated_job(self):
        other = self.root / ".merqa-backup-unrelated"
        other.mkdir()
        with patch.dict(self.env, cleanup_backup=lambda *_: self.interrupt()):
            with self.assertRaises(KeyboardInterrupt):
                self.command("backup", self.dest)
        journal = self.root / "pending-backup.json"
        (work, _, _), _ = json.loads(journal.read_text())
        with journal.open("rb") as active:
            fcntl.flock(active, fcntl.LOCK_EX)
            with self.assertRaisesRegex(SystemExit, "progress"):
                self.command("start")
            self.assertTrue(Path(work).exists())
        self.command("start")
        self.assertFalse(Path(work).exists())
        self.assertFalse(journal.exists())
        self.assertTrue(other.is_dir())
        self.assertTrue((self.dest / "store.zip").is_file())

    def interrupt(self):
        raise KeyboardInterrupt

    def test_publish_cannot_replace_an_existing_empty_directory(self):
        stage = self.root / "staging"
        stage.mkdir()
        self.dest.mkdir()
        (stage / "receipt").touch()
        with self.assertRaises(FileExistsError):
            self.script["publish_directory"](stage, self.dest)
        self.assertFalse(list(self.dest.iterdir()))
        self.assertTrue((stage / "receipt").exists())

    def test_detect_brief_worker_takeover_before_final_delivery(self):
        epochs = iter(["1", "1", "2"])
        with patch.dict(self.env, query=lambda q: next(epochs) if "pg_stat_activity" in q else self.query(q)):
            with self.assertRaisesRegex(SystemExit, "writer"):
                self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.serving)
        self.assertFalse(self.runtime.exists())
        self.assertFalse(self.dest.exists())

    def test_real_export_child_sees_private_workspace_and_readable_descriptor(self):
        # Use a separate process for path handling and descriptor inheritance
        # without opening a database or changing any system service.
        binary = self.root / "fixture.py"
        binary.write_text(
            "import json, os, pathlib, sys, zipfile\n"
            "assert pathlib.Path(os.environ['TMPDIR']).name.startswith('.merqa-backup-')\n"
            "assert '--job' not in sys.argv\n"
            "assert sys.argv[sys.argv.index('--format')+1] == '3'\n"
            "if sys.argv[2] == 'export':\n"
            "    with zipfile.ZipFile(sys.argv[4], 'w') as z:\n"
            "        z.writestr('file', b'contents')\n"
            "elif sys.argv[2] == 'verify':\n"
            "    with zipfile.ZipFile(sys.argv[4]) as z:\n"
            "        assert z.read('file') == b'contents'\n"
            f"    print({json.dumps(dict(self.receipt, format_version=3))!r})\n"
            "else: raise RuntimeError(sys.argv)\n"
        )
        with patch.dict(
            self.env,
            local=True,
            server=binary,
            environment=lambda owner: {},
            maintenance=self.script["maintenance"],
            run=lambda *args, **kw: self.real_run([sys.executable, *args], check=True, **kw),
        ):
            self.script["backup"](self.dest, 3)
        self.assertFalse(list(self.root.rglob(".merqa-backup-*")))

    def test_automatic_upgrade_negotiates_archive_before_stop(self):
        import argparse

        candidate = self.root / "candidate"
        candidate.mkdir()
        current = self.root / "current"
        for directory in (current, candidate):
            (directory / "archive-formats.json").write_text("[2,3]")
        versions = []

        def maintenance(*args, **kw):
            if args[1] == "export":
                if "--auto-format" in args:
                    self.assertIn("--check", args)
                    self.assertTrue(self.serving)
                    self.receipt["format_version"] = 3
                elif args[args.index("--format") + 1] != "3":
                    raise OSError("exit manifest too large")
                versions.append(self.receipt["format_version"])
            return self.maintenance(*args, **kw)

        def upgrade():
            self.script["replace_store"](
                argparse.Namespace(action="upgrade"), candidate, lambda _: None,
            )

        with patch.dict(self.env, maintenance=maintenance, deploy=lambda _: None):
            for directory in (candidate, current):
                formats = directory / "archive-formats.json"
                formats.unlink()
                with self.assertRaisesRegex(OSError, "too large"):
                    upgrade()
                self.assertTrue(self.serving)
                self.assertTrue(self.runtime.exists())
                self.assertNotIn("stop", self.calls)
                formats.write_text("[2,3]")
            upgrade()
        self.assertEqual(versions, [3, 3, 3])
        self.assertEqual(self.calls, ["export", "stop", "export", "verify", "up", "roles", "export", "start"])

    def test_automatic_upgrade_preserves_legacy_format(self):
        import argparse

        with patch.dict(self.env, deploy=lambda _: None):
            self.script["replace_store"](
                argparse.Namespace(action="upgrade"), self.root / "candidate", lambda _: None,
            )
        self.assertEqual(self.calls, ["export", "stop", "export", "verify", "up", "roles", "export", "start"])

    def test_incompatible_automatic_upgrade_never_stops_service(self):
        import argparse

        candidate = self.root / "candidate"
        candidate.mkdir()
        (candidate / "archive-formats.json").write_text("[3]")
        with self.assertRaisesRegex(SystemExit, "No common"):
            self.script["replace_store"](
                argparse.Namespace(action="upgrade"), candidate, lambda _: None,
            )
        self.assertFalse(self.calls)
        self.assertTrue(self.runtime.exists())
        self.assertTrue(self.serving)

    def test_cancel_move_resumes_interrupted_start(self):
        self.command("backup", "--leave-stopped", self.dest)
        args = ("cancel-move", "--target-never-opened", "--effects-reconciled")
        with patch.dict(self.env, start=lambda: sys.exit("interrupted")), self.assertRaises(SystemExit):
            self.command(*args)
        self.assertFalse(self.serving)
        with self.assertRaises(SystemExit):
            self.command("cancel-move")
        self.command(*args)
        self.assertTrue(self.serving)
        self.assertEqual(self.fence_steps.count("login"), 1)

    def move_status(self):
        self.env["select_settings"](json.loads(self.env["settings"].read_text()))
        with patch("sys.stdout", new_callable=io.StringIO) as out:
            self.command("move-status")
        text = out.getvalue()
        self.assertNotIn(self.cfg["owner"], text)
        return text

    def start_then_timeout(self):
        self.service(True)
        raise SystemExit("not ready")

    def test_activation_status_survives_readiness_timeout(self):
        source = self.source_backup()
        self.command("restore", "--keep-closed", self.dest)
        marker = self.root / "pending-upgrade.json"
        pending = json.loads(marker.read_text())
        self.assertIn("Destination held", self.move_status())
        with patch.dict(self.env, root=source):
            self.command("handoff", "a" * 64, pending["receiver"])
        handoff = source / "handoff.json"
        self.errors["open"] = OSError("interrupted")
        with self.assertRaises(OSError):
            self.command("open-move", handoff)
        self.assertFalse(self.serving)
        with self.subTest(phase="before start"):
            self.assertIn("activation pending", self.move_status())
        del self.errors["open"]
        with patch.dict(self.env, start=self.start_then_timeout), self.assertRaisesRegex(SystemExit, "not ready"):
            self.command("open-move", handoff)
        self.assertTrue(self.serving)
        activating = marker.read_text()
        for legacy in (False, True):
            if legacy:
                # A previous installer selected the target without a phase flag.
                marker.write_text(json.dumps(pending))
            status = self.move_status()
            self.assertNotIn("Destination held", status)
            self.assertIn("may already be running", status)
            self.assertIn("open-move", status)
            self.assertIn(pending["receiver"], status)
            with self.assertRaises(SystemExit):
                self.command("abort-restore")
        marker.write_text(activating)
        self.command("open-move", handoff)
        self.assertFalse(marker.exists())
        with self.assertRaisesRegex(SystemExit, "No pending move"):
            self.command("move-status")

    def test_abort_status_survives_readiness_timeout(self):
        self.source_backup()
        self.serving = True
        with patch.dict(self.env, backup=lambda *_: sys.exit("disk full")), self.assertRaisesRegex(SystemExit, "disk full"):
            self.command("restore", "--keep-closed", self.dest)
        self.assertFalse(self.serving)
        with self.subTest(phase="before abort"):
            self.assertIn("restore pending", self.move_status())
        with patch.dict(self.env, start=self.start_then_timeout), self.assertRaisesRegex(SystemExit, "not ready"):
            self.command("abort-restore")
        self.assertTrue(self.serving)
        status = self.move_status()
        self.assertNotIn("Destination held", status)
        self.assertIn("may already be running", status)
        self.assertIn("abort-restore", status)
        with self.assertRaises(SystemExit):
            self.command("restore", "--keep-closed", self.dest)
        self.command("abort-restore")
        self.assertFalse((self.root / "pending-upgrade.json").exists())
        self.assertNotIn("open", self.calls)

    def test_legacy_destination_without_recovery_state_only_offers_retry(self):
        marker = self.root / "pending-upgrade.json"
        marker.write_text(json.dumps(dict(
            old="release", settings=self.cfg, manual=True, incoming=True,
        )))
        self.serving = False
        self.runtime.unlink()
        status = self.move_status()
        self.assertNotIn("abort-restore", status)
        self.assertIn("restore --keep-closed", status)
        with self.assertRaisesRegex(SystemExit, "No verified pre-restore state"):
            self.command("abort-restore")
        self.assertTrue(marker.exists())
        self.assertFalse(self.runtime.exists())
        self.assertFalse(self.serving)
        self.assertFalse(self.calls)

    def test_incoming_preflight_restores_local_database_state(self):
        self.source_backup()
        self.serving = False
        marker = self.root / "pending-upgrade.json"
        pid = self.env["pgdata"] / "postmaster.pid"
        pid.parent.mkdir()
        original_write = self.script["write"]

        def identity(statement):
            self.assertTrue(pid.exists())
            if failure == "identity":
                raise SystemExit("identity")
            return self.query(statement)

        def write(path, *args):
            if path == marker and failure == "journal":
                raise OSError("journal")
            original_write(path, *args)

        with patch.dict(
            self.env, local=True, local_pid=lambda: None,
            local_database=lambda: pid.touch(exist_ok=True),
            stop_local_database=lambda: pid.unlink(), query=identity, write=write,
            backup=lambda *_: sys.exit("backup"),
        ):
            for running in (False, True):
                for failure in ("identity", "journal", "backup"):
                    with self.subTest(running=running, failure=failure):
                        if running:
                            pid.touch()
                        else:
                            pid.unlink(missing_ok=True)
                        self.calls.clear()
                        with self.assertRaisesRegex((SystemExit, OSError), failure):
                            self.command("restore", "--keep-closed", self.dest)
                        if failure == "backup":
                            self.assertEqual(json.loads(marker.read_text())["database_running"], running)
                            self.command("abort-restore")
                        else:
                            self.assertNotIn("stop", self.calls)
                        self.assertFalse(marker.exists())
                        self.assertFalse(self.serving)
                        self.assertEqual(pid.exists(), running)

    def test_incoming_backup_preflight_and_abort(self):
        self.source_backup()
        self.serving = True
        self.calls.clear()
        with patch("shutil.disk_usage") as disk:
            disk.return_value.free = 0
            with self.assertRaisesRegex(SystemExit, "space"):
                self.command("restore", "--keep-closed", self.dest)
        self.assertNotIn("stop", self.calls)
        self.assertTrue(self.runtime.exists())

        def fail_backup(*args, **kw):
            if "--out" in args:
                raise OSError("disk full")
            return self.maintenance(*args, **kw)

        with patch.dict(self.env, maintenance=fail_backup), self.assertRaisesRegex(OSError, "disk full"):
            self.command("restore", "--keep-closed", self.dest)
        self.assertFalse(self.serving)
        with patch.dict(self.env, query=lambda _: json.dumps([self.store, 43])), self.assertRaises(SystemExit):
            self.command("abort-restore")
        self.assertFalse(self.runtime.exists())
        with patch.dict(self.env, start=lambda: sys.exit("interrupted")), self.assertRaises(SystemExit):
            self.command("abort-restore")
        self.assertIn("cancellation pending", self.move_status())
        with self.assertRaises(SystemExit):
            self.command("restore", "--keep-closed", self.dest)
        self.command("abort-restore")
        self.assertTrue(self.runtime.exists())
        self.assertTrue(self.serving)
        self.assertNotIn("open", self.calls)

    def test_abort_unselected_incoming_restore_preserves_stopped_service(self):
        self.source_backup()
        prior = self.cfg["owner"]
        self.serving = False
        original = self.script["write"]

        def interrupt(path, content, *args):
            if path.name == "pending-upgrade.json" and "receipt" in json.loads(content):
                raise KeyboardInterrupt
            original(path, content, *args)

        with patch.dict(self.env, write=interrupt), self.assertRaises(KeyboardInterrupt):
            self.command("restore", "--keep-closed", self.dest)
        self.assertIn("restore", self.calls)
        # Reload the original installation as a fresh invocation would.
        settings = self.env["settings"]
        original_settings = settings.read_text()
        settings.write_text(json.dumps(self.cfg))
        with self.assertRaises(SystemExit):
            self.command("abort-restore")
        self.assertFalse(self.runtime.exists())
        settings.write_text(original_settings)
        self.cfg.update(json.loads(original_settings))
        self.env["keys"] = self.cfg["keys"]
        self.command("abort-restore")
        self.assertEqual(self.cfg["owner"], prior)
        self.assertFalse(self.serving)
        self.assertNotIn("open", self.calls)
        self.assertFalse((self.root / "pending-upgrade.json").exists())

    def test_upgrade_preflight_fails_before_stop(self):
        self.errors["export"] = OSError("exit manifest too large")
        with self.assertRaisesRegex(OSError, "too large"):
            self.command("upgrade")
        self.assertEqual(self.calls, ["export"])
        self.assertTrue(self.runtime.exists())
        self.assertTrue(self.serving)
        self.assertFalse((self.root / "pending-upgrade.json").exists())

    def test_upgrade_checks_candidate_before_selection(self):
        import argparse

        self.receipt["format_version"] = 3
        initial = self.cfg["owner"]
        checks = []

        def maintenance(*args, **kw):
            if args[1] == "export":
                self.assertEqual(args[args.index("--format") + 1], "3")
            if "--check" in args:
                checks.append(self.cfg["owner"])
                if self.cfg["owner"] != initial:
                    raise OSError("candidate refused its own export")
            return self.maintenance(*args, **kw)

        with patch.dict(self.env, maintenance=maintenance, deploy=lambda _: None):
            with self.assertRaisesRegex(OSError, "candidate refused"):
                self.script["replace_store"](
                    argparse.Namespace(action="upgrade", format=3),
                    self.root / "candidate", lambda _: None,
                )
        self.assertEqual(checks, [initial, self.cfg["owner"]])
        self.assertNotEqual(self.cfg["owner"], initial)
        self.assertFalse(self.serving)
        self.assertEqual(json.loads(self.env["settings"].read_text())["owner"], initial)
        outcome = self.script["recover_store"](self.root / "pending-upgrade.json")
        self.assertEqual(outcome, "rolled_back")
        self.assertTrue(self.serving)
        self.assertEqual(self.cfg["owner"], initial)

    def test_preflight_reads_back_selected_format_and_checks_space(self):
        self.receipt["format_version"] = 3
        self.command("check-backup", "--format", 3)
        self.assertEqual(self.calls, ["export"])
        self.assertFalse(list(self.root.rglob(".merqa-backup-*")))
        with patch("shutil.disk_usage") as disk:
            disk.return_value.free = 0
            with self.assertRaisesRegex(SystemExit, "space"):
                self.command("upgrade", "--format", 3)
        self.assertTrue(self.serving)
        self.assertTrue(self.runtime.exists())

    def test_ordinary_backup_preserves_service_state(self):
        self.serving = False
        self.command("backup", self.dest)
        self.assertFalse(self.serving)
        self.assertNotIn("start", self.calls)
        self.serving = True
        self.errors["export"] = OSError("disk full")
        with self.assertRaises(OSError):
            self.command("backup", self.root / "another")
        self.assertTrue(self.serving)

    def test_final_snapshot_blocks_boot_updates_and_ordinary_start(self):
        self.command("backup", "--leave-stopped", self.dest)
        self.assertEqual(self.calls, ["stop", "export", "verify"])
        self.assertFalse(self.runtime.exists())
        self.assertFalse(self.serving)
        for op in ("start", "update-tick", "update-recover", "upgrade", "enable-updates"):
            with self.assertRaisesRegex(SystemExit, "move"):
                self.command(op)
        with self.assertRaises(SystemExit):
            self.command("cancel-move")
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertTrue(self.serving)
        self.assertTrue(self.runtime.exists())

    def test_interrupted_snapshot_and_unproven_lease_stay_closed(self):
        self.lease = ""
        with self.assertRaisesRegex(SystemExit, "writer"):
            self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.runtime.exists())
        self.assertEqual(self.calls, ["stop"])
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.lease = "1"
        self.errors["export"] = KeyboardInterrupt
        with self.assertRaises(KeyboardInterrupt):
            self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.runtime.exists())
        self.assertFalse(self.dest.exists())
        self.assertFalse(self.serving)
        with self.assertRaises(SystemExit):
            self.command("handoff", self.receipt["manifest_sha256"], "c" * 32)

    def test_handoff_binds_receipt_and_forbids_rollback(self):
        self.command("backup", "--leave-stopped", self.dest)
        with self.assertRaises(SystemExit):
            self.command("handoff", "b" * 64, "c" * 32)
        self.assertFalse((self.root / "handoff.json").exists())
        self.command("handoff", self.receipt["manifest_sha256"], "c" * 32)
        self.assertTrue((self.root / "handoff.json").exists())
        with self.assertRaises(SystemExit):
            self.command("handoff", self.receipt["manifest_sha256"], "d" * 32)
        with self.assertRaises(SystemExit):
            self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertFalse(self.serving)
        self.assertFalse(self.runtime.exists())

    def test_interrupted_handoff_only_reissues_to_same_receiver(self):
        self.command("backup", "--leave-stopped", self.dest)
        original = self.script["write"]

        def write(path, content, *args):
            if path.name == "handoff.json":
                raise KeyboardInterrupt
            original(path, content, *args)

        with patch.dict(self.env, write=write), self.assertRaises(KeyboardInterrupt):
            self.command("handoff", "a" * 64, "c" * 32)
        self.assertFalse((self.root / "handoff.json").exists())
        with self.assertRaises(SystemExit):
            self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        with self.assertRaises(SystemExit):
            self.command("handoff", "a" * 64, "d" * 32)
        with patch("sys.stdout", new_callable=io.StringIO) as out:
            self.command("move-status")
            self.assertIn("c" * 32, out.getvalue())
            self.assertNotIn(json.loads((self.root / "move.json").read_text())["proof"], out.getvalue())
        self.command("handoff", "a" * 64, "c" * 32)
        self.assertTrue((self.root / "handoff.json").exists())

    def source_backup(self):
        source = self.root / "source"
        source.mkdir()
        (source / "runtime.env").write_text("source only")
        with patch.dict(self.env, root=source):
            self.command("backup", "--leave-stopped", self.dest)
        return source

    def test_stripped_move_file_never_opens_final_zip(self):
        self.source_backup()
        (self.dest / "move.json").unlink()
        self.calls.clear()
        with self.assertRaisesRegex(SystemExit, "move"):
            self.command("restore", self.dest)
        self.assertNotIn("restore", self.calls)
        self.assertNotIn("open", self.calls)

    def test_final_fence_stops_expired_holder_and_only_cancel_reenables(self):
        self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.allowed)
        self.assertEqual(self.fence_steps, ["deny", "retire"])
        self.allowed = True
        with self.assertRaisesRegex(SystemExit, "login"):
            self.command("handoff", "a" * 64, "c" * 32)
        self.allowed = False
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertTrue(self.allowed)
        self.assertEqual(self.fence_steps, ["deny", "retire", "login"])

    def test_locked_native_witness_blocks_snapshot_despite_expired_lease(self):
        witness = self.data / "run/lease-retired.lock"
        witness.parent.mkdir()
        with witness.open("wb") as child:
            fcntl.flock(child, fcntl.LOCK_EX)
            with self.assertRaisesRegex(SystemExit, "writer"):
                self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.dest.exists())
        self.assertFalse(self.allowed)
        self.command("backup", "--leave-stopped", self.dest)
        self.assertTrue(self.dest.exists())

    def test_cancel_after_login_commit_can_resume_without_granting_twice(self):
        self.command("backup", "--leave-stopped", self.dest)
        def stop_after_commit(statement):
            value = self.query(statement)
            if "ALTER ROLE mq_runtime LOGIN" in statement:
                raise KeyboardInterrupt
            return value

        with patch.dict(self.env, query=stop_after_commit), self.assertRaises(KeyboardInterrupt):
            self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertFalse(self.serving)
        self.assertTrue(self.allowed)
        with self.assertRaises(SystemExit):
            self.command("handoff", "a" * 64, "c" * 32)
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertTrue(self.serving)
        self.assertEqual(self.fence_steps.count("login"), 1)

    def test_external_cluster_never_changes_login_authority(self):
        self.cfg["external"] = True
        with self.assertRaisesRegex(SystemExit, "login"):
            self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.dest.exists())
        self.allowed = False
        self.command("backup", "--leave-stopped", self.dest)
        self.assertNotIn("deny", self.fence_steps)
        self.allowed = True
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertNotIn("login", self.fence_steps)

    def test_interrupted_role_change_retries_without_losing_gate(self):
        def stop_after_commit(statement):
            value = self.query(statement)
            if "NOLOGIN" in statement:
                raise KeyboardInterrupt
            return value

        with patch.dict(self.env, query=stop_after_commit), self.assertRaises(KeyboardInterrupt):
            self.command("backup", "--leave-stopped", self.dest)
        self.assertFalse(self.allowed)
        self.assertFalse(self.serving)
        self.command("backup", "--leave-stopped", self.dest)
        self.assertEqual(self.fence_steps, ["deny", "retire"])
        self.command("cancel-move", "--target-never-opened", "--effects-reconciled")
        self.assertTrue(self.allowed)

    def test_retry_restore_preserves_incoming_keys_after_restart(self):
        incoming = self.store
        self.cfg["keys"]["SEALING_KEY"] = "source-key"
        source = self.source_backup()
        target = "00000000-0000-4000-8000-000000000002"
        self.cfg["keys"].update(MERQA_STORE_ID=target, SEALING_KEY="destination-key")
        self.script["save"]()
        self.store = target
        self.receipt["store_id"] = target

        def restart():
            self.cfg.update(json.loads(self.env["settings"].read_text()))
            self.env["keys"] = self.cfg["keys"]

        def maintenance(*args, **kwargs):
            self.store = self.env["keys"]["MERQA_STORE_ID"]
            self.receipt["store_id"] = self.store
            return self.maintenance(*args, **kwargs)

        self.errors["restore"] = OSError("interrupted")
        with patch.dict(self.env, maintenance=maintenance):
            with self.assertRaises(OSError):
                self.command("restore", "--keep-closed", self.dest)
            del self.errors["restore"]
            restart()
            self.store = target
            self.command("restore", "--keep-closed", self.dest)
            pending = json.loads((self.root / "pending-upgrade.json").read_text())
            self.assertEqual(pending["target"]["keys"]["MERQA_STORE_ID"], incoming)
            self.assertEqual(pending["target"]["keys"]["SEALING_KEY"], "source-key")
            with patch.dict(self.env, root=source):
                self.command("handoff", "a" * 64, pending["receiver"])
            restart()
            self.command("open-move", source / "handoff.json")
            restart()
            self.assertEqual(self.env["keys"]["MERQA_STORE_ID"], incoming)
            self.assertEqual(self.env["keys"]["SEALING_KEY"], "source-key")
            self.assertTrue(self.serving)

    def test_mixed_generation_move_stays_closed(self):
        self.source_backup()
        move = self.dest / "move.json"
        original = move.read_text()
        move.write_text(json.dumps(dict(json.loads(original), manifest_sha256="b" * 64)))
        with self.assertRaisesRegex(SystemExit, "keep-closed"):
            self.command("restore", self.dest)
        with self.assertRaisesRegex(SystemExit, "receipt differs"):
            self.command("restore", "--keep-closed", self.dest)
        self.assertFalse(self.runtime.exists())
        self.assertFalse(self.serving)
        self.assertNotIn("open", self.calls)
        with self.assertRaises(SystemExit):
            self.command("start")
        self.assertFalse(list(self.root.glob("incoming-move-*")))
        move.write_text(original)
        self.command("restore", "--keep-closed", self.dest)
        self.assertFalse(self.serving)
        self.assertEqual(len(list(self.root.glob("incoming-move-*"))), 1)

    def test_destination_only_opens_on_explicit_handoff(self):
        source = self.source_backup()
        self.command("restore", "--keep-closed", self.dest)
        self.assertFalse(self.serving)
        self.assertFalse(self.runtime.exists())
        self.assertNotIn("open", self.calls)
        with self.assertRaises(SystemExit):
            self.command("start")
        pending = json.loads((self.root / "pending-upgrade.json").read_text())
        with patch("sys.stdout", new_callable=io.StringIO) as out:
            self.command("move-status")
            self.assertIn(pending["receiver"], out.getvalue())
            self.assertNotIn(self.cfg["owner"], out.getvalue())
        with patch.dict(self.env, root=source):
            self.command("handoff", "a" * 64, pending["receiver"])
        with self.assertRaises(SystemExit):
            self.command("abort-restore")
        handoff = source / "handoff.json"
        wrong = self.root / "wrong.json"
        for key in ("manifest_sha256", "proof", "receiver"):
            wrong.write_text(json.dumps(dict(json.loads(handoff.read_text()), **{key: "invalid"})))
            with self.assertRaisesRegex(SystemExit, "handoff"):
                self.command("open-move", wrong)
        self.assertNotIn("open", self.calls)
        self.assertIn("Destination held", self.move_status())
        self.errors["open"] = OSError("storage unavailable")
        with self.assertRaises(OSError):
            self.command("open-move", handoff)
        self.assertFalse(self.serving)
        self.assertFalse(self.runtime.exists())
        del self.errors["open"]
        self.command("open-move", handoff)
        self.assertTrue(self.serving)
        self.assertEqual(self.calls[-2:], ["open", "start"])
        self.assertNotIn("/source", self.cfg["owner"])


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

    def native(self, start, indexed=False):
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
            if indexed:
                (path / "archive-formats.json").write_text("[2,3]")

        if indexed:
            (old / "archive-formats.json").write_text("[2,3]")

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
            probe_backup=lambda version: ({"schema_version": 92, "format_version": version}, 1024),
            maintenance=lambda *args, **kwargs: sp.CompletedProcess(args, 0, "{}"),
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

    def test_update_worker_pins_indexed_backup_and_probe(self):
        worker = self.native(lambda: None, indexed=True)
        operations = []

        def probe(version):
            operations.append(("probe", version))
            return {"schema_version": 93, "format_version": 3}, 1024

        with patch.dict(
            self.replace_store.__globals__, probe_backup=probe,
            backup=lambda dest, version: operations.append(("backup", version)),
        ):
            worker.install(self.release, worker.progress)
        self.assertEqual(operations, [("probe", None), ("backup", 3), ("probe", 3)])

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
