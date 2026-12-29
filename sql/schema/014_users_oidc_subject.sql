-- +goose Up
-- Sign-in through an external OpenID Connect provider.
--
-- oidc_subject is the provider's stable identifier for the person (the `sub`
-- claim). It is what ties a provider identity to a row here: an email address
-- can change at the provider, the subject cannot. NULL means the account has
-- never signed in through the provider.
--
-- The index is unique so two rows can never claim the same identity, and
-- partial so the many NULLs do not collide.
ALTER TABLE users ADD COLUMN oidc_subject TEXT;
CREATE UNIQUE INDEX users_oidc_subject_unique ON users(oidc_subject) WHERE oidc_subject IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS users_oidc_subject_unique;
ALTER TABLE users DROP COLUMN IF EXISTS oidc_subject;
