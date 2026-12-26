BEGIN;

-- Старые заказы создавались только из наличия. При повторном запуске
-- не меняем уже сохранённые результаты ручной комплектации.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'order_boards'::regclass
                   AND attname = 'packed_count' AND NOT attisdropped) THEN
        ALTER TABLE order_boards
            ADD COLUMN packed_count integer CHECK (packed_count BETWEEN 0 AND count),
            ADD COLUMN picks jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(picks) = 'array');
        UPDATE order_boards SET packed_count = count;
        ALTER TABLE order_boards
            ALTER COLUMN packed_count SET NOT NULL,
            ALTER COLUMN packed_count SET DEFAULT 0,
            DROP CONSTRAINT order_boards_catalog_item,
            ADD CONSTRAINT order_boards_catalog_item CHECK (
                (board_id IS NOT NULL AND position_number IS NOT NULL)
                OR (board_id IS NULL AND position_number IS NULL
                    AND btrim(species) <> '' AND height_mm > 0 AND length_mm > 0
                    AND (width_mm > 0 OR (board_type = 'unedged' AND width_mm = 0))
                    AND count > 0 AND price >= 0
                    AND (volume_m3 > 0 OR (board_type = 'unedged' AND volume_m3 = 0 AND packed_count = 0)))
            );
    END IF;
END $$;

COMMIT;
