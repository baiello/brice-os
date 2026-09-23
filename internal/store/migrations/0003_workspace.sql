-- +goose Up
-- The type only describes a workspace; nothing depends on it.
CREATE TABLE workspace (
    id   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (name = btrim(name) AND char_length(name) BETWEEN 1 AND 80),
    type text NOT NULL CHECK (type IN ('personal', 'company', 'client'))
);

-- +goose Down
DROP TABLE workspace;
