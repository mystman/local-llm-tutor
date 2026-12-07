-- Row-level security on chunks: a session sees and writes only the chunks of the tenant it has set.
--
-- The tenant is set at the start of each transaction, by the service and by the loader alike:
--   SELECT set_config('app.tenant_id', '<tenant uuid>', true);
-- The true makes it last only until the end of the transaction, so a pooled connection does not
-- carry it into the next request. With no tenant set, no rows are visible and none can be written.
--
-- Applied by scripts/apply-schema.sh, as a superuser, in the tutor database, after 002.

BEGIN;

ALTER TABLE chunks ENABLE ROW LEVEL SECURITY;
-- Without FORCE the owner, tutor_owner, would not be bound by the policy.
ALTER TABLE chunks FORCE ROW LEVEL SECURITY;

-- current_setting(..., true) gives NULL when the setting was never made on this connection, and an
-- empty string once a transaction that set it has ended. An empty string cannot be cast to uuid,
-- so NULLIF turns it into NULL first; a comparison with NULL matches no row.
CREATE POLICY tenant_isolation ON chunks
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
