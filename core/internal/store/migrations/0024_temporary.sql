-- Temporary chats (SPEC-audit.md, slice 33): not listed, not searched and never in messages_fts while 1; deleted when
-- the user leaves them, when core stops and when core starts.
ALTER TABLE chats ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0;
