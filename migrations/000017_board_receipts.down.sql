BEGIN;

-- При откате сохраняем текущие остатки и ссылки из продаж и заказов.
DROP TRIGGER IF EXISTS boards_receipt_usage ON boards;
DROP FUNCTION IF EXISTS mark_board_receipt_used();
ALTER TABLE boards
    DROP COLUMN IF EXISTS receipt_used,
    DROP COLUMN IF EXISTS receipt_id;
DROP TABLE IF EXISTS board_receipts;

COMMIT;
