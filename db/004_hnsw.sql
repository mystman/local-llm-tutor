-- An HNSW index on the chunk vectors, for the inner product the search orders by (<#>).
--
-- Practice only. At a few hundred rows an exact search is fast, and the planner does not pick this
-- index: it reads the table, or, with row-level security, picks the tenant's rows through the
-- primary key (which starts with tenant_id) and compares them exactly. db/demo_hnsw_filter.sql
-- shows this. If the planner did use this index, row-level security would drop the other
-- tenants' rows only after the index had picked its candidates; the service turns on
-- hnsw.iterative_scan for that case.
--
-- Applied by scripts/apply-schema.sh, as a superuser, in the tutor database, after 003.

CREATE INDEX chunks_embedding_hnsw ON chunks USING hnsw (embedding vector_ip_ops);
