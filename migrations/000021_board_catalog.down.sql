BEGIN;

LOCK TABLE boards, order_boards, sale_boards IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM order_boards WHERE board_id IS NULL) THEN
        RAISE EXCEPTION 'Есть заказы по спецификациям без привязки к партии. Откат невозможен';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'sale_boards'::regclass
               AND attname = 'stock_volume_m3' AND NOT attisdropped) THEN
        IF EXISTS (SELECT 1 FROM sale_boards
                   WHERE stock_volume_m3 <> volume_m3 OR line_total <> ROUND(price * volume_m3, 2)) THEN
            RAISE EXCEPTION 'Откат приведёт к потере точного объёма списания или суммы продажи';
        END IF;
    END IF;
END $$;

ALTER TABLE sale_boards
    DROP COLUMN IF EXISTS line_total,
    DROP COLUMN IF EXISTS stock_volume_m3;
DROP INDEX IF EXISTS idx_boards_catalog_fifo;
DROP INDEX IF EXISTS idx_order_boards_org_order, idx_sale_boards_org_sale,
    idx_order_boards_org_board, idx_sale_boards_org_board;
ALTER TABLE order_boards
    DROP CONSTRAINT IF EXISTS order_boards_catalog_item,
    ALTER COLUMN board_id SET NOT NULL,
    ALTER COLUMN position_number SET NOT NULL;

COMMIT;
