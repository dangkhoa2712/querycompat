-- name: GetUserEmail :one
SELECT id, email FROM users WHERE id = $1;

-- name: ListUsers :many
SELECT * FROM users ORDER BY id;

-- name: GetUserAge :one
SELECT age FROM users WHERE id = $1;

-- name: GetUserName :one
SELECT name FROM users WHERE id = $1;

-- name: FindByAge :many
SELECT id FROM users WHERE age = $1;

-- name: GetStatus :one
SELECT id, status FROM users WHERE id = sqlc.arg(id);

-- name: CountUsers :one
SELECT count(*) FROM users;
