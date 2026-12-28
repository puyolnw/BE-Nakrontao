-- How much the paid AI services are used, per day. Google gives no way to read the remaining credit
-- with an API key, so the back office estimates it from these counts. No question text is kept here.
CREATE TABLE ai_usage (
    day        date   NOT NULL,
    kind       text   NOT NULL,           -- chat, translate or search
    model      text   NOT NULL,
    calls      bigint NOT NULL DEFAULT 0,
    failed     bigint NOT NULL DEFAULT 0,
    tokens_in  bigint NOT NULL DEFAULT 0,
    tokens_out bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (day, kind, model)
);
