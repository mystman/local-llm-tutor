-- The two roles of the tutor, and who owns and may read what.
--
--   tutor_owner  owns the database and the tables; loads the chunks.
--   tutor_app    what the service connects as: may only read, does not own anything, and is
--                not exempt from row-level security (that comes in 003).
--
-- Roles belong to the whole server, not to one database. The passwords come from the environment
-- (scripts/setup-postgres.sh writes them to .env), so they are not in this file.
--
-- Applied by scripts/apply-schema.sh, as a superuser, in the tutor database, after 001. Runs once:
-- a second run stops at "role already exists"; scripts/apply-schema.sh --reset starts again.

\getenv owner_password TUTOR_OWNER_PASSWORD
\getenv app_password TUTOR_APP_PASSWORD
\if :{?owner_password}
\else
DO $$ BEGIN RAISE EXCEPTION 'TUTOR_OWNER_PASSWORD is not set'; END $$;
\endif
\if :{?app_password}
\else
DO $$ BEGIN RAISE EXCEPTION 'TUTOR_APP_PASSWORD is not set'; END $$;
\endif

BEGIN;

-- A failed statement is written to the server log with its text, and the text of CREATE ROLE holds
-- the password in clear (the CREATE ROLE page of the PostgreSQL docs warns about this). Not here.
SET LOCAL log_min_error_statement = panic;

-- NOSUPERUSER and NOBYPASSRLS are the defaults; they are written out because row-level security
-- depends on them: a superuser or a BYPASSRLS role never sees a policy.
CREATE ROLE tutor_owner LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD :'owner_password';
CREATE ROLE tutor_app   LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD :'app_password';

-- The database owner may create tables in the public schema, so later schema files can run as
-- tutor_owner. The vector extension cannot: it is not marked trusted, so only a superuser can create it.
ALTER DATABASE :"DBNAME" OWNER TO tutor_owner;
ALTER TABLE tenants OWNER TO tutor_owner;
ALTER TABLE chunks OWNER TO tutor_owner;

-- The service only reads. No INSERT, UPDATE or DELETE, and no CREATE in the schema.
GRANT SELECT ON tenants, chunks TO tutor_app;

COMMIT;
