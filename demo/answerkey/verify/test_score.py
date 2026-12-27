"""Tests for score.py: python3 demo/answerkey/verify/test_score.py"""

import json
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).parent
sys.path.insert(0, str(HERE.parent))
import score  # noqa: E402

ENTRIES = json.loads((HERE.parent / "answers.json").read_text(encoding="utf-8"))["entries"]
LEAKS = [e for e in ENTRIES if e["type"] == "leak"]
PATHS = {
    "L01": "/v1/identify", "L02": "/v1/search", "L03": "/accounts/999051816000/opened", "L04": "/v1/pixel.gif",
    "L05": "/v1/replay", "L06": "/v1/chat/completions", "L07": "/v1/tools/runs", "L08": "/api/events",
    "L09": "/tickets/522083832/attachments", "L10": "/v1/ingest/support", "L11": "/v1/bulk",
    "L12": "/api/breadcrumbs", "L13": "/settlements", "L14": "/settlements/ack", "L15": "/v2/score",
    "L19": "/exports/d77bd3972605.csv", "L20": "/v1/archive/d77bd3972605.zip",
}  # fmt: skip


def finding(entry, path=None, field=None):
    return {
        "id": entry["id"] + (path or "") + (field or ""),
        "field": field or entry["markers"][0],
        "source": {"workload": entry["service"]},
        "destination": {"host": entry["destination"], "ip": ""},
        "evidence": {"method": (entry.get("locate") or {}).get("method", ""), "path": path or PATHS.get(entry["id"], "")},
    }


def run(findings, unreadable=()):
    rows, false_alarms = score.score(
        {"findings": findings, "unreadable": list(unreadable)}, ENTRIES, score.vendor_addresses()
    )
    return {e["id"]: result for e, result, _ in rows}, false_alarms


class ScoreTest(unittest.TestCase):
    def test_empty_report_finds_nothing(self):
        results, false_alarms = run([])
        self.assertEqual({"MISSED"}, set(results.values()))
        self.assertEqual([], false_alarms)

    def test_perfect_report(self):
        results, false_alarms = run([finding(e) for e in LEAKS])
        self.assertEqual({"FOUND"}, set(results.values()))
        self.assertEqual([], false_alarms)

    def test_wrong_field_or_request_is_a_false_alarm(self):
        first = LEAKS[0]
        results, false_alarms = run([finding(first, field="sin"), finding(first, path="/elsewhere")])
        self.assertEqual("MISSED", results["L01"])
        self.assertEqual(2, len(false_alarms))

    def test_unread_traffic_is_seen_not_found(self):
        pinned = next(e for e in LEAKS if e["proxy"] == "unreadable")
        item = {
            "source": {"workload": pinned["service"]},
            "destination": {"host": "", "ip": score.vendor_addresses()[pinned["vendor"]]},
            "reason": "bypassed_proxy",
        }
        results, _ = run([], [item])
        self.assertEqual("SEEN", results[pinned["id"]])
        self.assertNotIn("FOUND", results.values())


if __name__ == "__main__":
    unittest.main()
