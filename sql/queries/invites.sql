-- name: LockInviteKey :exec
-- Serialises the count-then-insert of ReserveInviteSend for one key, so two
-- requests cannot both pass a limit that only one of them fits under.
SELECT pg_advisory_xact_lock(hashtext($1::text));

-- name: InviteOptedOut :one
SELECT EXISTS (SELECT 1 FROM invite_optouts WHERE email_key = $1);

-- name: CountInviteSendsToKeySince :one
SELECT count(*) FROM invite_sends WHERE email_key = $1 AND sent_at > $2;

-- name: CountInviteSendsToKeyFromGroupSince :one
SELECT count(*) FROM invite_sends WHERE email_key = $1 AND group_id = $2 AND sent_at > $3;

-- name: CountInviteSendsByInviterSince :one
SELECT count(*) FROM invite_sends WHERE inviter_id = $1 AND sent_at > $2;

-- name: CountInviteSendsSince :one
SELECT count(*) FROM invite_sends WHERE sent_at > $1;

-- name: InsertInviteSend :one
INSERT INTO invite_sends (inviter_id, group_id, email_key) VALUES ($1, $2, $3) RETURNING id;

-- name: DeleteInviteSend :exec
DELETE FROM invite_sends WHERE id = $1;

-- name: UpsertPendingInvite :one
-- A second invitation to the same mailbox for the same group is the first one
-- sent again: new link, new expiry, the old link stops working.
INSERT INTO group_invites (id, group_id, inviter_id, email, email_key, token_hash, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (group_id, email_key) WHERE status = 'pending'
DO UPDATE SET token_hash = EXCLUDED.token_hash, expires_at = EXCLUDED.expires_at,
              inviter_id = EXCLUDED.inviter_id, email = EXCLUDED.email, last_sent_at = now()
RETURNING *;

-- name: CountPendingInvitesForGroup :one
SELECT count(*) FROM group_invites WHERE group_id = $1 AND status = 'pending' AND expires_at > now();

-- name: ListPendingInvitesForGroup :many
SELECT * FROM group_invites WHERE group_id = $1 AND status = 'pending' ORDER BY created_at DESC;

-- name: GetInviteByIdForGroup :one
SELECT * FROM group_invites WHERE id = $1 AND group_id = $2;

-- name: GetInviteByTokenHash :one
SELECT i.*, g.name AS group_name, g.deleted AS group_deleted, COALESCE(u.username, '') AS inviter_username
FROM group_invites i
JOIN groups g ON g.id = i.group_id
LEFT JOIN users u ON u.id = i.inviter_id
WHERE i.token_hash = $1;

-- name: RevokeInvite :execrows
UPDATE group_invites SET status = 'revoked', responded_at = now()
WHERE id = $1 AND group_id = $2 AND status = 'pending';

-- name: RevokePendingInvitesForKey :exec
UPDATE group_invites SET status = 'revoked', responded_at = now()
WHERE email_key = $1 AND status = 'pending';

-- name: AcceptInvite :one
-- Single use: only a pending, unexpired invitation to a live group changes.
UPDATE group_invites i SET status = 'accepted', responded_at = now(), accepted_by = $2
WHERE i.id = $1 AND i.status = 'pending' AND i.expires_at > now()
  AND EXISTS (SELECT 1 FROM groups g WHERE g.id = i.group_id AND NOT g.deleted)
RETURNING i.group_id;

-- name: InsertInviteOptOut :exec
INSERT INTO invite_optouts (email_key) VALUES ($1) ON CONFLICT DO NOTHING;
