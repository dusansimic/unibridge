-- SPDX-License-Identifier: BSD-2-Clause

-- name: CreateSession :exec
INSERT INTO sessions (id_hash, user_id, created_at, last_seen_at, expires_at, user_agent, ip)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetSession :one
SELECT * FROM sessions WHERE id_hash = ?;

-- name: TouchSession :execrows
UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?;

-- name: DeleteSession :execrows
DELETE FROM sessions WHERE id_hash = ?;

-- name: DeleteSessionsForUser :execrows
DELETE FROM sessions WHERE user_id = ?;

-- name: ListSessions :many
SELECT * FROM sessions ORDER BY created_at DESC;

-- name: ListSessionsForUser :many
SELECT * FROM sessions WHERE user_id = ? ORDER BY created_at DESC;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= ?;
