CREATE TABLE orders (
    id         BIGSERIAL PRIMARY KEY,
    item       TEXT NOT NULL,
    quantity   INT NOT NULL CHECK (quantity >= 1),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
