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


if __name__ == "__main__":
    unittest.main()
