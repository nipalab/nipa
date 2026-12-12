-- Drops the settings column. The locks deleted or made global by the up
-- migration are not restored.
ALTER TABLE projects DROP COLUMN settings;
