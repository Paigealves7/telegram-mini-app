BEGIN;

ALTER TABLE boards ADD COLUMN IF NOT EXISTS board_type text NOT NULL DEFAULT 'edged'
    CHECK (board_type IN ('edged', 'unedged'));
ALTER TABLE order_boards ADD COLUMN IF NOT EXISTS board_type text NOT NULL DEFAULT 'edged'
    CHECK (board_type IN ('edged', 'unedged'));
ALTER TABLE sale_boards ADD COLUMN IF NOT EXISTS board_type text NOT NULL DEFAULT 'edged'
    CHECK (board_type IN ('edged', 'unedged'));

COMMIT;
