-- For the last row of a device by id. The indexes on (device_id, taken_at) are
-- in the order of the clock, which can go back.

CREATE INDEX snapshots_device ON snapshots (device_id);
CREATE INDEX assessments_device ON assessments (device_id);
