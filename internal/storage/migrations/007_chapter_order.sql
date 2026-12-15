-- Old snapshots do not contain the catalog order.
ALTER TABLE lesson_observations ADD COLUMN chapter_position INTEGER CHECK (chapter_position > 0);
