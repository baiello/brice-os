-- +goose Up
-- Sessions are stored by the SHA-256 of the token the cookie carries, so a
-- database dump hands out no usable cookie. created_at is the statement clock,
-- not the transaction one, so sessions opened back to back stay ordered.
CREATE TABLE session (
    id         bytea       PRIMARY KEY,
    account_id integer     NOT NULL REFERENCES account (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX session_expires_at_idx ON session (expires_at);

-- One row, shared by every container: the sign-in rate limit is global, so it
-- needs no client address and trusts no proxy header.
CREATE TABLE login_throttle (
    id         integer     PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    tokens     numeric     NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO login_throttle (id, tokens) VALUES (1, 5);

-- +goose Down
DROP TABLE session;
DROP TABLE login_throttle;
