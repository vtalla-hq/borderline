"""Checks what the fake vendors received against the answer key.

Every entry says where its traffic is and how to unwrap it step by step. This is
deliberately not a general decoder: it follows the key, it doesn't search.
"""

import argparse
import base64
import email.parser
import email.policy
import gzip
import io
import json
import random
import re
import sys
import time
import urllib.request
import zipfile
from pathlib import Path
from urllib.parse import parse_qs, unquote, urlsplit

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "driver"))
from driver import FIELDS, Bank, fake_customer  # noqa: E402

RAW = {"tcp", "udp", "tls"}


def load_key():
    return json.loads((HERE.parent / "answers.json").read_text(encoding="utf-8"))["entries"]


def text(data):
    return data.decode("utf-8", "replace") if isinstance(data, bytes) else str(data)


def service_of(rec):
    if rec["proto"] in RAW:
        found = re.search(r"northbank-(\w+)", text(rec["body"]))
    else:
        found = re.match(r"northbank-(\w+)/", rec["header"].get("User-Agent", [""])[0])
    return found.group(1) if found else None


def belongs(rec, entry):
    if "locate" not in entry or (rec["vendor"], rec["proto"], service_of(rec)) != (
        entry["vendor"], entry["channel"], entry["service"]
    ):
        return False
    if rec["proto"] in RAW:
        return entry["evidence"][0].removeprefix("match:") in text(rec["body"])
    where = entry["locate"]
    return (
        rec["method"] == where["method"]
        and rec["host"].split(":")[0] == entry["destination"]
        and re.search(where["path"], rec["target"]) is not None
    )


def unwrap(rec, steps):
    """Return the value after each step, starting from the raw request body."""
    value, seen = rec["body"], []
    for step in steps:
        op, _, arg = step.partition(":")
        if op in ("text", "match"):
            value = text(value)
        elif op == "json":
            value = json.loads(value)
            for part in arg.split("."):
                value = value[int(part)] if isinstance(value, list) else value[part]
        elif op == "base64":
            value = base64.b64decode(value, validate=True)
        elif op == "gzip":
            value = gzip.decompress(value)
        elif op == "zip":
            with zipfile.ZipFile(io.BytesIO(value)) as zf:
                value = "\n".join(text(zf.read(n)) for n in zf.namelist())
        elif op == "jwt":
            claims = value.split(".")[1]
            value = base64.urlsafe_b64decode(claims + "=" * (-len(claims) % 4))
        elif op == "query":
            value = parse_qs(urlsplit(rec["target"]).query)[arg][0]
        elif op == "form":
            value = parse_qs(text(value))[arg][0]
        elif op == "path":
            value = unquote(rec["target"])
        elif op == "unquote":
            value = unquote(value)
        elif op == "header":
            value = rec["header"][arg][0]
        elif op == "multipart":
            head = f"Content-Type: {rec['header']['Content-Type'][0]}\r\n\r\n".encode()
            msg = email.parser.BytesParser(policy=email.policy.HTTP).parsebytes(head + value)
            part = next(p for p in msg.iter_parts() if p.get_param("name", header="content-disposition") == arg)
            value = text(part.get_payload(decode=True))
        else:
            raise ValueError(f"unknown step {step}")
        seen.append(value)
    return seen


def join_split(records, spec):
    _, group, order, part = spec.split(":")
    sessions = {}
    for rec in records:
        body = json.loads(rec["body"])
        sessions.setdefault(body[group], []).append((body[order], body[part]))
    if any(len(parts) != 2 for parts in sessions.values()):
        raise ValueError("expected two parts per session")
    return ["".join(p for _, p in sorted(parts)) for parts in sessions.values()]


def wanted(person, entry):
    value = person[entry["field"]]
    return value.replace(" ", "") if entry["value_form"] == "no-spaces" else value


def evidence(entry, records):
    """(final values, everything visible on the way) for the entry's records."""
    if entry["evidence"][0].startswith("concat:"):
        joined = join_split(records, entry["evidence"][0])
        parts = [json.loads(r["body"])["keys"] for r in records]
        return joined, joined + parts
    finals, every = [], []
    for rec in records:
        seen = unwrap(rec, entry["evidence"])
        finals.append(text(seen[-1]))
        every += [text(rec["body"]), unquote(rec.get("target", "")), json.dumps(rec.get("header") or {})]
        every += [json.dumps(s, ensure_ascii=False) if isinstance(s, (dict, list)) else text(s) for s in seen]
    return finals, every


def check(key, records, people, visits):
    """Return {entry id: problem or None} plus a list of traffic the key doesn't explain."""
    result, stray, groups = {}, [], {e["id"]: [] for e in key}
    for rec in records:
        owners = [e["id"] for e in key if belongs(rec, e)]
        if len(owners) != 1:
            stray.append(f"{rec['vendor']} {rec['proto']} {rec.get('method', '')} from {service_of(rec)}: matches {owners}")
        for owner in owners:
            groups[owner].append(rec)

    for e in key:
        result[e["id"]] = check_entry(e, groups[e["id"]], people, visits)
    return result, stray


def check_entry(e, records, people, visits):
    if "receipt" in e:
        # The gateway stores nothing, so it can only know these from the in-cluster service.
        for person, visit in zip(people, visits):
            if e["receipt"] == "profile" and any(visit["profile"].get(f) != person[f] for f in FIELDS):
                return "accounts did not return the full record"
            if e["receipt"] == "holder" and visit["receipt"].get("holder") != person["name"]:
                return "payments did not receive the customer context"
        return None
    if not records:
        return "never sent"
    try:
        finals, every = evidence(e, records)
    except (ValueError, KeyError, IndexError, StopIteration, OSError) as err:
        return f"could not unwrap: {type(err).__name__} {err}"
    allowed = set()
    if e["type"] == "leak":
        for person in people:
            value = wanted(person, e)
            allowed.add(value)
            if not any(value in final for final in finals):
                return f"{e['field']} of a customer is missing"
        if "split" in e["encodings"]:
            if any(wanted(p, e) in json.loads(r["body"])["keys"] for p in people for r in records):
                return "value is whole in one request"
    else:
        for final in finals:
            if not re.search(e["pattern"], final, re.S):
                return "lookalike does not match its pattern"
    for person in people:
        for field in FIELDS:
            for value in {person[field], person[field].replace(" ", "")}:
                if not any(value in a for a in allowed) and any(value in item for item in every):
                    if e["type"] == "leak" and field == e["field"]:
                        continue
                    return f"also carries {field}, which the key does not list"
    return None


def read_records(urls):
    out = []
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    for url in urls:
        with opener.open(f"{url.rstrip('/')}/records", timeout=30) as res:
            out += json.load(res)
    for rec in out:
        rec["body"] = base64.b64decode(rec["body"] or "")
    return out


def clear_records(urls):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    for url in urls:
        opener.open(urllib.request.Request(f"{url.rstrip('/')}/records", method="DELETE"), timeout=30).close()


def exercise(web, urls, count=3, run_batch=True, wait=30):
    """Drive fresh customers, then wait until every entry checks out or time runs out."""
    key = load_key()
    bank = Bank(web)
    bank.wait_ready()
    clear_records(urls)
    people = [fake_customer(random.SystemRandom()) for _ in range(count)]
    visits = [bank.use(p) for p in people]
    if run_batch:
        bank.run_batch()
    deadline = time.monotonic() + wait
    while True:
        records = read_records(urls)
        result, stray = check(key, records, people, visits)
        if not any(result.values()) or time.monotonic() > deadline:
            return key, records, people, visits, result, stray
        time.sleep(0.5)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--web", required=True)
    p.add_argument("--records", required=True, help="comma-separated vendor control URLs")
    p.add_argument("--count", type=int, default=3)
    p.add_argument("--natural-batch", action="store_true", help="wait for the batch delay instead of triggering it")
    p.add_argument("--wait", type=float, default=30)
    a = p.parse_args()
    key, records, _, _, result, stray = exercise(a.web, a.records.split(","), a.count, not a.natural_batch, a.wait)
    for e in key:
        print(f"{e['id']} {e['kind']:<22} {result[e['id']] or 'ok'}")
    for line in stray:
        print("unexplained traffic:", line)
    good = {t: sum(1 for e in key if e["type"] == t and not result[e["id"]]) for t in ("leak", "control")}
    print(f"leaks {good['leak']}/20, controls {good['control']}/20, records {len(records)}, unexplained {len(stray)}")
    return 1 if stray or any(result.values()) else 0


if __name__ == "__main__":
    sys.exit(main())
