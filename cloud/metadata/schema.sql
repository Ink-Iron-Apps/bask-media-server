-- What The Movie Database answered, kept so that it is asked once for
-- everybody rather than once for every household.
--
-- Nothing says who asked. A row is a question about a film and its answer.
CREATE TABLE IF NOT EXISTS answers (
    -- The path and the parameters that matter, in a fixed order.
    question   TEXT PRIMARY KEY,
    status     INTEGER NOT NULL,
    body       TEXT NOT NULL,
    fetched_at INTEGER NOT NULL,
    -- To the day, which is all that deciding what to keep needs.
    used_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS answers_fetched ON answers(fetched_at);
