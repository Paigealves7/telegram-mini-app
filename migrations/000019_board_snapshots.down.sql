BEGIN;

-- Пересчитанные остатки сохраняем, чтобы не возвращать штуки без объёма.
ALTER TABLE boards DROP CONSTRAINT IF EXISTS boards_positive_stock_volume;
ALTER TABLE order_boards
    DROP COLUMN IF EXISTS position_number,
    DROP COLUMN IF EXISTS species,
    DROP COLUMN IF EXISTS grade,
    DROP COLUMN IF EXISTS height_mm,
    DROP COLUMN IF EXISTS width_mm,
    DROP COLUMN IF EXISTS length_mm;
ALTER TABLE sale_boards
    DROP COLUMN IF EXISTS position_number,
    DROP COLUMN IF EXISTS species,
    DROP COLUMN IF EXISTS grade,
    DROP COLUMN IF EXISTS height_mm,
    DROP COLUMN IF EXISTS width_mm,
    DROP COLUMN IF EXISTS length_mm;

COMMIT;
