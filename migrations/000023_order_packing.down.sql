BEGIN;

LOCK TABLE order_boards IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'order_boards'::regclass
               AND attname = 'packed_count' AND NOT attisdropped) THEN
        IF EXISTS (SELECT 1 FROM order_boards WHERE packed_count <> count OR picks <> '[]'::jsonb
                   OR (board_id IS NULL AND volume_m3 <= 0)) THEN
            RAISE EXCEPTION 'Откат приведёт к потере данных о комплектации заказов';
        END IF;
        ALTER TABLE order_boards
            DROP CONSTRAINT order_boards_catalog_item,
            DROP COLUMN packed_count,
            DROP COLUMN picks,
            ADD CONSTRAINT order_boards_catalog_item CHECK (
                (board_id IS NOT NULL AND position_number IS NOT NULL)
                OR (board_id IS NULL AND position_number IS NULL
                    AND btrim(species) <> '' AND height_mm > 0 AND length_mm > 0
                    AND (width_mm > 0 OR (board_type = 'unedged' AND width_mm = 0))
                    AND count > 0 AND volume_m3 > 0 AND price >= 0)
            );
    END IF;
END $$;

COMMIT;
