-- +goose Up
-- Invitations to a group, sent by email.
--
-- token_hash is the SHA-256 of the secret in the emailed link; the secret
-- itself is never stored, so a copy of this table cannot be used to accept
-- anything. Sending again replaces the hash, which kills the previous link.
--
-- email is the address as the owner typed it (lower-cased), and is what an
-- accepting account must match. email_key is the same mailbox with the tricks
-- that make one mailbox look like many removed (see invites.EmailKey); every
-- limit below counts by it.
CREATE TABLE group_invites (
    id TEXT PRIMARY KEY,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    inviter_id TEXT NOT NULL,
    email TEXT NOT NULL CHECK (char_length(email) <= 254),
    email_key TEXT NOT NULL CHECK (char_length(email_key) <= 254),
    token_hash TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'revoked')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    last_sent_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    responded_at TIMESTAMPTZ,
    accepted_by TEXT
);
-- One open invitation per group and mailbox.
CREATE UNIQUE INDEX group_invites_one_pending ON group_invites(group_id, email_key) WHERE status = 'pending';
CREATE INDEX group_invites_email_key_idx ON group_invites(email_key) WHERE status = 'pending';

-- One row per invitation email handed to the mail provider. It is separate
-- from group_invites on purpose: revoking an invitation and writing a new one
-- must not reset how many messages a mailbox has already been sent.
CREATE TABLE invite_sends (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    inviter_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    email_key TEXT NOT NULL,
    sent_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX invite_sends_email_key_idx ON invite_sends(email_key, sent_at);
CREATE INDEX invite_sends_inviter_idx ON invite_sends(inviter_id, sent_at);
CREATE INDEX invite_sends_sent_at_idx ON invite_sends(sent_at);

-- Mailboxes whose owner asked for no more invitations.
CREATE TABLE invite_optouts (
    email_key TEXT PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS invite_optouts;
DROP TABLE IF EXISTS invite_sends;
DROP TABLE IF EXISTS group_invites;
