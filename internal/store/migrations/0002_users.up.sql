-- Progress becomes per user; content stays shared (DRIP-22). Everything that
-- existed before belongs to the local owner, whose id is the constant 'local'
-- (domain.LocalUserID).

-- schedules: the primary key becomes (user_id, card_id). SQLite cannot change
-- a primary key in place, so the table is rebuilt. Nothing references
-- schedules, so dropping the old table cannot trip a foreign key.
CREATE TABLE schedules_new (
    user_id        TEXT NOT NULL CHECK (user_id != ''),
    card_id        TEXT NOT NULL REFERENCES items(id),
    due            TEXT NOT NULL,
    stability      REAL NOT NULL,
    difficulty     REAL NOT NULL,
    elapsed_days   INTEGER NOT NULL,
    scheduled_days INTEGER NOT NULL,
    reps           INTEGER NOT NULL,
    lapses         INTEGER NOT NULL,
    fsrs_state     INTEGER NOT NULL,
    last_review    TEXT,
    PRIMARY KEY (user_id, card_id)
);
INSERT INTO schedules_new (user_id, card_id, due, stability, difficulty, elapsed_days,
        scheduled_days, reps, lapses, fsrs_state, last_review)
    SELECT 'local', card_id, due, stability, difficulty, elapsed_days,
        scheduled_days, reps, lapses, fsrs_state, last_review
    FROM schedules;
DROP TABLE schedules;
ALTER TABLE schedules_new RENAME TO schedules;
CREATE INDEX schedules_user_due ON schedules (user_id, due);

-- reviews and threads gain an owner column. The default exists only to
-- backfill the rows already there; the store always writes user_id and refuses
-- an empty one. threads is not rebuilt because messages references it, and a
-- rebuild would mean dropping a parent table with foreign keys on.
ALTER TABLE reviews ADD COLUMN user_id TEXT NOT NULL DEFAULT 'local';
CREATE INDEX reviews_user_at ON reviews (user_id, reviewed_at);
ALTER TABLE threads ADD COLUMN user_id TEXT NOT NULL DEFAULT 'local';
CREATE INDEX threads_user ON threads (user_id, updated_at);

-- learns: a user's "Learn this" adds. A learned fact's card comes first among
-- that user's new cards. Before this migration "learned" meant a card that is
-- not rejected was made from the fact, so exactly those become the owner's.
CREATE TABLE learns (
    user_id    TEXT NOT NULL CHECK (user_id != ''),
    fact_id    TEXT NOT NULL REFERENCES items(id),
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, fact_id)
);
INSERT INTO learns (user_id, fact_id, created_at)
    SELECT 'local', fact_id, MIN(created_at)
    FROM items
    WHERE type = 'card' AND fact_id != '' AND state != 'rejected'
        AND fact_id IN (SELECT id FROM items)
    GROUP BY fact_id;
