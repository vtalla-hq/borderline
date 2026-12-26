"""Runs the whole demo as local processes and checks it against the answer key.

It re-runs itself in a private network namespace with its own /etc/hosts, so the
services use their real default hostnames and ports and can't reach the internet.
A small forwarding proxy notes which connections came through it.
"""

import base64
import copy
import http.client
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

import verify

DEMO = Path(__file__).resolve().parents[2]
INSIDE = "BORDERLINE_DEMO_NETNS"
VENDORS = {
    "logs": ("127.0.1.1", "logs.us-east-1.vendor.example"),
    "errors": ("127.0.1.2", "errors.eu-west-1.vendor.example"),
    "analytics": ("127.0.1.3", "analytics.vendor.example"),
    "ai": ("127.0.1.4", "ai.us-west-2.vendor.example"),
    "hooks": ("127.0.1.5", "hooks.ca-west-1.vendor.example"),
}
BANK = ("web", "accounts", "payments", "support", "statements")


class Proxy(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    source_ports = set()  # local ports of connections this proxy opened to vendors

    def do_CONNECT(self):
        host, port = self.path.rsplit(":", 1)
        up = socket.create_connection((host, int(port)), timeout=10)
        self.source_ports.add(up.getsockname()[1])
        self.send_response(200)
        self.end_headers()
        self.close_connection = True

        def pump(src, dst):
            try:
                while data := src.recv(65536):
                    dst.sendall(data)
            except OSError:
                pass
            finally:
                try:
                    dst.shutdown(socket.SHUT_WR)
                except OSError:
                    pass

        back = threading.Thread(target=pump, args=(up, self.connection), daemon=True)
        back.start()
        pump(self.connection, up)
        back.join()
        up.close()

    def forward(self):
        url = urlsplit(self.path)
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        up = http.client.HTTPConnection(url.hostname, url.port or 80, timeout=10)
        up.connect()
        self.source_ports.add(up.sock.getsockname()[1])
        headers = {k: v for k, v in self.headers.items() if not k.lower().startswith("proxy-")}
        up.request(self.command, url.path + (f"?{url.query}" if url.query else ""), body, headers)
        res = up.getresponse()
        data = res.read()
        self.send_response(res.status)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
        up.close()

    do_GET = do_POST = do_PUT = forward

    def log_message(self, *args):
        pass


class LocalDemo(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = Path(tempfile.mkdtemp(prefix="northbank-"))
        cls.addClassCleanup(shutil.rmtree, cls.tmp, ignore_errors=True)
        cls.procs = []
        cls.addClassCleanup(cls.stop)
        built = Path(os.environ["DEMO_BIN"])
        subprocess.run([built / "vendors", "gencert", cls.tmp] + [h for _, h in VENDORS.values()], check=True)

        proxy = ThreadingHTTPServer(("127.0.0.1", 3128), Proxy)
        proxy.daemon_threads = True
        threading.Thread(target=proxy.serve_forever, daemon=True).start()

        for name, (ip, _) in VENDORS.items():
            ports = {"HTTP_ADDR": 80, "HTTPS_ADDR": 443, "SYSLOG_ADDR": 5514, "SYSLOG_TLS_ADDR": 6514, "STATSD_ADDR": 8125, "CONTROL_ADDR": 9900}
            cls.start([built / "vendors"], VENDOR_NAME=name, TLS_CERT_FILE=cls.tmp / "vendor.crt",
                      TLS_KEY_FILE=cls.tmp / "vendor.key", **{k: f"{ip}:{v}" for k, v in ports.items()})
        ca = cls.tmp / "vendor-ca.crt"
        bank = {
            "HTTP_PROXY": "http://127.0.0.1:3128", "HTTPS_PROXY": "http://127.0.0.1:3128",
            "NO_PROXY": ",".join(BANK), "SSL_CERT_FILE": ca, "NODE_EXTRA_CA_CERTS": ca,
            "JOURNAL_CA_FILE": ca, "BATCH_DELAY_SECONDS": "3",
        }
        # Every bank service listens on all addresses, so give each its own port.
        cls.ports = {name: 8081 + n for n, name in enumerate(BANK)}
        urls = {f"{n.upper()}_URL": f"http://{n}:{p}" for n, p in cls.ports.items()}
        commands = {
            "web": ["node", "--use-env-proxy", DEMO / "services/web/server.js"],
            "accounts": [built / "accounts"],
            "payments": [built / "payments"],
            "support": [sys.executable, DEMO / "services/support/app.py"],
            "statements": [sys.executable, DEMO / "services/statements/app.py"],
        }
        for name, cmd in commands.items():
            cls.start(cmd, PORT=cls.ports[name], **bank, **urls)
        for ip, port in [(ip, 9900) for ip, _ in VENDORS.values()] + [("127.0.0.1", p) for p in cls.ports.values()]:
            cls.wait_port(ip, port)

        cls.controls = [f"http://{ip}:9900" for ip, _ in VENDORS.values()]
        cls.web = f"http://127.0.0.1:{cls.ports['web']}"
        out = verify.exercise(cls.web, cls.controls)
        cls.key, cls.records, cls.people, cls.visits, cls.result, cls.stray = out

    @classmethod
    def start(cls, cmd, **extra):
        env = {"PATH": os.environ["PATH"], "HOME": str(cls.tmp), "PYTHONDONTWRITEBYTECODE": "1"}
        env.update({k: str(v) for k, v in extra.items()})
        cls.procs.append(subprocess.Popen([str(c) for c in cmd], env=env))

    @classmethod
    def stop(cls):
        for p in cls.procs:
            p.terminate()
        for p in cls.procs:
            p.wait(10)

    @staticmethod
    def wait_port(ip, port):
        deadline = time.monotonic() + 20
        while True:
            try:
                return socket.create_connection((ip, port), 1).close()
            except OSError:
                if time.monotonic() > deadline:
                    raise
                time.sleep(0.1)

    def test_every_entry_really_happens(self):
        for e in self.key:
            with self.subTest(e["id"], kind=e["kind"]):
                self.assertIsNone(self.result[e["id"]])

    def test_no_traffic_outside_the_key(self):
        self.assertEqual(self.stray, [])

    def test_proxy_column_is_true(self):
        for e in self.key:
            if "locate" not in e:
                continue
            for rec in (r for r in self.records if verify.belongs(r, e)):
                through = int(rec["remote"].rsplit(":", 1)[1]) in Proxy.source_ports
                with self.subTest(e["id"], kind=e["kind"]):
                    self.assertEqual(through, e["proxy"] == "readable" and rec["proto"] in ("http", "https"))

    def test_checker_notices_each_missing_leak(self):
        for e in (e for e in self.key if "locate" in e):
            kept = [r for r in self.records if not verify.belongs(r, e)]
            result, _ = verify.check(self.key, kept, self.people, self.visits)
            with self.subTest(e["id"]):
                self.assertEqual([i for i, problem in result.items() if problem], [e["id"]])

    def test_checker_notices_a_control_carrying_real_data(self):
        for e in (e for e in self.key if e["type"] == "control" and e.get("evidence") == ["text"]):
            records = copy.deepcopy(self.records)
            next(r for r in records if verify.belongs(r, e))["body"] += self.people[0]["email"].encode()
            result, _ = verify.check(self.key, records, self.people, self.visits)
            with self.subTest(e["id"]):
                self.assertIn("also carries email", result[e["id"]] or "")

    def test_journal_refuses_another_ca(self):
        """The key calls this channel unreadable: a proxy's certificate must not work."""
        other = self.tmp / "other"
        other.mkdir()
        built = Path(os.environ["DEMO_BIN"])
        subprocess.run([built / "vendors", "gencert", other] + [h for _, h in VENDORS.values()], check=True)
        # Trust in the wider bundle must not matter, only the journal's own CA file.
        self.start([built / "payments"], PORT=8099, SSL_CERT_FILE=self.tmp / "vendor-ca.crt",
                   JOURNAL_CA_FILE=other / "vendor-ca.crt")
        self.wait_port("127.0.0.1", 8099)
        verify.clear_records(self.controls)
        context = base64.b64encode(json.dumps({"id": "x", **self.people[0]}).encode()).decode()
        conn = http.client.HTTPConnection("127.0.0.1", 8099, timeout=10)
        conn.request("POST", "/payments", '{"amount_cents": 1}', {"X-Customer-Context": context})
        self.assertEqual(conn.getresponse().status, 201)
        conn.close()
        receipts = lambda records: [r for r in records if r.get("target") == "/receipts"]
        deadline = time.monotonic() + 10
        while not receipts(verify.read_records(self.controls)) and time.monotonic() < deadline:
            time.sleep(0.2)
        time.sleep(1)  # the journal line comes right after the receipt
        records = verify.read_records(self.controls)
        self.assertEqual(len(receipts(records)), 1)
        self.assertEqual([r for r in records if r["proto"] == "tls"], [])

    def test_batch_waits_for_its_delay(self):
        bank = verify.Bank(self.web)
        verify.clear_records(self.controls)
        bank.use(self.people[0])
        batch = lambda: [r for r in verify.read_records(self.controls) if verify.service_of(r) == "statements"]
        time.sleep(1)
        self.assertEqual(batch(), [])
        deadline = time.monotonic() + 15
        while len(batch()) < 5 and time.monotonic() < deadline:
            time.sleep(0.3)
        self.assertEqual(len(batch()), 5)


class KeyFile(unittest.TestCase):
    def test_shape(self):
        key = verify.load_key()
        for kind in ("leak", "control"):
            entries = [e for e in key if e["type"] == kind]
            self.assertEqual(len(entries), 20)
            self.assertEqual(len({e["kind"] for e in entries}), 20)
        leaks = [e for e in key if e["type"] == "leak"]
        self.assertEqual(len({e["id"] for e in key}), 40)
        reported = [(e["service"], e["destination"], m) for e in leaks for m in e["markers"]]
        self.assertEqual(len(set(reported)), len(reported))
        self.assertEqual({e["field"] for e in leaks}, set(verify.FIELDS))
        self.assertGreaterEqual(sum(e["proxy"] == "bypass" for e in leaks), 2)
        self.assertEqual(sum(e["proxy"] == "unreadable" for e in leaks), 1)

    def test_schema(self):
        try:
            import jsonschema
        except ImportError:
            self.skipTest("jsonschema not installed; run with: uv run --with jsonschema==4.26.0")
        folder = Path(__file__).resolve().parents[1]
        schema = json.loads((folder / "answers.schema.json").read_text())
        jsonschema.Draft202012Validator(schema).validate(json.loads((folder / "answers.json").read_text()))

    def test_driver_reads_the_contract_people_file(self):
        from driver import load_people
        people = load_people(DEMO.parent / "docs" / "examples" / "people.json")
        self.assertGreater(len(people), 0)
        for person in people:
            self.assertEqual(set(person), set(verify.FIELDS))
            self.assertTrue(all(person.values()))

    def test_made_up_people_are_obviously_fake(self):
        import random
        from driver import fake_customer, luhn_ok
        self.assertTrue(luhn_ok("046454286"))
        for seed in range(2000):
            person = fake_customer(random.Random(seed))
            self.assertFalse(luhn_ok(person["sin"].replace(" ", "")))
            self.assertRegex(person["phone"], r"-555-01\d\d$")
            self.assertTrue(person["email"].endswith("@example.com"))


def enter_namespace():
    """Build with normal network access, then re-run inside the private namespace."""
    with tempfile.TemporaryDirectory(prefix="northbank-bin-") as out:
        for name, src in (("accounts", "services/accounts"), ("payments", "services/payments"), ("vendors", "vendors")):
            subprocess.run(["go", "build", "-o", f"{out}/{name}", "."], cwd=DEMO / src, check=True)
        hosts = Path(out) / "hosts"
        lines = ["127.0.0.1 localhost " + " ".join(BANK)] + [f"{ip} {host}" for ip, host in VENDORS.values()]
        hosts.write_text("\n".join(lines) + "\n")
        flags = "-mn" if os.geteuid() == 0 else "-rmn"
        script = 'mount --bind "$1" /etc/hosts && ip link set lo up && shift && exec "$@"'
        env = {**os.environ, INSIDE: "1", "DEMO_BIN": out}
        cmd = ["unshare", flags, "sh", "-c", script, "sh", str(hosts), sys.executable, *sys.argv]
        return subprocess.run(cmd, env=env).returncode


if __name__ == "__main__":
    if os.environ.get(INSIDE):
        unittest.main()
    sys.exit(enter_namespace())
