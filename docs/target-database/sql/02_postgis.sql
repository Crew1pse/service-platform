-- Apply AFTER 01_schema.sql. Install PostGIS in the target database first,
-- or run this with an administrator permitted to create extensions.
BEGIN;
CREATE EXTENSION IF NOT EXISTS postgis WITH SCHEMA public;
SET LOCAL search_path=marketplace,public;

ALTER TABLE client_addresses ADD COLUMN location geography(Point,4326)
    GENERATED ALWAYS AS (CASE WHEN latitude IS NULL THEN NULL
        ELSE ST_SetSRID(ST_MakePoint(longitude,latitude),4326)::geography END) STORED;
ALTER TABLE master_locations ADD COLUMN location geography(Point,4326)
    GENERATED ALWAYS AS (ST_SetSRID(ST_MakePoint(longitude,latitude),4326)::geography) STORED;
ALTER TABLE orders ADD COLUMN location geography(Point,4326)
    GENERATED ALWAYS AS (CASE WHEN latitude IS NULL THEN NULL
        ELSE ST_SetSRID(ST_MakePoint(longitude,latitude),4326)::geography END) STORED;

CREATE INDEX client_addresses_location_idx ON client_addresses USING gist(location) WHERE location IS NOT NULL;
CREATE INDEX master_locations_location_idx ON master_locations USING gist(location);
CREATE INDEX orders_location_idx ON orders USING gist(location) WHERE location IS NOT NULL;

CREATE TABLE provider_coverage_zones (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_id bigint NOT NULL,
    region_id bigint NOT NULL,
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
    boundary geography(MultiPolygon,4326) NOT NULL,
    active boolean NOT NULL DEFAULT true,
    FOREIGN KEY (provider_id,region_id) REFERENCES provider_regions(provider_id,region_id),
    CHECK (NOT ST_IsEmpty(boundary::geometry) AND ST_IsValid(boundary::geometry))
);
CREATE INDEX provider_coverage_boundary_idx ON provider_coverage_zones USING gist(boundary) WHERE active;
CREATE INDEX provider_coverage_provider_idx ON provider_coverage_zones(provider_id,region_id) WHERE active;
COMMIT;
