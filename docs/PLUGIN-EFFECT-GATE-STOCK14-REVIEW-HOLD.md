# Review-only stock database evidence: effect gate and bound Uninstall

No Engine/Agent/API call, actual uninstall, migration registration, deployment, selected-install authorization, or default switch. Keep PR draft until coordinated implementation and end-to-end acceptance.

- Original stock image PostgreSQL 14.5 / TimescaleDB 2.8.1, ARM64, index sha256:6066d80f3dd1c74d871220d0610f1f76cd682450728586592a61986e4476f570, architecture config sha256:3b9219ac41bf4fafdce609eb637113ca7c798f9d8239f0b3b825d82d88423880. Disposable network-none, no ports or host socket; only explicit test migrations, actual old rows/ledger unchanged.
- Store 8c9e44965215f23d98dfc75a82ee1ac86f8d2f82 and wrapper 215d5222eb4b6389923ad4a0095f6e9860373354: real stock migration checksums, competing attempts one owner, rollback, reopen/uncertain lock, adverse input denial. No first install from absence.
- Bound Uninstall 8f26a584532df4945ae79fb980a1241189598dec: exact row op/state/gen/desired/step/lease and gate claim; rollback of both rows, no stale or repeat dispatch. Actual older Claim can still preempt the nil lease sentinel; this explicitly proves old-worker rollout exclusion is mandatory. Staged check does not invoke actual Uninstall.
- SQLite fresh and race repeats, PG16.16 and stock PG14 isolated test evidence are separate from live platform installation; MySQL not verified.

Next: coordinated host/tenant authority and complete inventory, gate admission for all legacy worker/effect paths, atomic authoritative op/state binding, authenticated exact effect completion and crash recovery. No timeout-based release or inferred receipt. Agent-side intent readback, if added, remains historical intent metadata only.
