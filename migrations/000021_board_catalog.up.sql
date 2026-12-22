BEGIN;

-- Старые заказы привязаны к конкретной партии через (board_id, organization_id).
-- Для каталога оставляем только снимок спецификации, партию выберем при отгрузке.
ALTER TABLE order_boards
    ALTER COLUMN board_id DROP NOT NULL,
    ALTER COLUMN position_number DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'order_boards'::regclass
                   AND conname = 'order_boards_catalog_item') THEN
        ALTER TABLE order_boards ADD CONSTRAINT order_boards_catalog_item CHECK (
            (board_id IS NOT NULL AND position_number IS NOT NULL)
            OR (board_id IS NULL AND position_number IS NULL
                AND btrim(species) <> '' AND height_mm > 0 AND length_mm > 0
                AND (width_mm > 0 OR (board_type = 'unedged' AND width_mm = 0))
                AND count > 0 AND volume_m3 > 0 AND price >= 0)
        );
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_boards_catalog_fifo
    ON boards (organization_id, board_type, species, height_mm, width_mm, length_mm, grade, id)
    WHERE count > 0;

-- Одна строка в заказе может дать сотни движений в продаже. Ограничиваем
-- выборку документом при списании и чтении, партией при проверке отмены.
CREATE INDEX IF NOT EXISTS idx_order_boards_org_order ON order_boards (organization_id, order_id, id);
CREATE INDEX IF NOT EXISTS idx_sale_boards_org_sale ON sale_boards (organization_id, sale_id, board_id);
CREATE INDEX IF NOT EXISTS idx_order_boards_org_board ON order_boards (organization_id, board_id) WHERE board_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_sale_boards_org_board ON sale_boards (organization_id, board_id);

-- Литры в партии округлялись при поступлении. При отмене нужно вернуть их
-- точно, даже если объём всей строки заказа округлён иначе. Для старых продаж
-- используем volume_m3 и ROUND(price * volume_m3, 2) соответственно.
ALTER TABLE sale_boards
    ADD COLUMN IF NOT EXISTS stock_volume_m3 NUMERIC(12,3) CHECK (stock_volume_m3 > 0),
    ADD COLUMN IF NOT EXISTS line_total NUMERIC(12,2) CHECK (line_total >= 0);

COMMIT;
