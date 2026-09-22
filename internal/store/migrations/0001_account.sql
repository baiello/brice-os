-- +goose Up
-- At most one account: the CHECK pins the identifier, the PRIMARY KEY refuses a second row.
CREATE TABLE account (
    id            integer     PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    email         text        NOT NULL CHECK (btrim(email) <> ''),
    password_hash text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE account;
