-- What the study needs to know about each AI answer. Deleted with the rest after RETENTION_DAYS.
ALTER TABLE chat_logs
    ADD COLUMN trace           text    NOT NULL DEFAULT '',  -- joins ai_calls
    ADD COLUMN outcome         text    NOT NULL DEFAULT '',  -- answered, general, no_source, screened; '' before this was recorded
    ADD COLUMN model           text    NOT NULL DEFAULT '',  -- the model that wrote the answer; '' when none was asked
    ADD COLUMN free            boolean NOT NULL DEFAULT false,
    ADD COLUMN prompt_version  text    NOT NULL DEFAULT '',
    ADD COLUMN retrieve_ms     integer NOT NULL DEFAULT 0,
    ADD COLUMN tokens_in       integer NOT NULL DEFAULT 0,
    ADD COLUMN tokens_out      integer NOT NULL DEFAULT 0,   -- includes tokens_thinking
    ADD COLUMN tokens_thinking integer NOT NULL DEFAULT 0,
    ADD COLUMN retrieval       jsonb   NOT NULL DEFAULT '[]'; -- passages found, best first, with their scores

-- Every request to an AI service, and every question turned away before one. Holds no text and no visitor.
CREATE TABLE ai_calls (
    id              bigserial   PRIMARY KEY,
    created_at      timestamptz NOT NULL DEFAULT now(),
    trace           text        NOT NULL DEFAULT '',
    kind            text        NOT NULL,
    model           text        NOT NULL DEFAULT '',
    free            boolean     NOT NULL DEFAULT false,
    error           text        NOT NULL DEFAULT '',
    latency_ms      integer     NOT NULL DEFAULT 0,
    tokens_in       integer     NOT NULL DEFAULT 0,
    tokens_out      integer     NOT NULL DEFAULT 0,
    tokens_thinking integer     NOT NULL DEFAULT 0
);
CREATE INDEX ai_calls_created_idx ON ai_calls(created_at);
