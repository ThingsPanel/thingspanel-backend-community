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
