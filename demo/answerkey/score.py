"""Score a Borderline report against the answer key.

    python3 demo/answerkey/score.py report.json

A leak is FOUND only when workload, destination host, field and request all match. Traffic that was
seen but not read is SEEN, never found. Anything reported that is no planted leak is a
false alarm. Standard library only.
"""

import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).parent


def vendor_addresses():
    """Vendor name -> the address its Service answers on."""
    text = (HERE / "../k8s/30-vendors.yaml").read_text(encoding="utf-8")
    pairs = re.findall(r"\n  name: (\w+)\n(?:(?!\n---).)*?externalIPs: \[([\d.]+)\]", text, re.S)
    return dict(pairs)


def same_request(entry, finding):
    """Whether a finding is in the request the key describes. Raw TCP and UDP have none."""
    where, ev = entry.get("locate") or {}, finding["evidence"]
    if not where:
        return True
    # Reports leave out the query string, which some patterns expect.
    path = any(re.search(where["path"], ev["path"] + end) for end in ("", "?"))
    return where["method"] == ev["method"] and path


def score(report, entries, addresses):
    leaks = [e for e in entries if e["type"] == "leak"]
    controls = [e for e in entries if e["type"] == "control"]
    findings = report["findings"]
    rows, used = [], set()
    for e in leaks:
        places = {e["destination"], addresses[e["vendor"]]}

        def there(item):
            d = item["destination"]
            return item["source"]["workload"] == e["service"] and bool({d["host"], d["ip"]} & places)

        hits = [f for f in findings if there(f) and f["field"] in e["markers"] and same_request(e, f)]
        used.update(f["id"] for f in hits)
        if hits:
            rows.append((e, "FOUND", f"{len({f['field'] for f in hits})}/{len(e['markers'])} fields"))
            continue
        # Any unread traffic of a kind that could be this leak. It doesn't prove which leak it was.
        kinds = {
            "readable": {"not_decoded", "truncated", "limit_reached"},
            "bypass": {"bypassed_proxy"},
            "unreadable": {"tls_not_intercepted", "unsupported_protocol", "bypassed_proxy"},
        }[e["proxy"]]
        seen = sorted({u["reason"] for u in report["unreadable"] if there(u) and u["reason"] in kinds})
        rows.append((e, "SEEN" if seen else "MISSED", ", ".join(seen)))
    false_alarms = [f for f in findings if f["id"] not in used]
    # A finding with a leak's field and destination can still come from a control's request.
    for f in findings:
        if f["id"] not in used:
            continue
        for c in controls:
            same = c["service"] == f["source"]["workload"] and c["destination"] == f["destination"]["host"]
            if same and c.get("locate") and same_request(c, f):
                false_alarms.append(f)
    return rows, false_alarms


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    report = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    entries = json.loads((HERE / "answers.json").read_text(encoding="utf-8"))["entries"]
    addresses = vendor_addresses()
    rows, false_alarms = score(report, entries, addresses)
    print(f"run {report['run']['id']}, matcher {report['run']['matcher']}, verdict {report['verdict']}")
    print("| Leak | Kind | Result | Detail |\n|---|---|---|---|")
    for e, result, detail in rows:
        print(f"| {e['id']} | {e['kind']} | {result} | {detail} |")
    count = lambda r: sum(result == r for _, result, _ in rows)  # noqa: E731
    readable = [result for e, result, _ in rows if e["proxy"] == "readable"]
    print(f"\nfound {count('FOUND')}/{len(rows)}, seen but not read {count('SEEN')}, missed {count('MISSED')}")
    print(f"of the {len(readable)} a proxy can read: found {readable.count('FOUND')}")
    print(f"findings {len(report['findings'])}, false alarms {len(false_alarms)}")
    for f in false_alarms:
        print("  FALSE ALARM", f["source"]["workload"], f["destination"]["host"], f["field"], f["evidence"]["path"])


if __name__ == "__main__":
    main()
