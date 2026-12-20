-- SPDX-License-Identifier: BSD-2-Clause

-- name: UpsertUnit :exec
INSERT INTO units (id, target, unit_idx, mac, serial, model)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    target   = excluded.target,
    unit_idx = excluded.unit_idx,
    mac      = excluded.mac,
    serial   = excluded.serial,
    model    = excluded.model;

-- name: GetUnit :one
SELECT * FROM units WHERE id = ?;

-- name: ListUnits :many
SELECT * FROM units ORDER BY id;

-- name: SaveUnitSessionState :execrows
UPDATE units SET session_state = ? WHERE id = ?;

-- name: SetUnitHealth :execrows
UPDATE units SET healthy = ?, last_inform_at = COALESCE(?, last_inform_at) WHERE id = ?;

-- name: SetUnitRuntime :execrows
UPDATE units SET first_push_done = ?, adopted = ?, inform_state = ? WHERE id = ?;
