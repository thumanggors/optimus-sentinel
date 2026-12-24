-- Alerts waiting to be sent, one row per channel. The alert is copied, so that
-- what is sent is what held when it was queued. Rows are kept after sending:
-- done_at marks them finished.

CREATE TABLE outbox (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    alert_id   INTEGER NOT NULL REFERENCES alerts (id),
    device_id  TEXT NOT NULL REFERENCES devices (id),
    channel    TEXT NOT NULL CHECK (channel IN ('webhook', 'desktop')),
    rule_id    TEXT NOT NULL,
    severity   INTEGER NOT NULL,
    state      TEXT NOT NULL,
    message    TEXT NOT NULL,
    opened_at  TEXT NOT NULL,
    created_at TEXT NOT NULL,
    due_at     TEXT NOT NULL,
    attempts   INTEGER NOT NULL,
    done_at    TEXT,
    ok         INTEGER
);
CREATE INDEX outbox_due ON outbox (channel, done_at, due_at);
