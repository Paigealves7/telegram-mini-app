BEGIN;

-- Откат удаляет только снимки выпуска, сохраняя склад и историю движений.
ALTER TABLE sawing_operations DROP COLUMN IF EXISTS produced_boards;

COMMIT;
