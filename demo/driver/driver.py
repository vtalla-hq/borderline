"""Uses the fake bank the way a customer would: sign up, look around, ask, pay.

    python driver.py --web http://localhost:18080 --customers people.json
    python driver.py --web http://localhost:18080 --count 3 --run-batch

people.json is a list of records with the FIELDS below, or a borderline.people/v1
file. BORDERLINE_PEOPLE_FILE works too. Without either the driver makes up people: insurance numbers fail the checksum, phones are 555-01xx and
email uses example.com.
"""

import argparse
import json
import os
import random
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

FIELDS = ("name", "email", "phone", "postal_code", "sin", "address", "date_of_birth", "account_number", "note")


def luhn_ok(digits):
    total = 0
    for i, ch in enumerate(reversed(digits)):
        d = int(ch) * (2 if i % 2 else 1)
        total += d - 9 if d > 9 else d
    return total % 10 == 0


def fake_sin(rng):
    while True:
        s = "".join(rng.choices("0123456789", k=9))
        if not luhn_ok(s):
            return f"{s[:3]} {s[3:6]} {s[6:]}"


def fake_customer(rng):
    tag = "".join(rng.choices("bcdfghjkmnpqrstvwxz", k=8))
    first, last = "ABCEGHJKLMNPRSTVXY", "ABCEGHJKLMNPRSTVWXYZ"
    d = lambda: str(rng.randrange(10))
    address = f"{rng.randrange(1000, 9999)} rue {tag[::-1].capitalize()}, Gatineau QC"
    return {
        "name": f"Émilie {tag.capitalize()}",
        "email": f"emilie.{tag}@example.com",
        "phone": f"+1 {rng.randrange(200, 1000)}-555-01{rng.randrange(100):02d}",
        "postal_code": f"{rng.choice(first)}{d()}{rng.choice(last)} {d()}{rng.choice(last)}{d()}",
        "sin": fake_sin(rng),
        "address": address,
        "date_of_birth": f"{rng.randrange(1940, 2005)}-{rng.randrange(1, 13):02d}-{rng.randrange(1, 29):02d}",
        "account_number": "".join(rng.choices("0123456789", k=12)),
        "note": note_for(address),
    }


def note_for(address):
    return f"Prefers calls after 5 pm. Send new cards to {address}."


def load_people(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    if isinstance(data, list):
        return data
    if data.get("schema") != "borderline.people/v1":
        raise SystemExit(f"{path}: expected a list or a borderline.people/v1 file")
    same = ("email", "phone", "postal_code", "sin", "date_of_birth", "account_number")
    return [
        {
            **{f: p[f] for f in same},
            "name": f"{p['given_name']} {p['family_name']}",
            "address": p["street_address"],
            "note": note_for(p["street_address"]),
        }
        for p in data["people"]
    ]


class Bank:
    def __init__(self, web):
        self.web = web.rstrip("/")
        # The driver is outside the bank, so the bank's proxy settings aren't its own.
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def call(self, method, path, body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.web + path, data=data, method=method, headers={"Content-Type": "application/json"})
        with self.opener.open(req, timeout=30) as res:
            return json.load(res)

    def wait_ready(self, seconds=60):
        deadline = time.monotonic() + seconds
        while True:
            try:
                return self.call("GET", "/readyz")
            except OSError:
                if time.monotonic() > deadline:
                    raise
                time.sleep(0.5)

    def use(self, person, think=0.0):
        """One customer's visit. Returns what the bank showed them."""
        pause = lambda: time.sleep(random.uniform(0, think))
        customer_id = self.call("POST", "/api/customers", {f: person.get(f, "") for f in FIELDS})["id"]
        pause()
        profile = self.call("GET", f"/api/customers/{customer_id}")
        pause()
        self.call("GET", "/api/search?" + urllib.parse.urlencode({"q": person["phone"]}))
        self.call("POST", "/api/session/replay", {"text": person["address"]})
        pause()
        chat = self.call("POST", "/api/support", {"customer_id": customer_id, "message": "Why is my transfer pending?"})
        pause()
        receipt = self.call(
            "POST", "/api/payments",
            {"customer_id": customer_id, "amount_cents": random.randrange(500, 50000), "payee": "Hydro Sample"},
        )
        self.call("POST", "/api/statements", {"customer_id": customer_id})
        return {"id": customer_id, "profile": profile, "chat": chat, "receipt": receipt}

    def run_batch(self):
        return self.call("POST", "/api/statements/run", {})


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--web", default=os.environ.get("WEB_URL", "http://localhost:18080"))
    p.add_argument("--customers", default=os.environ.get("BORDERLINE_PEOPLE_FILE"), help="people file")
    p.add_argument("--count", type=int, default=int(os.environ.get("CUSTOMER_COUNT", "3")), help="people to make up")
    p.add_argument("--think", type=float, default=0.3, help="longest pause between clicks, seconds")
    p.add_argument("--run-batch", action="store_true", default=os.environ.get("RUN_BATCH") == "true",
                   help="produce statements now instead of after the delay")
    args = p.parse_args()

    if args.customers:
        people = load_people(args.customers)
    else:
        people = [fake_customer(random.SystemRandom()) for _ in range(args.count)]
    bank = Bank(args.web)
    bank.wait_ready()
    failed = 0
    for n, person in enumerate(people, 1):
        try:
            print(f"customer {n}/{len(people)} done: {bank.use(person, args.think)['id']}", flush=True)
        except urllib.error.HTTPError as err:
            failed += 1
            print(f"customer {n}/{len(people)} failed: HTTP {err.code}", file=sys.stderr)
    if args.run_batch:
        print(f"batch started: {bank.run_batch()['started']} statements")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
