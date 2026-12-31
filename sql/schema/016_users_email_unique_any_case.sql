-- +goose Up
-- One account per email address, whatever the letter case.
--
-- The index from 001 compared addresses exactly, so "Ana@example.com" and
-- "ana@example.com" could each own an account. The application already looks
-- addresses up without regard to case; this makes the database refuse the
-- second row as well, which is what holds when two requests arrive together.
--
-- If such pairs already exist the migration stops and changes nothing: which
-- of two accounts is the real one is a decision for a person, never for a
-- migration. Find them with:
--
--   SELECT lower(email), array_agg(id) FROM users
--   WHERE email <> '' GROUP BY lower(email) HAVING count(*) > 1;
--
-- +goose StatementBegin
DO $$
DECLARE
    repeated INT;
BEGIN
    SELECT count(*) INTO repeated FROM (
        SELECT 1 FROM users WHERE email <> '' GROUP BY lower(email) HAVING count(*) > 1
    ) AS pairs;
    IF repeated > 0 THEN
        RAISE EXCEPTION 'one account per email address cannot be enforced yet: % address(es) belong to more than one account (same address, different letter case). Nothing was changed. Settle them by hand, then migrate again.', repeated;
    END IF;
END $$;
-- +goose StatementEnd

DROP INDEX users_email_unique;
CREATE UNIQUE INDEX users_email_unique ON users(lower(email)) WHERE email <> '';

-- +goose Down
DROP INDEX users_email_unique;
CREATE UNIQUE INDEX users_email_unique ON users(email) WHERE email <> '';
