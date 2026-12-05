-- Measured rows are kept per speculative mode (SPEC-speed.md, slice 2): turning speculation on or off starts a fresh
-- measurement instead of mixing numbers. The plain speed is the median of answers with no drafts. SQLite cannot change
-- a primary key, so the table is rebuilt; every earlier row was measured without speculation, so it becomes 'off'.
CREATE TABLE model_fit_new (
  model_id                TEXT    NOT NULL,
  projector               INTEGER NOT NULL,   -- 1 when the projector loads
  args                    TEXT    NOT NULL,   -- the user's args, config.JoinArgs
  context                 INTEGER NOT NULL,
  placement               TEXT    NOT NULL,   -- gpu, experts, layers, cpu
  layers                  INTEGER NOT NULL,   -- 0 unless placement is layers
  file_bytes              INTEGER NOT NULL,
  file_mtime              INTEGER NOT NULL,   -- unix nanoseconds
  vram_bytes              INTEGER,            -- NULL: no load measured yet
  ram_bytes               INTEGER,
  tokens_per_second       REAL,               -- NULL: no answer measured yet
  measured_at             INTEGER NOT NULL,   -- unix milliseconds
  gpu_expert_layers       INTEGER,            -- NULL: not known
  speculative             TEXT    NOT NULL DEFAULT 'off',  -- off, ngram, mtp+ngram
  plain_tokens_per_second REAL,               -- NULL: no answer without drafts measured yet
  PRIMARY KEY (model_id, projector, args, context, placement, layers, speculative)
) STRICT;
INSERT INTO model_fit_new (model_id, projector, args, context, placement, layers, file_bytes, file_mtime, vram_bytes,
    ram_bytes, tokens_per_second, measured_at, gpu_expert_layers)
  SELECT model_id, projector, args, context, placement, layers, file_bytes, file_mtime, vram_bytes, ram_bytes,
    tokens_per_second, measured_at, gpu_expert_layers FROM model_fit;
DROP TABLE model_fit;
ALTER TABLE model_fit_new RENAME TO model_fit;
