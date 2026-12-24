-- IDs of the ATA prefail attributes in a reading, and of those below their
-- threshold, as JSON arrays. NULL means unavailable, as in every older row.

ALTER TABLE snapshots ADD COLUMN prefail_ids TEXT;
ALTER TABLE snapshots ADD COLUMN prefail_failing_ids TEXT;
