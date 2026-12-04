-- Sharing personal address books (docs/api.md#sharing-a-personal-address-book):
--  * address_book_shares.tag_id: the share covers only the entries carrying
--    this tag of the book (NULL = the whole book). Used for personal books,
--    which are shared read-only; deleting the tag deletes the share, so it
--    never widens to the whole book.

-- +goose Up
ALTER TABLE address_book_shares ADD COLUMN tag_id INTEGER NULL REFERENCES address_book_tags (id) ON DELETE CASCADE;
CREATE INDEX ix_ab_shares_tag_id ON address_book_shares (tag_id) WHERE tag_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS ix_ab_shares_tag_id;
ALTER TABLE address_book_shares DROP COLUMN tag_id;
