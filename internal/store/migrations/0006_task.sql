-- +goose Up
-- A task always belongs to one workspace; deleting a workspace never takes its tasks with it.
CREATE TABLE task (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid        NOT NULL REFERENCES workspace (id),
    title           text        NOT NULL CHECK (title = btrim(title) AND char_length(title) BETWEEN 1 AND 200),
    context         text        NOT NULL DEFAULT '' CHECK (char_length(context) <= 2000),
    instruction     text        NOT NULL DEFAULT '' CHECK (char_length(instruction) <= 2000),
    expected_result text        NOT NULL DEFAULT '' CHECK (char_length(expected_result) <= 2000),
    status          text        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'ready', 'canceled')),
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX task_workspace_created_idx ON task (workspace_id, created_at DESC);

-- +goose Down
DROP TABLE task;
