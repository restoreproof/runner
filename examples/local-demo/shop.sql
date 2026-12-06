-- Sample backup for the RestoreProof local demo.
-- A small plain-format dump with made-up data. Nothing in it is real.

CREATE TABLE customers (
    id         integer PRIMARY KEY,
    email      text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE orders (
    id          integer PRIMARY KEY,
    customer_id integer NOT NULL REFERENCES customers (id),
    total_cents integer NOT NULL CHECK (total_cents >= 0),
    created_at  timestamptz NOT NULL DEFAULT now()
);

INSERT INTO customers (id, email)
SELECT n, 'customer' || n || '@example.com'
FROM generate_series(1, 200) AS n;

INSERT INTO orders (id, customer_id, total_cents)
SELECT n, 1 + (n % 200), 500 + (n * 37) % 20000
FROM generate_series(1, 1000) AS n;
