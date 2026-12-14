BEGIN;

LOCK TABLE organizations IN EXCLUSIVE MODE;

DROP TRIGGER IF EXISTS trg_stock_adjustment ON stock_adjustments;
DROP TRIGGER IF EXISTS trg_firewood_stock_adjustment ON firewood_stock_adjustments;
DROP FUNCTION IF EXISTS check_stock_adjustment();
DROP INDEX IF EXISTS idx_stock_adjustments_history;
DROP INDEX IF EXISTS idx_firewood_stock_adjustments_history;

ALTER TABLE stock_adjustments
    DROP COLUMN IF EXISTS author_name,
    DROP COLUMN IF EXISTS author_role,
    DROP COLUMN IF EXISTS before_count,
    DROP COLUMN IF EXISTS before_volume;
ALTER TABLE firewood_stock_adjustments
    DROP COLUMN IF EXISTS author_name,
    DROP COLUMN IF EXISTS author_role,
    DROP COLUMN IF EXISTS raw_before_m3,
    DROP COLUMN IF EXISTS split_before_m3,
    DROP COLUMN IF EXISTS round_before_m3,
    DROP COLUMN IF EXISTS reason;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'log_arrivals'::regclass
               AND attname = 'batch_number' AND NOT attisdropped) THEN
        UPDATE stock_adjustments s
        SET item_label = regexp_replace(s.item_label, ' · партия №' || a.batch_number || '$', ' · партия №' || a.id)
        FROM log_items i JOIN log_arrivals a ON a.organization_id = i.organization_id AND a.id = i.arrival_id
        WHERE s.organization_id = i.organization_id AND s.kind = 'log' AND s.item_id = i.id
          AND s.item_label LIKE '% · партия №' || a.batch_number;
    END IF;
END
$$;

-- Индексы и ограничения новых колонок удаляются вместе с колонками.
ALTER TABLE log_arrivals DROP COLUMN IF EXISTS batch_number;
ALTER TABLE sawing_operations DROP COLUMN IF EXISTS batch_number;
ALTER TABLE firewood_arrivals DROP COLUMN IF EXISTS batch_number;
ALTER TABLE firewood_processing DROP COLUMN IF EXISTS batch_number;
ALTER TABLE sales DROP COLUMN IF EXISTS sale_number;
ALTER TABLE log_items DROP COLUMN IF EXISTS position_number;
ALTER TABLE boards DROP COLUMN IF EXISTS position_number;

COMMIT;
