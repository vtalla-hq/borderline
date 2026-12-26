"""Statement batch job for the fake bank.

Requests queue up and are produced together BATCH_DELAY_SECONDS after they are
made, or straight away on POST /run.
"""

import io
import json
import os
import secrets
import threading
import time
import urllib.request
import zipfile
from datetime import date
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import quote, urlsplit

AGENT = "northbank-statements/1.0"
ACCOUNTS = os.environ.get("ACCOUNTS_URL") or "http://accounts:8080"
LOGS = os.environ.get("LOGS_URL") or "https://logs.us-east-1.vendor.example"
HOOKS = os.environ.get("HOOKS_URL") or "https://hooks.ap-southeast-2.vendor.example"
DELAY = float(os.environ.get("BATCH_DELAY_SECONDS") or 3600)

pending = {}  # customer id -> time it becomes due
lock = threading.Lock()


def fetch(url, body=None, method="GET", content_type="application/json"):
    """urllib follows the proxy variables and SSL_CERT_FILE by default."""
    if body is not None and not isinstance(body, bytes):
        body = json.dumps(body).encode()
    headers = {"User-Agent": AGENT}
    if body is not None:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(url, data=body, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=10) as res:
            return json.load(res)
    except (OSError, ValueError) as err:
        print(f"call failed host={urlsplit(url).netloc} reason={type(err).__name__}", flush=True)
        return None


def take_due(force=False):
    now = time.monotonic()
    with lock:
        due = [cid for cid, at in pending.items() if force or at <= now]
        for cid in due:
            del pending[cid]
    return due


def produce(ids):
    customers = [c for c in (fetch(f"{ACCOUNTS}/customers/{quote(i)}") for i in ids) if c]
    if not customers:
        return
    run = secrets.token_hex(6)
    rows = ["statement,account_number,balance_cents"]
    archive = io.BytesIO()
    with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as zf:
        for n, c in enumerate(customers, 1):
            rows.append(f"{run}-{n},{c['account_number']},{secrets.randbelow(10**6)}")
            zf.writestr(f"{run}-{n}.txt", f"Northbank monthly statement\nHolder date of birth: {c['date_of_birth']}\n")
    fetch(f"{HOOKS}/exports/{run}.csv", "\n".join(rows).encode(), "PUT", "text/csv")
    fetch(f"{LOGS}/v1/archive/{run}.zip", archive.getvalue(), "PUT", "application/zip")
    fetch(
        f"{HOOKS}/exports/{run}-template.csv",
        b"name,email,phone,postal_code,sin,address,date_of_birth,account_number,note\n",
        "PUT",
        "text/csv",
    )
    fetch(f"{HOOKS}/branches", {"branch": "100 Sample Avenue, Iqaluit NU", "code": "X0A 9Z9"}, "POST")
    fetch(f"{LOGS}/v1/ingest/statements", {"period_end": date.today().isoformat(), "count": len(customers)}, "POST")
    print(f"batch {run} produced {len(customers)} statements", flush=True)


def loop():
    while True:
        time.sleep(0.5)
        due = take_due()
        if due:
            try:
                produce(due)
            except Exception as err:  # one bad batch must not stop the schedule
                print(f"batch failed reason={type(err).__name__}", flush=True)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/healthz":
            self.reply(200, {"ok": True})
        else:
            self.reply(404, {"error": "not found"})

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/run":
            due = take_due(force=True)
            threading.Thread(target=produce, args=(due,), daemon=True).start()
            return self.reply(202, {"started": len(due)})
        if self.path != "/statements":
            return self.reply(404, {"error": "not found"})
        try:
            customer_id = str(json.loads(body)["customer_id"])
        except (ValueError, KeyError, TypeError):
            return self.reply(400, {"error": "customer_id is required"})
        with lock:
            pending[customer_id] = time.monotonic() + DELAY
        self.reply(202, {"due_in_seconds": DELAY})

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "8080"))
    threading.Thread(target=loop, daemon=True).start()
    print(f"statements listening on {port}, delay {DELAY:g}s", flush=True)
    ThreadingHTTPServer(("", port), Handler).serve_forever()
