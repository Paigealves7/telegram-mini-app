BEGIN;

CREATE TABLE IF NOT EXISTS board_receipts (
    id BIGSERIAL PRIMARY KEY,
    organization_id BIGINT NOT NULL REFERENCES organizations(id),
    -- Снимки сохраняются и после удаления учётной записи сотрудника.
    user_id BIGINT NOT NULL,
    author TEXT NOT NULL DEFAULT '',
    receipt_date DATE NOT NULL,
    comment TEXT NOT NULL DEFAULT '',
    items JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(items) = 'array'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    cancelled_at TIMESTAMPTZ,
    cancelled_by BIGINT,
    CHECK ((cancelled_at IS NULL) = (cancelled_by IS NULL)),
    UNIQUE (organization_id, id)
);

-- У старых позиций допустимо отсутствие обоих источников.
ALTER TABLE boards
    ADD COLUMN IF NOT EXISTS receipt_id BIGINT
        CHECK (receipt_id IS NULL OR sawing_id IS NULL),
    ADD COLUMN IF NOT EXISTS receipt_used BOOLEAN NOT NULL DEFAULT FALSE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'boards'::regclass
                   AND conname = 'boards_receipt_org_fk') THEN
        ALTER TABLE boards ADD CONSTRAINT boards_receipt_org_fk
            FOREIGN KEY (organization_id, receipt_id) REFERENCES board_receipts(organization_id, id);
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_boards_receipt ON boards(organization_id, receipt_id)
    WHERE receipt_id IS NOT NULL;

-- Даже если после расхода или корректировки остаток восстановили, отменять ввод нельзя.
CREATE OR REPLACE FUNCTION mark_board_receipt_used() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.receipt_id IS DISTINCT FROM OLD.receipt_id THEN
        RAISE EXCEPTION 'Нельзя изменить источник поступления досок';
    END IF;
    IF OLD.receipt_id IS NOT NULL AND NEW IS DISTINCT FROM OLD THEN
        NEW.receipt_used := TRUE;
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER boards_receipt_usage BEFORE UPDATE ON boards
    FOR EACH ROW EXECUTE FUNCTION mark_board_receipt_used();

COMMIT;
