-- SPDX-License-Identifier: BSD-2-Clause

-- name: CreatePlan :one
INSERT INTO plans (unit_id, cfgversion, system_cfg_sha256, changes, gate_reasons, status, created_at, decided_by, decided_at, result, commit_errors)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetPlan :one
SELECT * FROM plans WHERE id = ?;

-- name: ListPlans :many
SELECT * FROM plans
WHERE (CAST(sqlc.arg(status) AS TEXT) = '' OR status = sqlc.arg(status))
  AND (CAST(sqlc.arg(unit_id) AS TEXT) = '' OR unit_id = sqlc.arg(unit_id))
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: SetPlanStatus :execrows
UPDATE plans SET status = ?, decided_by = ?, decided_at = ?, result = ? WHERE id = ?;

-- name: SupersedeHeldPlans :execrows
UPDATE plans SET status = 'superseded', decided_at = ?
WHERE unit_id = ? AND status = 'held';

-- name: SetPlanCommitErrors :execrows
UPDATE plans SET commit_errors = ? WHERE id = ?;
