-- Does the HNSW index lose rows when row-level security filters them? Asked for 5 chunks as School B.
--
-- Run as the service's role, after 004 and after loading School A and School B:
--   podman exec -i tutor-pg psql -U tutor_app -d tutor < db/demo_hnsw_filter.sql
--
-- What it shows: with an approximate index, a filter is applied after the index has picked its
-- candidates (40 by default), so a tenant with a small share of the rows could get fewer than 5.
-- Here that does not happen. The primary key starts with tenant_id, so the planner picks School B's
-- rows with it and compares them all, exactly; the HNSW index is not used. Not part of the schema:
-- apply-schema.sh only runs files whose name starts with a digit.

\pset footer off

-- The question vector: the vector of one of School A's chunks, the best match for "What is a
-- controller?". A real question would be embedded by the service; any vector shows the effect.
BEGIN;
SELECT set_config('app.tenant_id', (SELECT id::text FROM tenants WHERE name = 'School A'), true) \g /dev/null
SELECT embedding::text AS q FROM chunks
WHERE id = 'reference/watching-resources.md#general-concept-of-watching-resources' \gset
COMMIT;

BEGIN;
SELECT set_config('app.tenant_id', (SELECT id::text FROM tenants WHERE name = 'School B'), true) \g /dev/null
-- Without this the planner reads the whole table, which is cheapest at this size.
SET LOCAL enable_seqscan = off;

SET LOCAL hnsw.iterative_scan = off;
SELECT count(*) AS "iterative_scan off: rows (of 5 asked)"
FROM (SELECT id FROM chunks ORDER BY embedding <#> :'q'::vector LIMIT 5) s;

SET LOCAL hnsw.iterative_scan = strict_order;
SELECT count(*) AS "iterative_scan strict_order: rows (of 5 asked)"
FROM (SELECT id FROM chunks ORDER BY embedding <#> :'q'::vector LIMIT 5) s;

-- Which index the planner picks for the service's query (internal/pgstore): chunks_pkey, that is
-- the tenant's rows and then an exact sort, not chunks_embedding_hnsw. GENERIC_PLAN shows the plan
-- with $1 in place of the 768 numbers of the vector.
EXPLAIN (GENERIC_PLAN, COSTS OFF) SELECT id FROM chunks ORDER BY embedding <#> $1::vector LIMIT 5;
COMMIT;
