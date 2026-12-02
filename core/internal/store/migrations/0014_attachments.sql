-- Files attached to a message. A row is pending (chat_id NULL) until a run uses it; pending rows older than 24 h are
-- removed at startup. No foreign key to chats: the attachments package removes a chat's rows with its files.
CREATE TABLE attachments (
  id         TEXT PRIMARY KEY,
  chat_id    TEXT,               -- NULL = pending (not sent yet)
  kind       TEXT NOT NULL CHECK (kind IN ('text', 'image')),
  name       TEXT NOT NULL,
  mime       TEXT NOT NULL,
  size       INTEGER NOT NULL,
  tokens     INTEGER NOT NULL,
  text_path  TEXT,               -- below data/attachments, e.g. 'pending/<id>.txt'; NULL = no text
  created_at INTEGER NOT NULL    -- Unix ms
) STRICT;
CREATE INDEX attachments_chat ON attachments (chat_id);
