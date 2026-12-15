BEGIN;

-- Блокируем запись, чтобы новые позиции не появились между проверкой и удалением поля.
LOCK TABLE sawing_operations, board_receipts, boards, order_boards, sale_boards IN ACCESS EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM boards WHERE board_type = 'unedged')
        OR EXISTS (SELECT 1 FROM order_boards WHERE board_type = 'unedged')
        OR EXISTS (SELECT 1 FROM sale_boards WHERE board_type = 'unedged')
        OR EXISTS (SELECT 1 FROM sawing_operations WHERE produced_boards @> '[{"board_type":"unedged"}]')
        OR EXISTS (SELECT 1 FROM board_receipts WHERE items @> '[{"board_type":"unedged"}]') THEN
        RAISE EXCEPTION 'Есть записи о необрезной доске. Откат миграции приведёт к потере данных о виде досок';
    END IF;
END $$;

ALTER TABLE sale_boards DROP COLUMN board_type;
ALTER TABLE order_boards DROP COLUMN board_type;
ALTER TABLE boards DROP COLUMN board_type;

COMMIT;
