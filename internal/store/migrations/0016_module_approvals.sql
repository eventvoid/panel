CREATE TABLE module_approvals (
    name TEXT PRIMARY KEY,
    permissions TEXT NOT NULL,
    approved_by TEXT NOT NULL,
    approved_at TIMESTAMP NOT NULL
);
