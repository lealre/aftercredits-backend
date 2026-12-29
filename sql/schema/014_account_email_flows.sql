-- +goose Up
-- Self-service accounts: an address must be confirmed before its account can
-- log in, and a forgotten password can be reset by mail.
--
-- 1. users.email_verified_at. NULL means "not confirmed yet". Every account
--    that exists when this runs was created by an administrator, who vouched
--    for it, so those with an address are marked confirmed now; otherwise this
--    migration would lock out the people already using the application.
ALTER TABLE users ADD COLUMN email_verified_at TIMESTAMPTZ;
UPDATE users SET email_verified_at = now() WHERE email <> '';

-- 2. account_tokens: the single-use links sent by mail. Only the SHA-256 of a
--    token is stored, so a read of this table (a backup, a SQL injection
--    elsewhere) yields nothing that can be used as a link. A token is consumed
--    by setting used_at in the same statement that checks it, which is what
--    makes it single-use under concurrency.
CREATE TABLE account_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose TEXT NOT NULL CHECK (purpose IN ('verify_email', 'reset_password')),
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Serves "how many did this user ask for recently" (the per-user send limit)
-- and "drop this user's earlier unused tokens of the same kind".
CREATE INDEX account_tokens_user_purpose_idx ON account_tokens(user_id, purpose, created_at);

-- +goose Down
DROP TABLE IF EXISTS account_tokens;
ALTER TABLE users DROP COLUMN IF EXISTS email_verified_at;
