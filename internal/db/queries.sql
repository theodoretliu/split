-- Timestamps are written in the text format Rails uses for datetime(6) columns.

-- name: GetSplit :one
SELECT id, user_id, data FROM splits WHERE id = ?;

-- name: CreateSplit :exec
INSERT INTO splits (id, user_id, data, created_at, updated_at)
VALUES (?, ?, ?, strftime('%Y-%m-%d %H:%M:%f', 'now'), strftime('%Y-%m-%d %H:%M:%f', 'now'));

-- name: UpdateSplitData :exec
UPDATE splits SET data = ?, updated_at = strftime('%Y-%m-%d %H:%M:%f', 'now') WHERE id = ?;

-- name: CreateSplitEditToken :exec
INSERT INTO split_edit_tokens (token_hash, split_id, created_at)
VALUES (?, ?, strftime('%Y-%m-%d %H:%M:%f', 'now'));

-- name: SplitEditTokenExists :one
SELECT EXISTS (SELECT 1 FROM split_edit_tokens WHERE split_id = ? AND token_hash = ?);
