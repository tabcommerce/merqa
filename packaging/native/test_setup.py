"""Run from the checkout with python3 -m unittest discover -s packaging/native."""

from html.parser import HTMLParser
import http.client
import json
import threading
import unittest
from unittest.mock import patch
import setup_wizard as wizard


class SetupTests(unittest.TestCase):
    def test_setup_language_and_outbound_fields(self):
        choices, fields = [], []

        class WizardPage(HTMLParser):
            def handle_starttag(self, tag, attrs):
                props = dict(attrs)
                if tag == "html":
                    self.language = props["lang"]
                if tag == "button" and "data-lang" in props:
                    choices.append(props["data-lang"])
                if tag == "form" and "action" in props:
                    self.action = props["action"]
                    self.method = props["method"]
                if tag in ("input", "select", "textarea", "button") and "name" in props:
                    fields.append(props["name"])

        page = WizardPage()
        page.feed((wizard.HERE / "setup.html").read_text())
        self.assertEqual(page.language, "en")
        self.assertEqual(choices, ["en", "zh-CN"])
        self.assertEqual(page.action, "https://setup.merqa.app/connect")
        self.assertEqual(page.method, "post")
        self.assertCountEqual(fields, ["shop", "lang"])

    def test_public_link(self):
        self.assertEqual(
            wizard.address(["127.0.0.1", "10.1.0.1", "8.8.8.8"]), "8.8.8.8"
        )
        self.assertEqual(
            wizard.address(["2606:4700:4700::1111"]), "2606:4700:4700::1111"
        )
        for ips in [["::1"], ["192.168.1.1"], ["100.64.0.1"], ["224.0.0.1"]]:
            with self.assertRaises(ValueError):
                wizard.address(ips)

    def test_domain(self):
        self.assertEqual(
            wizard.plan(" HTTPS://Shop.EXAMPLE.com/ "),
            ("shop.example.com", "admin.shop.example.com"),
        )
        for name in (
            "*.example.org",
            "admin",
            "a..com",
            "example.org@evil.net",
            "1.1.1.1",
            "a.com:8080",
            "a.com/path",
            "-foo.com",
            "a.co\nb.cc",
        ):
            with self.assertRaises(ValueError, msg=name):
                wizard.plan(name)

    def test_dns(self):
        with patch.object(wizard, "resolve", return_value={"8.8.8.8", "127.0.0.1"}):
            self.assertFalse(wizard.matches("x.test", "8.8.8.8"))
        with patch.object(wizard, "resolve", return_value={"8.8.8.8"}):
            self.assertTrue(wizard.matches("x.test", "8.8.8.8"))

    def test_access_and_completion(self):
        calls = []
        with wizard.Setup(
            ("127.0.0.1", 0),
            "8.8.8.8",
            lambda *a: calls.append(a[:3]) or {"admin": "https://admin.a.com/"},
        ) as svc:

            def post(
                path="/api/check",
                auth=True,
                origin="https://8.8.8.8",
                host="8.8.8.8",
                payload=None,
            ):
                conn = http.client.HTTPConnection(*svc.server_address, timeout=3)
                h = {"Origin": origin, "Host": host, "Content-Type": "application/json"}
                if auth:
                    h["Authorization"] = "Bearer " + svc.secret
                conn.request("POST", path, json.dumps(payload or {"shop": "a.com"}), h)
                r = conn.getresponse()
                content = r.read()
                self.assertNotIn(svc.secret.encode(), content)
                self.assertEqual(r.getheader("Cache-Control"), "no-store")
                conn.close()
                return r.status

            th = threading.Thread(target=svc.serve_forever, daemon=True)
            th.start()
            self.addCleanup(svc.shutdown)
            with patch.object(
                wizard, "resolve", side_effect=AssertionError("premature DNS lookup")
            ):
                self.assertEqual(post("/api/plan"), 200)
            with patch.object(wizard, "resolve", return_value={"8.8.8.8"}):
                self.assertEqual(post(auth=False), 403)
                self.assertEqual(post(host="bad"), 403)
                self.assertEqual(post(origin="https://elsewhere.com"), 403)
                self.assertEqual(post(payload={"shop": "bad"}), 400)
                self.assertEqual(post(), 200)
                self.assertEqual(
                    post("/api/install", payload={"shop": "a.com", "empty": "yes"}), 400
                )
                self.assertEqual(calls, [])
                self.assertEqual(post("/api/install"), 200)
                self.assertEqual(post("/api/install"), 409)
                self.assertEqual(calls, [("a.com", "admin.a.com", False)])
                svc.deadline = 0
                self.assertEqual(post(), 403)
            svc.shutdown()
