-- Drops the settings column (its own CHECK does not block DROP COLUMN). The
-- locks deleted or made global by the up migration are not restored.
ALTER TABLE projects DROP COLUMN settings;
