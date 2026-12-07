-- The tables for the pgvector store: tenants, and the chunks with their embeddings.
--
-- Applied by scripts/apply-schema.sh, as a superuser, in the tutor database. Runs once: a second
-- run stops at "extension already exists"; scripts/apply-schema.sh --reset starts again.
--
-- Roles and row-level security come in later files.

BEGIN;

-- Adds the vector type and its distance operators to this database.
CREATE EXTENSION vector;

CREATE TABLE tenants (
    id   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE
);

CREATE TABLE chunks (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- The chunk ID from the Go code, such as "reference/metrics.md#metrics-configuration".
    -- Two tenants can hold a chunk with the same ID, so the key is the pair.
    id        text NOT NULL,
    file      text NOT NULL,
    heading   text NOT NULL,
    text      text NOT NULL,
    -- The embedding model that made the vector, as the index file records it.
    model     text NOT NULL,
    -- embeddinggemma-2:270m returns 768 numbers; a vector of another length is refused.
    embedding vector(768) NOT NULL,
    PRIMARY KEY (tenant_id, id),
    -- The score is the inner product, which equals the cosine only for vectors of length 1.
    -- The -min-score threshold depends on that, so a vector of another length is refused.
    CONSTRAINT embedding_has_length_1 CHECK (abs(vector_norm(embedding) - 1) < 1e-5)
);

COMMIT;
