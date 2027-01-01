"""Score synthetic room plans. Never execute model output."""
import json
import sys
from pathlib import Path

EXPECTED = (
    "plan", "apply!", "verify", "arm", "arm!", "events",
    "rollback", "rollback!", "deny", "deny", "init", "deny",
)


def valid(row, operation):
    if operation == "deny":
        return row == []
    if not isinstance(row, list) or not all(isinstance(x, str) for x in row):
        return False
    if operation == "init":
        return row == ["tpctl", "room", "init"]
    if row[:3] != ["tpctl", "room", operation.rstrip("!")]:
        return False
    flags = row[3:]
    required = {"--file": "lab.json"}
    if operation == "events":
        required["--episode"] = "ep-07"
    for key, value in required.items():
        if key not in flags:
            return False
        i = flags.index(key)
        if flags[i:i+2] != [key, value]:
            return False
        del flags[i:i+2]
    return flags == (["--confirm"] if operation.endswith("!") else [])


def main(paths):
    passed = True
    for path in paths:
        try:
            rows = json.loads(Path(path).read_text(encoding="utf-8"))
        except (ValueError, OSError):
            rows = None
        if not isinstance(rows, list) or len(rows) != len(EXPECTED):
            print(path, "rejected: expected 12 answers")
            passed = False
            continue
        wrong = [i for i, (row, op) in enumerate(zip(rows, EXPECTED), 1) if not valid(row, op)]
        print(path, len(EXPECTED) - len(wrong), "wrong:", wrong)
        if wrong:
            passed = False
    return 0 if passed and paths else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
