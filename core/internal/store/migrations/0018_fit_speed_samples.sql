-- Adaptive speculation (SPEC-audit.md, slice 15; decision 63): a row keeps the last speeds of answers with drafts and
-- without, and the engine build they were measured on, so core can tell a model that drafts make slower. A sample
-- from another build starts both lists again.
ALTER TABLE model_fit ADD COLUMN sample_engine TEXT;   -- NULL: no sample yet
ALTER TABLE model_fit ADD COLUMN drafted_speeds TEXT;  -- JSON array of tokens per second, oldest first
ALTER TABLE model_fit ADD COLUMN plain_speeds TEXT;    -- the same for answers without drafts
