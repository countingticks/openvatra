-- Measured rows are kept per KV cache pair (SPEC-audit.md, slice 12; decision 48): fit now steps the cache down to
-- keep a model on the GPU, and a load at q4_0 values takes less memory than one at q8_0. SQLite cannot change a
-- primary key, so the table is rebuilt; every earlier row was measured at core's q8_0/q8_0, so it becomes that.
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
  cache_k                 TEXT    NOT NULL DEFAULT 'q8_0', -- KV cache types, as llama-server spells them
  cache_v                 TEXT    NOT NULL DEFAULT 'q8_0',
  PRIMARY KEY (model_id, projector, args, context, placement, layers, speculative, cache_k, cache_v)
) STRICT;
INSERT INTO model_fit_new (model_id, projector, args, context, placement, layers, file_bytes, file_mtime, vram_bytes,
    ram_bytes, tokens_per_second, measured_at, gpu_expert_layers, speculative, plain_tokens_per_second)
  SELECT model_id, projector, args, context, placement, layers, file_bytes, file_mtime, vram_bytes, ram_bytes,
    tokens_per_second, measured_at, gpu_expert_layers, speculative, plain_tokens_per_second FROM model_fit;
DROP TABLE model_fit;
ALTER TABLE model_fit_new RENAME TO model_fit;
