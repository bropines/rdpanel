package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// EntryScope limits what a reader sees of an address book: only the entries
// carrying one of the tags in TagIDs (TagNames are their names). A nil
// *EntryScope means every entry. Scopes come from shares of personal books
// limited to a tag (address_book_shares.tag_id).
type EntryScope struct {
	TagIDs   []int64
	TagNames []string
}

// AllowsTags reports whether an entry with the tag names is visible.
func (s *EntryScope) AllowsTags(names []string) bool {
	if s == nil {
		return true
	}
	for _, n := range names {
		if slices.Contains(s.TagNames, n) {
			return true
		}
	}
	return false
}

// FilterTags keeps the tag names inside the scope, so a reader does not learn
// the names of the owner's other tags.
func (s *EntryScope) FilterTags(names []string) []string {
	if s == nil {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if slices.Contains(s.TagNames, n) {
			out = append(out, n)
		}
	}
	return out
}

// AllowsTag reports whether a tag of the book is visible.
func (s *EntryScope) AllowsTag(id int64) bool {
	return s == nil || slices.Contains(s.TagIDs, id)
}

// cond is the SQL condition on the entry aliased e (nil scope: no condition).
func (s *EntryScope) cond() (string, []any) {
	if s == nil {
		return "", nil
	}
	if len(s.TagIDs) == 0 {
		return "1 = 0", nil
	}
	args := make([]any, len(s.TagIDs))
	for i, id := range s.TagIDs {
		args[i] = id
	}
	return `EXISTS (SELECT 1 FROM address_book_entry_tags es WHERE es.entry_id = e.id AND es.tag_id IN (` +
		strings.TrimSuffix(strings.Repeat("?, ", len(args)), ", ") + `))`, args
}

// Scope returns which entries of book userID may read. It is nil (every
// entry) for the owner and for shared books; for a personal book shared with
// the user it is nil when a grant (to the user or the user's group) covers the
// whole book, else the tags the grants cover (none without a grant).
func (r *AddressBooks) Scope(ctx context.Context, book *AddressBook, userID int64) (*EntryScope, error) {
	if !book.IsPersonal || book.OwnerUserID == userID {
		return nil, nil
	}
	rows, err := r.q.QueryContext(ctx, `SELECT s.tag_id, coalesce(t.name, '') FROM address_book_shares s
		LEFT JOIN address_book_tags t ON t.id = s.tag_id
		WHERE s.address_book_id = ? AND (s.grantee_user_id = ?
		   OR s.grantee_group_id = (SELECT user_group_id FROM users WHERE id = ?))`, book.ID, userID, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	sc := &EntryScope{}
	for rows.Next() {
		var (
			id   sql.NullInt64
			name string
		)
		if err := rows.Scan(&id, &name); err != nil {
			return nil, mapErr(err)
		}
		if !id.Valid {
			return nil, nil
		}
		if !slices.Contains(sc.TagIDs, id.Int64) {
			sc.TagIDs, sc.TagNames = append(sc.TagIDs, id.Int64), append(sc.TagNames, name)
		}
	}
	return sc, mapErr(rows.Err())
}

// InScope reports whether entry id of a book is inside scope.
func (r *AddressBooks) InScope(ctx context.Context, scope *EntryScope, entryID int64) (bool, error) {
	if scope == nil {
		return true, nil
	}
	cond, args := scope.cond()
	var n int
	err := r.q.QueryRowContext(ctx, `SELECT count(*) FROM address_book_entries e WHERE e.id = ? AND `+cond,
		append([]any{entryID}, args...)...).Scan(&n)
	return n > 0, mapErr(err)
}
