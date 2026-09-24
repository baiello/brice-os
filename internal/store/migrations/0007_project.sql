-- +goose Up
-- A project belongs to one workspace. A task may belong to a project of its
-- own workspace: the composite key refuses any other, and ignores a task
-- without one. Nothing cascades.
CREATE TABLE project (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid        NOT NULL REFERENCES workspace (id),
    name         text        NOT NULL CHECK (name = btrim(name) AND char_length(name) BETWEEN 1 AND 80),
    created_at   timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (workspace_id, id)
);

ALTER TABLE task
    ADD COLUMN project_id uuid,
    ADD CONSTRAINT task_project_fkey FOREIGN KEY (workspace_id, project_id) REFERENCES project (workspace_id, id);
CREATE INDEX task_project_created_idx ON task (project_id, created_at DESC) WHERE project_id IS NOT NULL;

-- +goose Down
-- Tasks stay; only their link to a project goes.
ALTER TABLE task DROP COLUMN project_id;
DROP TABLE project;
