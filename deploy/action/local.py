#!/usr/bin/env python3
"""Runs the steps of action.yml on this machine, so that the file itself is tested and not a copy.

    python3 deploy/action/local.py test=my-test.yaml baseline=baseline.json

Needs PyYAML. Supports only what action.yml uses: bash steps, `inputs.x` and `if: inputs.x != ''`.
"""

import os
import re
import subprocess
import sys
from pathlib import Path

import yaml

root = Path(__file__).resolve().parents[2]
action = yaml.safe_load((root / "action.yml").read_text(encoding="utf-8"))
given = dict(a.split("=", 1) for a in sys.argv[1:])
if unknown := given.keys() - action["inputs"].keys():
    sys.exit(f"unknown inputs: {', '.join(unknown)}")
inputs = {}
for name, spec in action["inputs"].items():
    if spec.get("required") and name not in given:
        sys.exit(f"input {name} is required")
    inputs[name] = given.get(name, spec.get("default", ""))


def fill(text):
    # A KeyError here means action.yml uses an input it doesn't declare.
    return re.sub(r"\$\{\{ inputs\.([\w-]+) \}\}", lambda m: inputs[m[1]], text)


for step in action["runs"]["steps"]:
    if condition := step.get("if"):
        name = re.fullmatch(r"inputs\.([\w-]+) != ''", condition)[1]
        if not inputs[name]:
            continue
    env = os.environ | {"GITHUB_ACTION_PATH": str(root)} | {k: fill(v) for k, v in step["env"].items()}
    code = subprocess.run(["bash", "-e", "-o", "pipefail", "-c", step["run"]], env=env).returncode
    if code:
        sys.exit(code)
