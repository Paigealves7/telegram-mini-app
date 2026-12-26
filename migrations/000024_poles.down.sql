BEGIN;
LOCK TABLE pole_operations, poles, pole_adjustments, order_logs, order_poles, sale_logs, sale_poles IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM pole_operations) OR EXISTS (SELECT FROM order_logs)
        OR EXISTS (SELECT FROM order_poles) OR EXISTS (SELECT FROM sale_logs) THEN
        RAISE EXCEPTION 'Откат запрещён, есть операции со столбами или продажи и заказы брёвен';
    END IF;
END $$;
DROP TABLE sale_poles, sale_logs, order_poles, order_logs, pole_adjustments, poles, pole_operations;
COMMIT;
