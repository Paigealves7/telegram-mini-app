BEGIN;

CREATE TABLE IF NOT EXISTS pole_operations (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL REFERENCES organizations(id),
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    log_id bigint,
    log_count integer NOT NULL DEFAULT 0,
    log_volume_m3 numeric(12,3) NOT NULL DEFAULT 0,
    waste_mm bigint NOT NULL DEFAULT 0 CHECK (waste_mm >= 0),
    UNIQUE (organization_id, id),
    FOREIGN KEY (organization_id, log_id) REFERENCES log_items(organization_id, id),
    CHECK ((log_id IS NULL AND log_count = 0 AND log_volume_m3 = 0 AND waste_mm = 0)
        OR (log_id IS NOT NULL AND log_count > 0 AND log_volume_m3 > 0))
);
CREATE INDEX IF NOT EXISTS pole_operations_period ON pole_operations(organization_id, created_at);

CREATE TABLE IF NOT EXISTS poles (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    operation_id bigint NOT NULL,
    species varchar(64) NOT NULL CHECK (btrim(species) <> ''),
    length_mm integer NOT NULL CHECK (length_mm > 0),
    diameter_mm integer NOT NULL DEFAULT 0 CHECK (diameter_mm >= 0),
    initial_count integer NOT NULL CHECK (initial_count > 0),
    count integer NOT NULL CHECK (count >= 0),
    UNIQUE (organization_id, id),
    FOREIGN KEY (organization_id, operation_id) REFERENCES pole_operations(organization_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS poles_source ON poles(organization_id, operation_id);
CREATE INDEX IF NOT EXISTS poles_stock ON poles(organization_id, species, length_mm, diameter_mm, id) WHERE count > 0;

CREATE TABLE IF NOT EXISTS pole_adjustments (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    pole_id bigint NOT NULL,
    old_count integer NOT NULL CHECK (old_count >= 0),
    new_count integer NOT NULL CHECK (new_count >= 0 AND new_count <> old_count),
    reason text NOT NULL CHECK (btrim(reason) <> ''),
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (organization_id, pole_id) REFERENCES poles(organization_id, id)
);
CREATE INDEX IF NOT EXISTS pole_adjustments_lot ON pole_adjustments(organization_id, pole_id);

CREATE TABLE IF NOT EXISTS order_logs (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    order_id bigint NOT NULL,
    log_id bigint NOT NULL,
    position_number bigint NOT NULL,
    batch_number bigint NOT NULL,
    volume_m3 numeric(12,3) NOT NULL CHECK (volume_m3 > 0),
    species varchar(64) NOT NULL CHECK (btrim(species) <> ''),
    length_mm integer NOT NULL CHECK (length_mm > 0),
    diameter_mm integer NOT NULL CHECK (diameter_mm > 0),
    count integer NOT NULL CHECK (count > 0),
    price numeric(12,2) NOT NULL CHECK (price >= 0),
    amount numeric(12,2) NOT NULL CHECK (amount = round(price * volume_m3, 2)),
    FOREIGN KEY (organization_id, log_id) REFERENCES log_items(organization_id, id),
    FOREIGN KEY (organization_id, order_id) REFERENCES orders(organization_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS order_logs_parent ON order_logs(organization_id, order_id);
CREATE INDEX IF NOT EXISTS order_logs_lot ON order_logs(organization_id, log_id);

CREATE TABLE IF NOT EXISTS order_poles (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    order_id bigint NOT NULL,
    packed_count integer NOT NULL DEFAULT 0 CHECK (packed_count BETWEEN 0 AND count),
    species varchar(64) NOT NULL CHECK (btrim(species) <> ''),
    length_mm integer NOT NULL CHECK (length_mm > 0),
    diameter_mm integer NOT NULL CHECK (diameter_mm >= 0),
    count integer NOT NULL CHECK (count > 0),
    price numeric(12,2) NOT NULL CHECK (price >= 0),
    amount numeric(12,2) NOT NULL CHECK (amount = round(price * count, 2)),
    FOREIGN KEY (organization_id, order_id) REFERENCES orders(organization_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS order_poles_parent ON order_poles(organization_id, order_id);

CREATE TABLE IF NOT EXISTS sale_logs (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    sale_id bigint NOT NULL,
    log_id bigint NOT NULL,
    position_number bigint NOT NULL,
    batch_number bigint NOT NULL,
    volume_m3 numeric(12,3) NOT NULL CHECK (volume_m3 > 0),
    species varchar(64) NOT NULL CHECK (btrim(species) <> ''),
    length_mm integer NOT NULL CHECK (length_mm > 0),
    diameter_mm integer NOT NULL CHECK (diameter_mm > 0),
    count integer NOT NULL CHECK (count > 0),
    price numeric(12,2) NOT NULL CHECK (price >= 0),
    amount numeric(12,2) NOT NULL CHECK (amount = round(price * volume_m3, 2)),
    FOREIGN KEY (organization_id, log_id) REFERENCES log_items(organization_id, id),
    FOREIGN KEY (organization_id, sale_id) REFERENCES sales(organization_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sale_logs_parent ON sale_logs(organization_id, sale_id);
CREATE INDEX IF NOT EXISTS sale_logs_lot ON sale_logs(organization_id, log_id);

CREATE TABLE IF NOT EXISTS sale_poles (
    id bigserial PRIMARY KEY,
    organization_id bigint NOT NULL,
    sale_id bigint NOT NULL,
    pole_id bigint NOT NULL,
    species varchar(64) NOT NULL CHECK (btrim(species) <> ''),
    length_mm integer NOT NULL CHECK (length_mm > 0),
    diameter_mm integer NOT NULL CHECK (diameter_mm >= 0),
    count integer NOT NULL CHECK (count > 0),
    price numeric(12,2) NOT NULL CHECK (price >= 0),
    amount numeric(12,2) NOT NULL CHECK (amount = round(price * count, 2)),
    FOREIGN KEY (organization_id, pole_id) REFERENCES poles(organization_id, id),
    FOREIGN KEY (organization_id, sale_id) REFERENCES sales(organization_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sale_poles_parent ON sale_poles(organization_id, sale_id);
CREATE INDEX IF NOT EXISTS sale_poles_lot ON sale_poles(organization_id, pole_id);

COMMIT;
