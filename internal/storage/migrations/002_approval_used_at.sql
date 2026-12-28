-- Q130: a once-scoped approval is consumed by exactly one use.
ALTER TABLE approvals ADD COLUMN used_at TEXT;
