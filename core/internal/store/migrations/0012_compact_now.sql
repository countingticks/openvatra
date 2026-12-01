-- What a run does: 'ask' answers inputs, 'compact' only summarises the chat's start (Compact now); earlier runs asked.
ALTER TABLE runs ADD COLUMN action TEXT NOT NULL DEFAULT 'ask' CHECK (action IN ('ask', 'compact'));
-- Summary rows keep what their compaction saved, so the transcript can show it; earlier ones get it from their event.
UPDATE messages SET stats = (SELECT json_object('tokensBefore', json_extract(data, '$.tokensBefore'),
    'tokensAfter', json_extract(data, '$.tokensAfter'), 'firstKeptSeq', json_extract(data, '$.firstKeptSeq'))
  FROM events WHERE events.seq = messages.seq)
WHERE role = 'summary' AND EXISTS (SELECT 1 FROM events WHERE events.seq = messages.seq);
