BEGIN;

-- Пишущие транзакции берут блокировку организации до изменения её операций.
LOCK TABLE organizations IN EXCLUSIVE MODE;

-- Сохраняем глобальные id для связей. Только при добавлении колонки выдаём
-- номера существующим записям. Повторный запуск оставляет пропуски в истории.
DO $$
DECLARE
    tbl text;
    col text;
BEGIN
    FOR tbl, col IN VALUES
        ('log_arrivals', 'batch_number'),
        ('sawing_operations', 'batch_number'),
        ('firewood_arrivals', 'batch_number'),
        ('firewood_processing', 'batch_number'),
        ('sales', 'sale_number'),
        ('log_items', 'position_number'),
        ('boards', 'position_number')
    LOOP
        IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = tbl::regclass
                   AND attname = col AND NOT attisdropped) THEN
            CONTINUE;
        END IF;
        EXECUTE format('ALTER TABLE %1$I ADD COLUMN %2$I BIGINT CHECK (%2$I > 0)', tbl, col);
        EXECUTE format('
            WITH numbered AS (
                SELECT organization_id, id, row_number() OVER (PARTITION BY organization_id ORDER BY id) AS num
                FROM %1$I
            )
            UPDATE %1$I t SET %2$I = n.num FROM numbered n
            WHERE t.organization_id = n.organization_id AND t.id = n.id', tbl, col);
        EXECUTE format('ALTER TABLE %1$I ALTER COLUMN %2$I SET NOT NULL,
                        ADD UNIQUE (organization_id, %2$I)', tbl, col);

        IF tbl = 'log_arrivals' THEN
            UPDATE stock_adjustments s
            SET item_label = regexp_replace(s.item_label, ' · партия №' || a.id || '$', ' · партия №' || a.batch_number)
            FROM log_items i JOIN log_arrivals a ON a.organization_id = i.organization_id AND a.id = i.arrival_id
            WHERE s.organization_id = i.organization_id AND s.kind = 'log' AND s.item_id = i.id
              AND s.item_label LIKE '% · партия №' || a.id;
        END IF;
    END LOOP;
END
$$;

UPDATE organizations o
SET last_order_number = COALESCE((SELECT MAX(order_number) FROM orders WHERE organization_id = o.id), 0);

-- Остатки до старых корректировок достоверно восстановить нельзя.
ALTER TABLE stock_adjustments
    ADD COLUMN IF NOT EXISTS before_count INT,
    ADD COLUMN IF NOT EXISTS before_volume NUMERIC(12,3);
ALTER TABLE firewood_stock_adjustments
    ADD COLUMN IF NOT EXISTS raw_before_m3 NUMERIC(16,7),
    ADD COLUMN IF NOT EXISTS split_before_m3 NUMERIC(12,3),
    ADD COLUMN IF NOT EXISTS round_before_m3 NUMERIC(12,3),
    ADD COLUMN IF NOT EXISTS reason TEXT NOT NULL DEFAULT '';

-- Снимок имени и роли сохраняется при удалении сотрудника и смене его прав.
-- Для прежних операций используем только членство в той же организации.
DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['stock_adjustments', 'firewood_stock_adjustments'] LOOP
        IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = tbl::regclass
                   AND attname = 'author_name' AND NOT attisdropped) THEN
            CONTINUE;
        END IF;
        EXECUTE format($sql$
            ALTER TABLE %I
            ADD COLUMN author_name TEXT NOT NULL DEFAULT '',
            ADD COLUMN author_role TEXT NOT NULL DEFAULT ''
        $sql$, tbl);
        EXECUTE format($sql$
            UPDATE %I a
            SET author_name = COALESCE(NULLIF(trim(u.display_name), ''), '@' || NULLIF(btrim(u.tg_username, '@ '), ''), u.username),
                author_role = m.role::text
            FROM organization_members m JOIN users u ON u.id = m.user_id
            WHERE m.organization_id = a.organization_id AND m.user_id = a.created_by
        $sql$, tbl);
    END LOOP;
END
$$;

CREATE INDEX IF NOT EXISTS idx_stock_adjustments_history
    ON stock_adjustments(organization_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_firewood_stock_adjustments_history
    ON firewood_stock_adjustments(organization_id, created_at DESC, id DESC);

-- Проверяем только INSERT, чтобы сохранить ON DELETE SET NULL для users.
-- Права супер-администратора проверяет приложение по конфигурации сервера.
CREATE OR REPLACE FUNCTION check_stock_adjustment() RETURNS trigger AS $$
BEGIN
    IF NEW.created_by IS NULL OR trim(NEW.author_name) = '' OR trim(NEW.author_role) = '' THEN
        RAISE EXCEPTION 'Не указан автор корректировки';
    END IF;
    IF NEW.author_role <> 'super_admin' AND NOT EXISTS (
        SELECT 1 FROM organization_members
        WHERE organization_id = NEW.organization_id AND user_id = NEW.created_by AND role::text = NEW.author_role
    ) THEN
        RAISE EXCEPTION 'Автор корректировки не имеет указанной роли в организации';
    END IF;
    IF TG_TABLE_NAME = 'stock_adjustments' THEN
        IF trim(NEW.item_label) = '' OR (NEW.reason = 'other' AND trim(NEW.note) = '') THEN
            RAISE EXCEPTION 'Не указана позиция или причина корректировки';
        END IF;
        IF NEW.before_count IS NULL OR NEW.before_volume IS NULL THEN
            RAISE EXCEPTION 'Не указан остаток позиции до корректировки';
        END IF;
    ELSE
        IF NEW.raw_before_m3 IS NULL OR NEW.split_before_m3 IS NULL OR NEW.round_before_m3 IS NULL THEN
            RAISE EXCEPTION 'Не указаны остатки дров до корректировки';
        END IF;
        IF trim(NEW.reason) = '' THEN
            RAISE EXCEPTION 'Не указана причина корректировки дров';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER trg_stock_adjustment BEFORE INSERT ON stock_adjustments
    FOR EACH ROW EXECUTE FUNCTION check_stock_adjustment();
CREATE OR REPLACE TRIGGER trg_firewood_stock_adjustment BEFORE INSERT ON firewood_stock_adjustments
    FOR EACH ROW EXECUTE FUNCTION check_stock_adjustment();

COMMIT;
