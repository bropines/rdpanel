-- +goose Up
ALTER TABLE users ADD COLUMN steam_id TEXT;
ALTER TABLE users ADD COLUMN steam_name TEXT;
CREATE UNIQUE INDEX ux_users_steam_id ON users (steam_id) WHERE steam_id IS NOT NULL AND steam_id <> '';

-- +goose Down
DROP INDEX IF EXISTS ux_users_steam_id;
ALTER TABLE users DROP COLUMN steam_name;
ALTER TABLE users DROP COLUMN steam_id;
