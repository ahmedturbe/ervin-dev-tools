CREATE TABLE customers (id serial PRIMARY KEY, name text NOT NULL, email text, created_at timestamptz NOT NULL DEFAULT now());
INSERT INTO customers (name, email)
  SELECT 'Customer ' || g, CASE WHEN g % 10 = 0 THEN NULL ELSE 'c' || g || '@example.com' END FROM generate_series(1, 233) g;
CREATE TABLE orders (id serial PRIMARY KEY, customer_id int NOT NULL REFERENCES customers (id), total numeric(10, 2) NOT NULL, note text);
INSERT INTO orders (customer_id, total) SELECT 1 + g % 233, (g * 7 % 500) + 0.99 FROM generate_series(1, 500) g;
CREATE VIEW big_orders AS SELECT * FROM orders WHERE total > 400;
-- No primary key: its rows can be read, not edited.
CREATE TABLE leads (email text, source text);
INSERT INTO leads VALUES ('a@example.com', 'web'), ('b@example.com', NULL);
