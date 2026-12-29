-- +goose Up
-- servers from before the column was added have all been started
UPDATE servers SET password_booted = true;

-- +goose Down
