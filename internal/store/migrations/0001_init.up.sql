-- One store per estate. Timestamps are RFC 3339 UTC text. JSON columns hold
-- values that are always read and written with their row.

CREATE TABLE sources (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL,
    service       TEXT NOT NULL,
    location      TEXT NOT NULL,
    pin           TEXT NOT NULL,
    sensitivity   TEXT NOT NULL,
    sha           TEXT NOT NULL DEFAULT '',
    file_count    INTEGER NOT NULL DEFAULT 0,
    synced_at     TEXT,
    sync_error    TEXT NOT NULL DEFAULT '',
    ai_commits    INTEGER NOT NULL DEFAULT 0,
    total_commits INTEGER NOT NULL DEFAULT 0,
    -- A source dropped from estate.yaml is kept, marked removed, so the items
    -- grounded in it keep a parent.
    removed       INTEGER NOT NULL DEFAULT 0
);

-- The files of each source at its latest synced SHA. Replaced on every sync.
CREATE TABLE files (
    source_id      TEXT NOT NULL REFERENCES sources(id),
    path           TEXT NOT NULL,
    blob_sha       TEXT NOT NULL,
    size           INTEGER NOT NULL,
    ai_commits     INTEGER NOT NULL DEFAULT 0,
    commits        INTEGER NOT NULL DEFAULT 0,
    last_commit_at TEXT,
    PRIMARY KEY (source_id, path)
);

-- Facts and cards. The excerpt columns are the grounding: which file, at which
-- commit, which blob, and the quoted text.
CREATE TABLE items (
    id            TEXT PRIMARY KEY,
    type          TEXT NOT NULL CHECK (type IN ('fact', 'card')),
    kind          TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL CHECK (state IN ('proposed', 'blocked', 'approved', 'rejected', 'stale', 'flagged')),
    service       TEXT NOT NULL,
    domain        TEXT NOT NULL,
    concept       TEXT NOT NULL DEFAULT '',
    prompt        TEXT NOT NULL,
    answer        TEXT NOT NULL,
    origin        TEXT NOT NULL DEFAULT '',
    source_id     TEXT NOT NULL REFERENCES sources(id),
    path          TEXT NOT NULL,
    sha           TEXT NOT NULL,
    blob_sha      TEXT NOT NULL,
    start_line    INTEGER NOT NULL,
    end_line      INTEGER NOT NULL,
    excerpt_text  TEXT NOT NULL,
    quote         TEXT NOT NULL,
    claims        TEXT NOT NULL DEFAULT '[]',
    citations     TEXT NOT NULL DEFAULT '[]',
    checks        TEXT NOT NULL DEFAULT '[]',
    block_reason  TEXT NOT NULL DEFAULT '',
    stale_reason  TEXT NOT NULL DEFAULT '',
    flag_reason   TEXT NOT NULL DEFAULT '',
    written_by    TEXT NOT NULL,
    checked_by    TEXT NOT NULL DEFAULT '',
    fact_id       TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    approved_at   TEXT
);
CREATE INDEX items_type_state ON items (type, state);
CREATE INDEX items_source_path ON items (source_id, path);
CREATE INDEX items_service ON items (service);

-- FSRS memory state, one row per approved card. Written only by the review
-- package.
CREATE TABLE schedules (
    card_id        TEXT PRIMARY KEY REFERENCES items(id),
    due            TEXT NOT NULL,
    stability      REAL NOT NULL,
    difficulty     REAL NOT NULL,
    elapsed_days   INTEGER NOT NULL,
    scheduled_days INTEGER NOT NULL,
    reps           INTEGER NOT NULL,
    lapses         INTEGER NOT NULL,
    fsrs_state     INTEGER NOT NULL,
    last_review    TEXT
);
CREATE INDEX schedules_due ON schedules (due);

-- The review log. rating is the user's pick; suggested is the model's.
CREATE TABLE reviews (
    id          TEXT PRIMARY KEY,
    card_id     TEXT NOT NULL REFERENCES items(id),
    rating      TEXT NOT NULL CHECK (rating IN ('again', 'hard', 'good', 'easy')),
    suggested   TEXT NOT NULL DEFAULT '',
    answer      TEXT NOT NULL DEFAULT '',
    reviewed_at TEXT NOT NULL
);
CREATE INDEX reviews_card ON reviews (card_id, reviewed_at);
CREATE INDEX reviews_at ON reviews (reviewed_at);

CREATE TABLE jobs (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL,
    state       TEXT NOT NULL CHECK (state IN ('queued', 'waiting', 'running', 'done', 'failed')),
    sensitivity TEXT NOT NULL,
    payload     TEXT NOT NULL,
    result      TEXT NOT NULL DEFAULT '',
    provider    TEXT NOT NULL DEFAULT '',
    redactions  TEXT NOT NULL DEFAULT '{}',
    attempts    INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    started_at  TEXT,
    finished_at TEXT
);
CREATE INDEX jobs_state ON jobs (state, created_at);

CREATE TABLE threads (
    id         TEXT PRIMARY KEY,
    mode       TEXT NOT NULL,
    title      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE messages (
    id         TEXT PRIMARY KEY,
    thread_id  TEXT NOT NULL REFERENCES threads(id),
    role       TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
    state      TEXT NOT NULL CHECK (state IN ('done', 'pending', 'failed')),
    body       TEXT NOT NULL DEFAULT '',
    claims     TEXT NOT NULL DEFAULT '[]',
    citations  TEXT NOT NULL DEFAULT '[]',
    sources    TEXT NOT NULL DEFAULT '[]',
    provider   TEXT NOT NULL DEFAULT '',
    error      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX messages_thread ON messages (thread_id, created_at);

-- Things the feed noticed: a source moved, items went stale. Feeds Today's
-- "New this week" strip and the Stats drift list.
CREATE TABLE events (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    service    TEXT NOT NULL,
    source_id  TEXT NOT NULL DEFAULT '',
    path       TEXT NOT NULL DEFAULT '',
    old_sha    TEXT NOT NULL DEFAULT '',
    new_sha    TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX events_at ON events (created_at);
