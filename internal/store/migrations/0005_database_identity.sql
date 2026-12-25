-- Tells this database apart from any other, for clients that remember ids of its
-- rows. A restored copy keeps the id.

CREATE TABLE database_identity (
    single INTEGER PRIMARY KEY CHECK (single = 1),
    id     TEXT NOT NULL
);
INSERT INTO database_identity VALUES (1, lower(hex(randomblob(16))));
