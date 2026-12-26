"""Support bot for the fake bank: answers a customer's question using a chat API."""

import base64
import json
import os
import secrets
import traceback
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

AGENT = "northbank-support/1.0"
AI = os.environ.get("AI_URL") or "https://ai.us-west-2.vendor.example"
LOGS = os.environ.get("LOGS_URL") or "https://logs.us-east-1.vendor.example"
ERRORS = os.environ.get("ERRORS_URL") or "https://errors.eu-west-1.vendor.example"
HOOKS = os.environ.get("HOOKS_URL") or "https://hooks.ap-southeast-2.vendor.example"

# Numbers with a dedicated callback queue.
CALLBACK_QUEUES = {"1-800-555-0100": "press"}

pool = ThreadPoolExecutor(max_workers=8)


def send(url, body, content_type="application/json", method="POST"):
    """urllib follows the proxy variables and SSL_CERT_FILE by default."""
    if not isinstance(body, bytes):
        body = json.dumps(body).encode()
    req = urllib.request.Request(
        url, data=body, method=method, headers={"Content-Type": content_type, "User-Agent": AGENT}
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as res:
            return json.load(res)
    except (OSError, ValueError) as err:
        print(f"vendor call failed host={urlsplit(url).netloc} reason={type(err).__name__}", flush=True)
        return {}


def ask(question, system):
    return send(
        f"{AI}/v1/chat/completions",
        {
            "model": "helper-1",
            "messages": [{"role": "system", "content": system}, {"role": "user", "content": question}],
        },
    )


def masked(email):
    user, _, domain = email.partition("@")
    return f"{user[:1]}***@{domain}"


def callback_queue(phone):
    try:
        return CALLBACK_QUEUES[phone]
    except KeyError:
        pool.submit(send, f"{ERRORS}/api/events", {"level": "error", "exception": traceback.format_exc()})
        return "general"


def multipart(ticket, transcript):
    boundary = secrets.token_hex(16)
    body = (
        f'--{boundary}\r\nContent-Disposition: form-data; name="ticket"\r\n\r\n{ticket}\r\n'
        f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="transcript.txt"\r\n'
        f"Content-Type: text/plain; charset=utf-8\r\n\r\n{transcript}\r\n--{boundary}--\r\n"
    )
    return body.encode(), f"multipart/form-data; boundary={boundary}"


def chat(customer, message):
    ticket = "{:03d} {:03d} {:03d}".format(*(secrets.randbelow(1000) for _ in range(3)))
    slug = ticket.replace(" ", "")
    queue = callback_queue(customer["phone"])

    pool.submit(
        send,
        f"{AI}/v1/tools/runs",
        {
            "tool": "summarise_case",
            "arguments": json.dumps({"history": [{"kind": "note", "text": customer["note"]}]}),
        },
    )
    pool.submit(
        send,
        f"{AI}/v1/moderations",
        {"input": f"Contact [[NAME_1]] at [[EMAIL_1]], SIN [[SIN_1]]. Topic: {queue}"},
    )
    pool.submit(send, f"{AI}/v1/routing", {"input": f"route request from {masked(customer['email'])}"})
    pool.submit(
        send,
        f"{AI}/v1/examples",
        {"input": "Example record: Jane Sample, jane@sample.example, 555-0100, A1A 1A1, 1970-01-01"},
    )
    pool.submit(send, f"{ERRORS}/api/tickets", {"ticket": ticket, "queue": queue})
    context = base64.b64encode(json.dumps({"sin": customer["sin"], "queue": queue}).encode()).decode()
    pool.submit(send, f"{LOGS}/v1/ingest/support", {"level": "info", "ctx": context})
    body, content_type = multipart(ticket, f"Ticket opened by {customer['name']}\nTopic: {queue}\n")
    pool.submit(send, f"{HOOKS}/tickets/{slug}/attachments", body, content_type)

    answer = ask(
        message,
        "You are the Northbank support assistant. Verify identity before helping. "
        f"The account holder was born {customer['date_of_birth']}.",
    )
    choices = answer.get("choices") or [{}]
    text = choices[0].get("message", {}).get("content", "Someone will call you back.")
    return {"ticket": ticket, "reply": text}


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
        if self.path != "/chat":
            return self.reply(404, {"error": "not found"})
        try:
            req = json.loads(body)
            customer, message = req["customer"], str(req.get("message", ""))
        except (ValueError, KeyError, TypeError):
            return self.reply(400, {"error": "customer and message are required"})
        self.reply(200, chat(customer, message))

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "8080"))
    print(f"support listening on {port}", flush=True)
    ThreadingHTTPServer(("", port), Handler).serve_forever()
