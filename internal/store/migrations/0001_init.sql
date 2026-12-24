-- Unsigned 64 bit columns have no type on purpose: values above the SQLite
-- integer range are stored as decimal text, which an INTEGER column would turn
-- into an inexact float. No foreign key cascades, so nothing is deleted
-- implicitly.

CREATE TABLE devices (
    id             TEXT PRIMARY KEY,
    identity_key   TEXT NOT NULL UNIQUE,
    model          TEXT NOT NULL,
    serial         TEXT NOT NULL,
    firmware       TEXT NOT NULL,
    wwn            TEXT NOT NULL,
    path           TEXT NOT NULL,
    protocol       TEXT NOT NULL,
    kind           TEXT NOT NULL,
    capacity_bytes,
    rating_tbw,
    weak_identity  INTEGER NOT NULL,
    first_seen     TEXT NOT NULL,
    last_seen      TEXT NOT NULL,
    seen_seq       INTEGER NOT NULL -- upsert order; unaffected by clock changes
);
CREATE INDEX devices_path ON devices (path, seen_seq);

CREATE TABLE snapshots (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id               TEXT NOT NULL REFERENCES devices (id),
    taken_at                TEXT NOT NULL,
    status                  TEXT NOT NULL,
    firmware                TEXT NOT NULL,
    temperature_c           INTEGER,
    temp_warn_c             INTEGER,
    temp_crit_c             INTEGER,
    percentage_used         INTEGER,
    available_spare_pct     INTEGER,
    spare_threshold         INTEGER,
    power_on_hours,
    power_cycles,
    bytes_written,
    bytes_read,
    media_errors,
    error_log_entries,
    unsafe_shutdowns,
    reallocated_sectors,
    reported_uncorrect,
    pending_sectors,
    offline_uncorrectable,
    crc_errors,
    critical_warning        INTEGER,
    smart_passed            INTEGER,
    prefail_below_threshold INTEGER
);
CREATE INDEX snapshots_device_time ON snapshots (device_id, taken_at);

CREATE TABLE ata_attributes (
    snapshot_id INTEGER NOT NULL REFERENCES snapshots (id),
    seq         INTEGER NOT NULL, -- position in the report; drives may repeat an ID
    attr_id     INTEGER NOT NULL,
    name        TEXT NOT NULL,
    value       INTEGER NOT NULL,
    worst       INTEGER NOT NULL,
    thresh      INTEGER NOT NULL,
    raw         NOT NULL,
    when_failed TEXT NOT NULL,
    prefail     INTEGER NOT NULL,
    PRIMARY KEY (snapshot_id, seq)
);

CREATE TABLE raw_readings (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id TEXT NOT NULL REFERENCES devices (id),
    taken_at  TEXT NOT NULL,
    status    TEXT NOT NULL,
    data      BLOB NOT NULL -- gzip
);
CREATE INDEX raw_readings_device_time ON raw_readings (device_id, taken_at);

CREATE TABLE assessments (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id       TEXT NOT NULL REFERENCES devices (id),
    taken_at        TEXT NOT NULL,
    score           INTEGER,
    status          TEXT NOT NULL,
    confidence      TEXT NOT NULL,
    stale           INTEGER NOT NULL,
    reasons         TEXT NOT NULL, -- JSON
    wear            TEXT NOT NULL, -- JSON
    ruleset_version TEXT NOT NULL
);
CREATE INDEX assessments_device_time ON assessments (device_id, taken_at);

CREATE TABLE alerts (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id        TEXT NOT NULL REFERENCES devices (id),
    rule_id          TEXT NOT NULL,
    severity         INTEGER NOT NULL,
    state            TEXT NOT NULL CHECK (state IN ('open', 'acknowledged', 'resolved')),
    message          TEXT NOT NULL,
    value            NOT NULL,
    ok_streak        INTEGER NOT NULL,
    opened_at        TEXT NOT NULL,
    resolved_at      TEXT,
    last_notified_at TEXT
);
CREATE UNIQUE INDEX alerts_one_active ON alerts (device_id, rule_id) WHERE state != 'resolved';

CREATE TABLE deliveries (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    alert_id INTEGER NOT NULL REFERENCES alerts (id),
    channel  TEXT NOT NULL,
    ok       INTEGER NOT NULL,
    attempt  INTEGER NOT NULL,
    at       TEXT NOT NULL
);
