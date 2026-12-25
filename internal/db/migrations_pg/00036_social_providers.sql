-- +goose Up
ALTER TABLE identity_providers DROP CONSTRAINT IF EXISTS identity_providers_kind_check;
ALTER TABLE identity_providers ADD CONSTRAINT identity_providers_kind_check CHECK (kind IN ('github', 'google', 'oidc', 'linuxdo', 'yandex', 'vk', 'facebook'));

-- +goose Down
DELETE FROM identity_providers WHERE kind IN ('yandex', 'vk', 'facebook');
ALTER TABLE identity_providers DROP CONSTRAINT IF EXISTS identity_providers_kind_check;
ALTER TABLE identity_providers ADD CONSTRAINT identity_providers_kind_check CHECK (kind IN ('github', 'google', 'oidc', 'linuxdo'));
