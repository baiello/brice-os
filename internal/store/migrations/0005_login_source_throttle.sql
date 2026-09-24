-- +goose Up
-- Additive: the global bucket keeps its balance, so upgrading grants no fresh
-- burst. Sources are one IPv4 address or one IPv6 /64.
CREATE TABLE login_source_throttle (
    source     cidr        PRIMARY KEY CHECK ((family(source) = 4 AND masklen(source) = 32) OR (family(source) = 6 AND masklen(source) = 64)),
    tokens     numeric     NOT NULL CHECK (tokens >= 0 AND tokens <= 5),
    updated_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > updated_at AND expires_at <= updated_at + interval '10 minutes')
);

CREATE INDEX login_source_throttle_expires_at_idx ON login_source_throttle (expires_at);

-- +goose Down
-- The previous release caps the global bucket at 5.
DROP TABLE login_source_throttle;
UPDATE login_throttle SET tokens = least(tokens, 5);
