-- SPDX-License-Identifier: BSD-2-Clause

-- name: CreateUser :one
INSERT INTO users (username, password_hash, is_admin, created_at)
VALUES (?, ?, ?, ?)
RETURNING *;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = ?;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = ?;

-- name: ListUsers :many
SELECT * FROM users ORDER BY username;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = ?;

-- name: UpdateUserPassword :execrows
UPDATE users SET password_hash = ? WHERE id = ?;
