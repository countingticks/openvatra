-- A compact request is a message row of its own, so the transcript can show it (pending, done, failed or skipped).
-- SQLite cannot change a CHECK, so the table is rebuilt; seq stays the primary key, so messages_fts rowids still match.
CREATE TABLE messages_new (
  seq        INTEGER PRIMARY KEY,
  chat_id    TEXT NOT NULL REFERENCES chats ON DELETE CASCADE,
  run_id     TEXT NOT NULL,
  role       TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'summary', 'compact')),
  parts      TEXT NOT NULL,                  -- JSON: [{kind, text}]
  stats      TEXT NOT NULL DEFAULT '{}',     -- JSON
  partial    INTEGER NOT NULL DEFAULT 0,
  failed     INTEGER NOT NULL DEFAULT 0,
  retracted  INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
) STRICT;
INSERT INTO messages_new (seq, chat_id, run_id, role, parts, stats, partial, failed, retracted, created_at)
  SELECT seq, chat_id, run_id, role, parts, stats, partial, failed, retracted, created_at FROM messages;
DROP TABLE messages;
ALTER TABLE messages_new RENAME TO messages;
CREATE INDEX messages_chat ON messages (chat_id, seq);

-- Earlier compact runs get their row: done when its compaction completed, failed with the run's error, else skipped.
INSERT INTO messages (seq, chat_id, run_id, role, parts, stats, retracted, created_at)
  SELECT r.first_seq, r.chat_id, r.id, 'compact', '[]',
    CASE
      WHEN EXISTS (SELECT 1 FROM events e WHERE e.stream = 'run:' || r.id AND e.type = 'compaction.completed')
        THEN json_object('state', 'done')
      WHEN r.state = 'failed'
        THEN json_object('state', 'failed', 'error', json_object('code', r.error_code, 'message', r.error_message))
      ELSE json_object('state', 'skipped')
    END,
    EXISTS (SELECT 1 FROM messages m WHERE m.run_id = r.id AND m.retracted = 1), r.created_at
  FROM runs r WHERE r.action = 'compact';
