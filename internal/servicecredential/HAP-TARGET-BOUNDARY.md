# HomeKit IP child policy, review only

A bridge HAP pairing authenticates the bridge; the credential itself can
address several independently controllable child accessories. A protected
policy associates one ThingsPanel access row with one exact independently
approved target (IPv4, TCP port, pairing identifier, child AID). The child
is selected by an already authenticated owner adapter, not runtime JSON.
The SQL lives in testdata; no production migration or endpoint registered.

The owner target change requires the current tenant admin, expected policy
revision, matching current credential revision, exact validated pairing
record, and an existing tenant access/plugin. A delete/replacement or
credential-revision change fences the policy; reapproval increments policy
revision even if selecting the same child after a previous revocation.
Only explicitly target-pinned read grants may release a record. Issuance
and consumption lock the owner, live access, plugin, credential, installation
and runtime, and target policy; receipt pins the policy revision and refuses
an old or generic grant before decrypting the key. No secret returned before
commit. Wrong sibling, wrong endpoint, rebind ABA, stale generation/revision,
revocation, concurrent one-shot consumption are tested using PostgreSQL
fixtures. Generic internal grant helpers remain in existing fixtures; generic
HAP grants cannot release through this new broker.

This is **not** a full trust boundary for a compromised plugin: a HAP private
key can access the bridge, regardless of SQL policy. Only an independently
approved and authenticated trusted transport may receive it and must enforce
the same AID/IID policy. A general untrusted public plugin callback or
tenant-visible long-lived pairing key is explicitly prohibited. No plugin
deployment, no public HTTP registration, no real device, no Apple claim.
Potential real deployment also requires identity/generation and scope
revalidation for each authorized operation, secure pairing and revocation
lifecycle, and a provider/actual LAN acceptance. W37 northbound unaffected.


## Result-only broker review

The raw record release is now package-private. The new package-private
`readHAPForAuthorizedTarget` consumes exactly one pinned grant and invokes an
independently trusted transport inside the authority boundary. The output
contains only power and optional brightness in 0..100; transport exceptions
are sanitized. It revalidates the original grant, owner, runtime, credential
and target revision before and after the bounded operation, without holding
a database transaction during network work. Concurrent revoke/replacement
fences a late read result; expiry also prevents returning the result. The
transport is a test fixture in the PostgreSQL test, not a production HAP
service or an arbitrary plugin callback. The existing independent Python
HAP protocol fixture is separately validated; a secured, trusted bridge
transport integration and actual accessory acceptance are still required.
A revision fence controls the result release, not physical actions already
sent by a trusted transport. This candidate exposes no write route.

## Independent wire integration fixture

The separate gated `TestHAPTrustedReadWirePG` builds a fresh local PostgreSQL
schema, installs an isolated synthetic bridge with two independent lights and
generates ephemeral test pairing keys. The real Go broker authorizes child
AID 2 and uses an inherited anonymous private pipe to a fixed trusted Python
fixture, never a public plugin API; no keys in args, env, logs, or vouchers.
The actual HAP encrypted read returns power and brightness 42. Sibling and
replayed requests cannot invoke transport. A fresh real encrypted read is
followed by an actual committed owner revoke before returning to the broker;
the late data cannot leave the broker. This job uses a dedicated RFC1918
loopback alias on a disposable Actions runner. Production endpoint checks
are unchanged; the fixture is not a packaged connector, runtime transport,
or enrollment API. No physical device acceptance.

## Initial owner enrollment review

The new private initial enrollment coordinator reserves exactly one attempt for
an unprovisioned access and revalidates current owner and access when the
external operation returns. Initial SRP is performed by trusted transport
without holding PG locks. Complete pairing and target policy are persisted
atomically; the raw record is encrypted, the PIN is never in the database.
Any failed or ambiguous attempt remains claimed and cannot retry automatically;
it is not treated as a successful enrollment and requires owner investigation
at the accessory. No automatic accessory reset or unpair. The test-only
independent fixture now starts unpaired, performs real SRP Pair Setup using
its private fixture PIN over the inherited pipe, verifies the selected child
over encrypted HAP, then exercises the same actual PG result-only read and
revocation chain. The separate PG test exercises uncertain attempt fencing.
No public enrollment API, migration, live device, or production transport.

The private browser adapter uses the actual HS256 signed native session and
Redis session liveness verifier plus an independently trusted deployment
target resolver. Rechecks the exact session and target before and after
initial SRP before database persistence; logout or policy mismatch fences
late results. Only bounded state strings not_paired / pairing_pending /
owner_check_required / paired are returned, with no key, PIN or host.
The test uses current live native login-equivalent JWT/Redis and actual
PG/independent encrypted HAP fixture; separate PG/Redis test logs out during
a transport callback to ensure no late credential/target can persist.
No external route or production enrollment flow is registered.

## Deployment policy review (static pilot)
The owner adapter now has a concrete file-backed resolver (not a request-derived
target). It requires native operation permission plus authoritative PG service
access/plugin lookup, and accepts only an absolute owner-only regular file
under a trusted operator directory; unknown/duplicate keys, public/loopback
addresses, hostnames, duplicate access, bridge ID or endpoint fail closed.
It rereads the policy on each resolve; a changed authorized child will no
longer report paired, and enrollment detects changed policy before/after SRP.
No PIN or credential fields are accepted. This is a static deployment pilot
for operators, not automated LAN discovery or an end-user form. One initial
pairing per bridge/endpoint is intentionally enforced until safely shared
pairing lifecycle is implemented. No route/migration/release or physical test.

The independent one-shot native HAP worker is now invoked by a private Go
transport adapter outside the test fixture, with fixed deployment paths,
sanitized environment and errors, bounded I/O and deadline, strict reply shape
and record validation, and a typed light result. The real independent synthetic
accessory test uses this same adapter. Still no public routes or installed
runtime; a formal immutable worker install and authorization/Agent wiring are
required. No real device acceptance.
