"""Every finding CI accepts for now has a reason and an end date (#94).

osv-scanner and Trivy both accept an entry without them, which would hide a
finding for good. Run by test.yml; standard library only.
"""

import sys
import tomllib

problems = []

with open("osv-scanner.toml", "rb") as f:
    for entry in tomllib.load(f).get("IgnoredVulns", []):
        for key in ("id", "reason", "ignoreUntil"):
            if not str(entry.get(key, "")).strip():
                problems.append(f"osv-scanner.toml: {entry.get('id', '(no id)')} has no {key}")

# .trivyignore.yaml without a YAML library: each "- id:" starts an entry, and
# its statement and expired_at follow before the next one.
entries = []
with open(".trivyignore.yaml", encoding="utf-8") as f:
    for line in f:
        text = line.split("#", 1)[0].strip()
        if text.startswith("- id:"):
            entries.append({"id": text[len("- id:"):].strip()})
        elif entries and ":" in text:
            key, _, value = text.partition(":")
            entries[-1][key.strip()] = value.strip()
for entry in entries:
    for key in ("statement", "expired_at"):
        if not entry.get(key):
            problems.append(f".trivyignore.yaml: {entry['id'] or '(no id)'} has no {key}")

for problem in problems:
    print(f"::error::{problem}. Give every accepted finding a reason and an end date (docs/DEVELOPMENT.md#security-checks).")
sys.exit(1 if problems else 0)
