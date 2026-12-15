BEGIN;

-- Сохраняем состав на момент выпуска независимо от дальнейших правок склада.
ALTER TABLE sawing_operations
    ADD COLUMN IF NOT EXISTS produced_boards JSONB CHECK (jsonb_typeof(produced_boards) = 'array');

-- До появления снимков количество и объём восстанавливаются по движениям.
-- Для размеров, породы и сорта старых позиций доступно только последнее значение.
WITH sold AS (
    SELECT organization_id, board_id, SUM(count) AS pieces, SUM(volume_m3) AS volume
    FROM sale_boards
    GROUP BY organization_id, board_id
), adjusted AS (
    SELECT organization_id, item_id, SUM(delta_count) AS pieces, SUM(delta_volume) AS volume
    FROM stock_adjustments
    WHERE kind = 'board'
    GROUP BY organization_id, item_id
), snapshots AS (
    SELECT so.organization_id, so.id,
           COALESCE(jsonb_agg(jsonb_build_object(
               'id', b.id, 'position_number', b.position_number,
               'height_mm', b.height_mm, 'width_mm', b.width_mm, 'length_mm', b.length_mm,
               'species', b.species, 'grade', b.grade, 'price_per_m3', b.price_per_m3,
               'count', b.count + COALESCE(s.pieces, 0) - COALESCE(a.pieces, 0),
               'volume_m3', b.volume_m3 + COALESCE(s.volume, 0) - COALESCE(a.volume, 0)
           ) ORDER BY b.id) FILTER (WHERE b.id IS NOT NULL), '[]'::jsonb) AS items
    FROM sawing_operations so
    LEFT JOIN boards b ON b.organization_id = so.organization_id AND b.sawing_id = so.id
    LEFT JOIN sold s ON s.organization_id = b.organization_id AND s.board_id = b.id
    LEFT JOIN adjusted a ON a.organization_id = b.organization_id AND a.item_id = b.id
    WHERE so.produced_boards IS NULL
    GROUP BY so.organization_id, so.id
)
UPDATE sawing_operations so SET produced_boards = snapshots.items
FROM snapshots
WHERE snapshots.organization_id = so.organization_id AND snapshots.id = so.id
  AND so.produced_boards IS NULL;

ALTER TABLE sawing_operations
    ALTER COLUMN produced_boards SET DEFAULT '[]'::jsonb,
    ALTER COLUMN produced_boards SET NOT NULL;

COMMIT;
