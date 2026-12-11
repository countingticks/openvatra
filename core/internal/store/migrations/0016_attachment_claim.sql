-- claimed_at (Unix ms) is when an input.received first named the attachment: the send that uses it. NULL = no input
-- names it yet, so the hourly cleanup may remove it after 24 h and DELETE /api/attachments/{id} may remove it now.
-- The chatViews projector sets it in the send's own transaction (claim rule, SPEC-audit.md decision 25); earlier
-- rows an input names are claimed at their own created_at.
ALTER TABLE attachments ADD COLUMN claimed_at INTEGER;
UPDATE attachments SET claimed_at = created_at WHERE id IN (
  SELECT a.value ->> '$.id' FROM events e, json_each(e.data, '$.attachments') a WHERE e.type = 'input.received');
CREATE INDEX attachments_unclaimed ON attachments (created_at) WHERE claimed_at IS NULL;
