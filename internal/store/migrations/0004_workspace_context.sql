-- +goose Up
-- Additive: existing workspaces get empty texts.
ALTER TABLE workspace
    ADD COLUMN description       text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    ADD COLUMN user_role_context text NOT NULL DEFAULT '' CHECK (char_length(user_role_context) <= 2000);

-- +goose Down
ALTER TABLE workspace DROP COLUMN description, DROP COLUMN user_role_context;
