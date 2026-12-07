-- citext gives case-insensitive text columns, such as the sign-in email of
-- users. It is a trusted extension, so the migrate role may create it as the
-- owner of the database, without being a superuser.

-- +goose Up
CREATE EXTENSION IF NOT EXISTS citext;

-- +goose Down
DROP EXTENSION IF EXISTS citext;
