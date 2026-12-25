-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;
CREATE TABLE identity_providers_new (
    id                     INTEGER PRIMARY KEY AUTOINCREMENT,
    slug                   TEXT    NOT NULL CHECK (length(slug) BETWEEN 1 AND 64),
    kind                   TEXT    NOT NULL CHECK (kind IN ('github', 'google', 'oidc', 'linuxdo', 'yandex', 'vk', 'facebook')),
    display_name           TEXT    NOT NULL DEFAULT '',
    client_id              TEXT    NOT NULL DEFAULT '',
    client_secret_enc      BLOB    NULL,
    issuer                 TEXT    NULL,
    scopes                 TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(scopes) AND json_type(scopes) = 'array'),
    pkce_enabled           INTEGER NOT NULL DEFAULT 1 CHECK (pkce_enabled IN (0, 1)),
    pkce_method            TEXT    NOT NULL DEFAULT 'S256' CHECK (pkce_method IN ('S256', 'plain')),
    auto_register          INTEGER NOT NULL DEFAULT 0 CHECK (auto_register IN (0, 1)),
    link_by_verified_email INTEGER NOT NULL DEFAULT 0 CHECK (link_by_verified_email IN (0, 1)),
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    sort_order             INTEGER NOT NULL DEFAULT 0,
    created_at             INTEGER NOT NULL,
    updated_at             INTEGER NOT NULL
);
INSERT INTO identity_providers_new SELECT * FROM identity_providers;
DROP TABLE identity_providers;
ALTER TABLE identity_providers_new RENAME TO identity_providers;
CREATE UNIQUE INDEX ux_identity_providers_slug ON identity_providers (slug);
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
DELETE FROM identity_providers WHERE kind IN ('yandex', 'vk', 'facebook');
CREATE TABLE identity_providers_old (
    id                     INTEGER PRIMARY KEY AUTOINCREMENT,
    slug                   TEXT    NOT NULL CHECK (length(slug) BETWEEN 1 AND 64),
    kind                   TEXT    NOT NULL CHECK (kind IN ('github', 'google', 'oidc', 'linuxdo')),
    display_name           TEXT    NOT NULL DEFAULT '',
    client_id              TEXT    NOT NULL DEFAULT '',
    client_secret_enc      BLOB    NULL,
    issuer                 TEXT    NULL,
    scopes                 TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(scopes) AND json_type(scopes) = 'array'),
    pkce_enabled           INTEGER NOT NULL DEFAULT 1 CHECK (pkce_enabled IN (0, 1)),
    pkce_method            TEXT    NOT NULL DEFAULT 'S256' CHECK (pkce_method IN ('S256', 'plain')),
    auto_register          INTEGER NOT NULL DEFAULT 0 CHECK (auto_register IN (0, 1)),
    link_by_verified_email INTEGER NOT NULL DEFAULT 0 CHECK (link_by_verified_email IN (0, 1)),
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    sort_order             INTEGER NOT NULL DEFAULT 0,
    created_at             INTEGER NOT NULL,
    updated_at             INTEGER NOT NULL
);
INSERT INTO identity_providers_old SELECT * FROM identity_providers;
DROP TABLE identity_providers;
ALTER TABLE identity_providers_old RENAME TO identity_providers;
CREATE UNIQUE INDEX ux_identity_providers_slug ON identity_providers (slug);
PRAGMA foreign_keys = ON;
