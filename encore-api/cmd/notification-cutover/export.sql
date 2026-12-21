-- Read-only psql export. An empty result means the tenant is not ready.
WITH scope AS (
    SELECT :'deployment'::text AS deployment, :'tenant'::text AS tenant
), routes AS (
    SELECT r.legacy_group_id AS alias, r.notification_group_id AS policy,
           r.group_revision AS revision,
           COALESCE(r.notification_group_id=r.bound_notification_group_id
               AND r.group_revision>0 AND g.status='OPEN' AND g.notification_type='ENCORE'
               AND EXISTS (
                   SELECT 1 FROM notification_source_group_route_revisions h
                   WHERE h.source_deployment_id=r.source_deployment_id AND h.tenant_id=r.tenant_id
                     AND h.legacy_group_id=r.legacy_group_id AND h.notification_group_id=r.notification_group_id
                     AND h.group_revision=r.group_revision
               ), false) AS verified
    FROM scope s
    JOIN notification_source_group_routes r ON r.source_deployment_id=s.deployment AND r.tenant_id=s.tenant
    LEFT JOIN notification_groups g ON g.id=r.legacy_group_id AND g.tenant_id=r.tenant_id
    WHERE r.engine='encore'
)
SELECT json_build_object('deployment',s.deployment,'tenant',s.tenant,
    'default',COALESCE(d.native_group_id,''),
    'routes',COALESCE((SELECT json_agg(json_build_object('alias',alias,'policy',policy,'revision',revision) ORDER BY policy) FROM routes),'[]'::json))
FROM scope s
LEFT JOIN notification_tenant_default_policies d
    ON d.source_deployment_id=s.deployment AND d.tenant_id=s.tenant
WHERE NOT EXISTS (SELECT 1 FROM routes WHERE NOT verified)
  AND ((d.native_group_id IS NULL AND d.alias_group_id IS NULL) OR EXISTS (
      SELECT 1 FROM routes WHERE policy=d.native_group_id AND alias=d.alias_group_id AND revision=d.group_revision))
  AND NOT EXISTS (
      SELECT 1 FROM notification_source_outbox o
      WHERE o.source_deployment_id=s.deployment AND o.tenant_id=s.tenant AND o.state IN ('pending','retry_wait','leased'))
  AND NOT EXISTS (
      SELECT 1 FROM notification_groups g
      WHERE g.tenant_id=s.tenant AND g.notification_type='ENCORE' AND g.status='OPEN'
        AND NOT EXISTS (SELECT 1 FROM routes r WHERE r.alias=g.id));
