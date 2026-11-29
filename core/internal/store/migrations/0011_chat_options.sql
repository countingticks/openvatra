-- A chat's answer options as the JSON of event.ChatOptions; '' = never set, read as the defaults.
ALTER TABLE chats ADD COLUMN options TEXT NOT NULL DEFAULT '';
-- The chat this one was branched from; unused until the branch feature.
ALTER TABLE chats ADD COLUMN branched_from TEXT;
