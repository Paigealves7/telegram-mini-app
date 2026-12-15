BEGIN;

-- Старые строки можно восстановить только по доступным на момент миграции
-- характеристикам. Повторный запуск Compose не перезаписывает историю.
DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['order_boards', 'sale_boards'] LOOP
        IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = tbl::regclass
                   AND attname = 'position_number' AND NOT attisdropped) THEN
            CONTINUE;
        END IF;
        EXECUTE format('ALTER TABLE %I
            ADD COLUMN position_number bigint,
            ADD COLUMN species text,
            ADD COLUMN grade text,
            ADD COLUMN height_mm int,
            ADD COLUMN width_mm int,
            ADD COLUMN length_mm int', tbl);
        EXECUTE format('UPDATE %I AS item
            SET position_number = b.position_number, species = b.species, grade = b.grade,
                height_mm = b.height_mm, width_mm = b.width_mm, length_mm = b.length_mm
            FROM boards b
            WHERE b.organization_id = item.organization_id AND b.id = item.board_id', tbl);
        EXECUTE format('ALTER TABLE %I
            ALTER COLUMN position_number SET NOT NULL,
            ALTER COLUMN species SET NOT NULL,
            ALTER COLUMN grade SET NOT NULL,
            ALTER COLUMN height_mm SET NOT NULL,
            ALTER COLUMN width_mm SET NOT NULL,
            ALTER COLUMN length_mm SET NOT NULL', tbl);
    END LOOP;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'boards'::regclass
                   AND conname = 'boards_positive_stock_volume') THEN
        -- Как в BoardVolume, округляем всю позицию один раз, до литров.
        UPDATE boards
        SET volume_m3 = ROUND(height_mm::numeric * width_mm * length_mm * count * 0.000000001, 3)
        WHERE count > 0 AND volume_m3 = 0
          AND height_mm > 0 AND width_mm > 0 AND length_mm > 0;
        IF EXISTS (SELECT 1 FROM boards WHERE count > 0 AND volume_m3 <= 0) THEN
            RAISE EXCEPTION 'Есть доски без объёма. Проверьте размеры и количество перед миграцией';
        END IF;
        ALTER TABLE boards ADD CONSTRAINT boards_positive_stock_volume
            CHECK (count <= 0 OR volume_m3 > 0);
    END IF;
END
$$;

COMMIT;
