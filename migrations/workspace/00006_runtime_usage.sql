-- +goose Up
CREATE TABLE workspace.runtime_entitlements (
    owner_id bigint NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL CHECK (ends_at > starts_at),
    plan text NOT NULL CHECK (plan IN ('lite', 'pro')),
    PRIMARY KEY (owner_id, starts_at),
    EXCLUDE USING gist (
        numrange(owner_id::numeric, owner_id::numeric, '[]') WITH =,
        tstzrange(starts_at, ends_at, '[)') WITH &&
    )
);
-- #200 writes under workspace.user_guards.
CREATE TABLE workspace.runtime_usage (
    session_id uuid PRIMARY KEY,
    owner_id bigint NOT NULL,
    notebook_id bigint NOT NULL,
    notebook_title text NOT NULL,
    started_at timestamptz NOT NULL,
    ready_at timestamptz,
    ended_at timestamptz,
    recorded_end_at timestamptz,
    stop_reason text,
    CHECK (ready_at IS NULL OR ready_at >= started_at),
    CHECK (ended_at IS NULL OR ended_at >= COALESCE(ready_at, started_at))
);
CREATE INDEX runtime_usage_owner_history ON workspace.runtime_usage(owner_id, started_at DESC, session_id DESC);
CREATE INDEX runtime_usage_owner_intervals ON workspace.runtime_usage(owner_id, ready_at) WHERE ready_at IS NOT NULL;
INSERT INTO workspace.runtime_usage(session_id, owner_id, notebook_id, notebook_title, started_at, ready_at)
SELECT s.id, s.owner_id, s.notebook_id, n.name, now(),
       CASE WHEN s.state = 'READY' OR (s.state = 'RECONNECTING' AND EXISTS (
           SELECT 1 FROM workspace.runtime_events e
           WHERE e.session_id = s.id AND e.agent_seq IS NULL
             AND e.kind = 'session_state' AND convert_from(e.body, 'UTF8')::jsonb->>'state' = 'READY'
       )) THEN now() END
FROM workspace.runtime_sessions s JOIN workspace.notebooks n ON n.id=s.notebook_id
WHERE s.state IN ('PROVISIONING', 'STARTING', 'READY', 'RECONNECTING');

-- +goose Down
DROP TABLE workspace.runtime_usage, workspace.runtime_entitlements;
