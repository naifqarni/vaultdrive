-- Runs first, once, when the postgres container starts on an empty volume
-- (deploy/compose.yaml), and depends on nothing else, so it cannot fail:
-- the superuser loses password sign-in before anything else can go wrong.
-- An administrator still signs in on the machine itself, with
-- `docker compose exec postgres psql -U postgres`.
ALTER ROLE postgres PASSWORD NULL;
