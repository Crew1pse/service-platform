CREATE EXTENSION IF NOT EXISTS postgis;
CREATE TABLE IF NOT EXISTS orders (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 title text NOT NULL CHECK(length(trim(title)) BETWEEN 1 AND 200),
 address text NOT NULL CHECK(length(trim(address)) BETWEEN 1 AND 500),
 status text NOT NULL DEFAULT 'created' CHECK(status IN ('created','accepted','in_progress','completed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS executors (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text NOT NULL,
 location geography(Point,4326)
);
CREATE INDEX IF NOT EXISTS executors_location_idx ON executors USING gist(location);
