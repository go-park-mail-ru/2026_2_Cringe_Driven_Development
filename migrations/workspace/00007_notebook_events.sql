-- +goose Up
CREATE TABLE workspace.notebook_event_streams (
    kind smallint NOT NULL,
    stream_id bigint NOT NULL,
    notebook_id bigint NOT NULL,
    head bigint NOT NULL DEFAULT 0,
    floor bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, stream_id, notebook_id)
);

CREATE TABLE workspace.notebook_events (
    kind smallint NOT NULL,
    stream_id bigint NOT NULL,
    notebook_id bigint NOT NULL,
    seq bigint NOT NULL,
    event_type text NOT NULL,
    cell_id text NOT NULL,
    session_id uuid,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (kind, stream_id, notebook_id, seq)
);
CREATE INDEX notebook_events_recorded_at ON workspace.notebook_events(recorded_at);

-- +goose StatementBegin
CREATE FUNCTION workspace.append_notebook_event(
    stream_kind smallint, owner_key bigint, notebook_key bigint, event_name text,
    cell text DEFAULT '', session uuid DEFAULT NULL
) RETURNS void LANGUAGE plpgsql AS $$
DECLARE position bigint;
BEGIN
    INSERT INTO workspace.notebook_event_streams AS s(kind, stream_id, notebook_id, head)
    VALUES (stream_kind, owner_key, notebook_key, 1)
    ON CONFLICT (kind, stream_id, notebook_id)
    DO UPDATE SET head = s.head + 1
    RETURNING head INTO position;

    INSERT INTO workspace.notebook_events(kind, stream_id, notebook_id, seq, event_type, cell_id, session_id)
    VALUES (stream_kind, owner_key, notebook_key, position, event_name, cell, session);
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION workspace.record_notebook_change() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF TG_TABLE_NAME = 'cell_comments' THEN
        IF TG_OP = 'DELETE' THEN
            PERFORM workspace.append_notebook_event(1::smallint, OLD.notebook_id, 0, 'comments.changed', OLD.cell_id);
        ELSE
            PERFORM workspace.append_notebook_event(1::smallint, NEW.notebook_id, 0, 'comments.changed', NEW.cell_id);
        END IF;
    ELSE
        PERFORM workspace.append_notebook_event(1::smallint, NEW.notebook_id, 0, 'cell.output.changed', NEW.cell_id);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER notebook_comment_events AFTER INSERT OR UPDATE OR DELETE ON workspace.cell_comments
FOR EACH ROW EXECUTE FUNCTION workspace.record_notebook_change();

CREATE TRIGGER notebook_output_events
AFTER UPDATE OF outputs, execution_count, output_truncated, has_execution_count, has_runtime_metadata ON workspace.notebook_cell_data
FOR EACH ROW WHEN (
    (OLD.outputs, OLD.execution_count, OLD.output_truncated, OLD.has_execution_count, OLD.has_runtime_metadata)
    IS DISTINCT FROM
    (NEW.outputs, NEW.execution_count, NEW.output_truncated, NEW.has_execution_count, NEW.has_runtime_metadata)
)
EXECUTE FUNCTION workspace.record_notebook_change();

-- +goose StatementBegin
CREATE FUNCTION workspace.record_runtime_change() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE owner_key bigint;
BEGIN
    IF TG_TABLE_NAME = 'runtime_sessions' THEN
        PERFORM workspace.append_notebook_event(2::smallint, NEW.owner_id, NEW.notebook_id, 'runtime.changed', '', NEW.id);
    ELSE
        SELECT owner_id INTO owner_key FROM workspace.runtime_sessions WHERE id = NEW.session_id;
        IF FOUND THEN
            PERFORM workspace.append_notebook_event(2::smallint, owner_key, NEW.notebook_id, 'runtime.changed', '', NEW.session_id);
        END IF;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- Блокировки строк исполнения берутся до счётчиков журнала даже при пакетной записи.
CREATE CONSTRAINT TRIGGER notebook_runtime_started AFTER INSERT ON workspace.runtime_sessions
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION workspace.record_runtime_change();

CREATE CONSTRAINT TRIGGER notebook_runtime_changed AFTER UPDATE OF state, data ON workspace.runtime_sessions
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (
    OLD.state IS DISTINCT FROM NEW.state
    OR ((OLD.data->'public') - 'last_activity_at') IS DISTINCT FROM ((NEW.data->'public') - 'last_activity_at')
)
EXECUTE FUNCTION workspace.record_runtime_change();

CREATE CONSTRAINT TRIGGER notebook_execution_admitted AFTER INSERT ON workspace.runtime_executions
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION workspace.record_runtime_change();

CREATE CONSTRAINT TRIGGER notebook_execution_changed AFTER UPDATE OF data ON workspace.runtime_executions
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (
    (OLD.data->'Public', OLD.data->'Dispatch') IS DISTINCT FROM (NEW.data->'Public', NEW.data->'Dispatch')
)
EXECUTE FUNCTION workspace.record_runtime_change();

-- +goose StatementBegin
CREATE FUNCTION workspace.record_slot_change() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    PERFORM workspace.append_notebook_event(3::smallint, NEW.user_id, 0, 'slot.changed');
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER notebook_slot_changed AFTER UPDATE OF active_session_id ON workspace.user_guards
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.active_session_id IS DISTINCT FROM NEW.active_session_id)
EXECUTE FUNCTION workspace.record_slot_change();

-- До выдачи прав на новые таблицы старый Workspace продолжает штатные записи
-- через функции триггеров с правами роли миграции.
REVOKE EXECUTE ON FUNCTION workspace.append_notebook_event(smallint,bigint,bigint,text,text,uuid) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION workspace.record_notebook_change(),workspace.record_runtime_change(),workspace.record_slot_change() FROM PUBLIC;

-- +goose Down
DROP TRIGGER notebook_slot_changed ON workspace.user_guards;
DROP TRIGGER notebook_execution_changed ON workspace.runtime_executions;
DROP TRIGGER notebook_execution_admitted ON workspace.runtime_executions;
DROP TRIGGER notebook_runtime_changed ON workspace.runtime_sessions;
DROP TRIGGER notebook_runtime_started ON workspace.runtime_sessions;
DROP TRIGGER notebook_output_events ON workspace.notebook_cell_data;
DROP TRIGGER notebook_comment_events ON workspace.cell_comments;
DROP FUNCTION workspace.record_slot_change();
DROP FUNCTION workspace.record_runtime_change();
DROP FUNCTION workspace.record_notebook_change();
DROP FUNCTION workspace.append_notebook_event(smallint,bigint,bigint,text,text,uuid);
DROP TABLE workspace.notebook_events;
DROP TABLE workspace.notebook_event_streams;
