CREATE TABLE audit_events (
  id         INTEGER PRIMARY KEY,
  at         TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  actor      TEXT NOT NULL,
  actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'token', 'module', 'webhook', 'system')),
  method     TEXT NOT NULL,
  route      TEXT NOT NULL,
  target     TEXT NOT NULL DEFAULT '',
  status     INTEGER NOT NULL,
  client_ip  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_events_at ON audit_events (at);
