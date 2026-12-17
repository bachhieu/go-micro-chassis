-- Sample orders for local development: make dev-seed. It does nothing when
-- the table already has orders.
INSERT INTO orders (item, quantity)
SELECT item, quantity
FROM (VALUES ('cake', 2), ('coffee', 1), ('tea', 4)) AS sample (item, quantity)
WHERE NOT EXISTS (SELECT 1 FROM orders);
