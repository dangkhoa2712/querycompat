-- name: ListUsers :many
SELECT * FROM users ORDER BY id;

-- name: GetUserAge :one
SELECT age FROM users WHERE id = $1;

-- name: GetStatus :one
SELECT id, status FROM users WHERE id = sqlc.arg(id);

-- name: CountUsers :one
SELECT count(*) FROM users;
