-- Widen the status constraint, preserving decisions and one-use receipts (Q129).
CREATE TABLE approvals_v3 (
    id              TEXT PRIMARY KEY,
    requester       TEXT    NOT NULL,
    approver        TEXT    NOT NULL DEFAULT '',
    action          TEXT    NOT NULL,
    subject         TEXT    NOT NULL,
    reason          TEXT    NOT NULL DEFAULT '',
    scope           TEXT    NOT NULL,
    plan_hash       TEXT    NOT NULL DEFAULT '',
    status          TEXT    NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'cancelled', 'expired', 'revoked')),
    created_at      TEXT    NOT NULL,
    decided_at      TEXT,
    expires_at      TEXT,
    decision_reason TEXT    NOT NULL DEFAULT '',
    used_at         TEXT
);

INSERT INTO approvals_v3
    (id, requester, approver, action, subject, reason, scope, plan_hash, status, created_at, decided_at, expires_at, decision_reason, used_at)
SELECT id, requester, approver, action, subject, reason, scope, plan_hash, status, created_at, decided_at, expires_at, decision_reason, used_at
FROM approvals;
DROP TABLE approvals;
ALTER TABLE approvals_v3 RENAME TO approvals;

CREATE INDEX approvals_status ON approvals (status, created_at, id);

-- At most one open (pending) approval per action and subject.
CREATE UNIQUE INDEX approvals_open ON approvals (action, subject) WHERE status = 'pending';
