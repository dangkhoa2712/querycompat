-- +goose Up
CREATE TYPE user_status AS ENUM ('active', 'blocked');

CREATE TABLE users (
    id bigserial PRIMARY KEY,
    name text NOT NULL,
    email text NOT NULL,
    age text,
    status user_status NOT NULL DEFAULT 'active'
);

-- +goose Down
DROP TABLE users;
DROP TYPE user_status;
