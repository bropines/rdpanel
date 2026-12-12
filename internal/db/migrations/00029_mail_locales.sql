-- +goose Up
ALTER TABLE users RENAME COLUMN locale TO old_locale;
ALTER TABLE users ADD COLUMN locale TEXT CHECK (locale IS NULL OR locale IN ('en', 'ru', 'de', 'zh'));
UPDATE users SET locale = old_locale WHERE old_locale IS NOT NULL;
ALTER TABLE users DROP COLUMN old_locale;

-- +goose Down
ALTER TABLE users RENAME COLUMN locale TO old_locale;
ALTER TABLE users ADD COLUMN locale TEXT CHECK (locale IS NULL OR locale IN ('en', 'ru'));
UPDATE users SET locale = old_locale WHERE old_locale IN ('en', 'ru');
ALTER TABLE users DROP COLUMN old_locale;
