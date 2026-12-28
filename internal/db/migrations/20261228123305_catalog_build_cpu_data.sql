-- +goose Up
-- templates built before the CPU type was stored: only these two entries had one
UPDATE catalog_builds SET cpu = 'x86-64-v3' WHERE catalog_key IN ('rocky-10', 'alma-10') AND vmid IS NOT NULL;

-- +goose Down
UPDATE catalog_builds SET cpu = '';
