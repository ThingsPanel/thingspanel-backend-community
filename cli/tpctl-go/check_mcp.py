"""Offline cross-repository contract gate. No deployment or service needed."""
import argparse
import json
import subprocess
from pathlib import Path


def check(cli, package):
    def run(*args):
        return json.loads(subprocess.check_output([str(cli), *args]))

    def require(condition, message):
        if not condition:
            raise SystemExit(message)

    def load(path):
        return json.loads(path.read_text(encoding="utf-8"))

    here = Path(__file__).resolve().parent
    original = load(here / "encore_manifest.json")
    require(original == load(package / "encore_manifest.json"),
            "Encore manifest changed. Review methods, write flags and idempotency before upgrading.")
    community = run("capabilities", "--export-community")
    require(community == load(package / "community_manifest.json"),
            "Community tool manifest is stale. Review tpctl capabilities --export-community.")
    rows = run("capabilities")["data"]["commands"]
    by_name = {row["name"]: row for row in rows}
    for op in community["operations"]:
        row = by_name[op["cli_name"]]
        require(op["tool_name"] in row["mcp_tools"] and op["write"] == row["side_effect"]
                and op["destructive"] == row.get("destructive", False), op["tool_name"])
    indexed = {name for row in rows for name in row.get("mcp_tools", [])}
    required = {op["tool_name"] for doc in (original, community) for op in doc["operations"]}
    require(required <= indexed, f"Missing CLI mappings: {sorted(required - indexed)}")
    print(f"{len(rows)} CLI actions, {len(required)} manifest tools, "
          f"{len(indexed - required)} focused tool names")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("mcp_repo", type=Path)
    args = parser.parse_args()
    check(args.cli.resolve(), args.mcp_repo / "src" / "thingspanel_mcp")
