package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/bropines/rdpanel/internal/db"
)

// Role is a user's panel role.
type Role string

// Roles.
const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

// UserStatus is whether a user may log in.
type UserStatus string

// User statuses.
const (
	UserActive   UserStatus = "active"
	UserDisabled UserStatus = "disabled"
)

// User is a row of the users table.
type User struct {
	ID          int64
	Username    string
	Email       string // "" = NULL
	DisplayName string
	AvatarURL   string
	Note        string
	// PasswordHash/PasswordAlgo are both empty when the user has no local password.
	PasswordHash string
	PasswordAlgo string
	Role         Role
	Status       UserStatus
	UserGroupID  *int64
	TOTPRequired bool
	// EmailVerifiedAt is set while the current Email is verified.
	EmailVerifiedAt *time.Time
	// Email2FAEnabled: e-mail code as the second factor (opt-in, verified address only).
	Email2FAEnabled bool
	// Locale of e-mails ("" = panel default).
	Locale string
	IsLDAP bool
	// IsService marks a service account (an agent): no password, no
	// interactive sign-in, never an admin. Set at creation only.
	IsService bool
	// AccessWindows (service accounts only): connections need an open
	// access window (docs/acl-policy.md#access-windows).
	AccessWindows      bool
	LDAPDN             string
	TelegramID         string
	TelegramUsername   string
	TelegramMFAEnabled bool
	SteamID            string
	SteamName          string
	PasswordChangedAt  *time.Time
	LastLoginAt        *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,128}$`)

// ValidUsername reports whether name is acceptable as a new username: 1-128
// characters, letters, digits, '.', '_', '@' or '-'. Accounts created by the
// panel (admin API, LDAP) are held to it.
func ValidUsername(name string) bool { return usernameRe.MatchString(name) }

// IsAdmin reports whether the user has the admin role.
func (u *User) IsAdmin() bool { return u.Role == RoleAdmin }

// IsActive reports whether the user may log in.
func (u *User) IsActive() bool { return u.Status == UserActive }

// CanSignIn reports whether the user may sign in interactively (password,
// passkey, SSO, e-mail link, RustDesk client login). Service accounts never
// can: they act only through API tokens issued for them.
func (u *User) CanSignIn() bool { return u.IsActive() && !u.IsService }

// HasPassword reports whether a local password is set.
func (u *User) HasPassword() bool { return u.PasswordHash != "" }

// Users is the users repository.
type Users struct {
	q   db.Querier
	now func() time.Time
}

const userColumns = `id, username, email, display_name, avatar_url, note, password_hash, password_algo,
	role, status, user_group_id, totp_required, password_changed_at, last_login_at, created_at, updated_at,
	email_verified_at, email_2fa_enabled, locale, is_ldap, coalesce(ldap_dn, ''), is_service, access_windows,
	coalesce(telegram_id, ''), coalesce(telegram_username, ''), telegram_mfa_enabled,
	coalesce(steam_id, ''), coalesce(steam_name, '')`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var (
		u                         User
		email, hash, algo, locale sql.NullString
		groupID, pwAt, lastAt     sql.NullInt64
		verifiedAt                sql.NullInt64
		totp, email2FA, isLDAP    int
		isService, accessWindows  int
		ldapDN                    string
		tgID, tgUsername          string
		tgMFA                     int
		steamID, steamName        string
		createdAt, updatedAt      int64
	)
	err := row.Scan(&u.ID, &u.Username, &email, &u.DisplayName, &u.AvatarURL, &u.Note, &hash, &algo,
		&u.Role, &u.Status, &groupID, &totp, &pwAt, &lastAt, &createdAt, &updatedAt,
		&verifiedAt, &email2FA, &locale, &isLDAP, &ldapDN, &isService, &accessWindows,
		&tgID, &tgUsername, &tgMFA, &steamID, &steamName)
	if err != nil {
		return nil, mapErr(err)
	}
	u.Email, u.PasswordHash, u.PasswordAlgo = email.String, hash.String, algo.String
	u.EmailVerifiedAt, u.Email2FAEnabled, u.Locale = ptrMs(verifiedAt), email2FA == 1, locale.String
	u.IsLDAP = isLDAP == 1
	u.IsService = isService == 1
	u.AccessWindows = accessWindows == 1
	u.LDAPDN = ldapDN
	u.TelegramID = tgID
	u.TelegramUsername = tgUsername
	u.TelegramMFAEnabled = tgMFA == 1
	u.SteamID = steamID
	u.SteamName = steamName
	u.UserGroupID = ptrID(groupID)
	u.TOTPRequired = totp == 1
	u.PasswordChangedAt, u.LastLoginAt = ptrMs(pwAt), ptrMs(lastAt)
	u.CreatedAt, u.UpdatedAt = fromMs(createdAt), fromMs(updatedAt)
	return &u, nil
}

// Create inserts u. When u.ID is non-zero it is used as-is (legacy import);
// otherwise an id is assigned. ID, CreatedAt and UpdatedAt are set on u.
func (r *Users) Create(ctx context.Context, u *User) error {
	now := r.now()
	if u.Role == "" {
		u.Role = RoleUser
	}
	if u.Status == "" {
		u.Status = UserActive
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	if u.IsService && (u.Role == RoleAdmin || u.PasswordHash != "" || u.IsLDAP) {
		return ErrServiceAccount
	}
	return insertWithID(ctx, r.q, "users", `username, email, display_name, avatar_url, note,
		password_hash, password_algo, role, status, user_group_id, totp_required, password_changed_at,
		last_login_at, created_at, updated_at, email_verified_at, email_2fa_enabled, locale, is_ldap, ldap_dn, is_service`, &u.ID,
		strings.TrimSpace(u.Username), nullStr(u.Email), u.DisplayName, u.AvatarURL, u.Note,
		nullStr(u.PasswordHash), nullStr(u.PasswordAlgo), u.Role, u.Status, nullID(u.UserGroupID),
		boolInt(u.TOTPRequired), nullMs(u.PasswordChangedAt), nullMs(u.LastLoginAt),
		toMs(u.CreatedAt), toMs(u.UpdatedAt), nullMs(u.EmailVerifiedAt),
		boolInt(u.Email2FAEnabled && u.EmailVerifiedAt != nil), nullStr(u.Locale),
		boolInt(u.IsLDAP), nullStr(u.LDAPDN), boolInt(u.IsService))
}

// GetByID returns the user with id.
func (r *Users) GetByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
}

// GetByUsername returns the user with username (case-insensitive).
func (r *Users) GetByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`,
		strings.TrimSpace(username)))
}

// GetByLDAPDN returns the user with ldap_dn (exact match).
func (r *Users) GetByLDAPDN(ctx context.Context, dn string) (*User, error) {
	if dn == "" {
		return nil, ErrNotFound
	}
	return scanUser(r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE ldap_dn = ?`, dn))
}

// GetByTelegramID returns the user with telegram_id (exact match).
func (r *Users) GetByTelegramID(ctx context.Context, telegramID string) (*User, error) {
	if telegramID == "" {
		return nil, ErrNotFound
	}
	return scanUser(r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE telegram_id = ?`, telegramID))
}

// SetTelegram sets or clears (when telegramID is "") the user's Telegram link.
// Clearing the link also disables Telegram 2FA.
func (r *Users) SetTelegram(ctx context.Context, userID int64, telegramID, telegramUsername string) error {
	if telegramID == "" {
		return expectOne(r.q.ExecContext(ctx, `UPDATE users SET telegram_id = NULL, telegram_username = NULL, telegram_mfa_enabled = 0, updated_at = ? WHERE id = ?`,
			toMs(r.now()), userID))
	}
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET telegram_id = ?, telegram_username = ?, updated_at = ? WHERE id = ?`,
		nullStr(telegramID), nullStr(telegramUsername), toMs(r.now()), userID))
}

// GetBySteamID returns the user with steam_id (exact match).
func (r *Users) GetBySteamID(ctx context.Context, steamID string) (*User, error) {
	if steamID == "" {
		return nil, ErrNotFound
	}
	return scanUser(r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE steam_id = ?`, steamID))
}

// SetSteam sets or clears (when steamID is "") the user's Steam link.
func (r *Users) SetSteam(ctx context.Context, userID int64, steamID, steamName string) error {
	if steamID == "" {
		return expectOne(r.q.ExecContext(ctx, `UPDATE users SET steam_id = NULL, steam_name = NULL, updated_at = ? WHERE id = ?`,
			toMs(r.now()), userID))
	}
	return mapErr(expectOne(r.q.ExecContext(ctx, `UPDATE users SET steam_id = ?, steam_name = ?, updated_at = ? WHERE id = ?`,
		nullStr(steamID), nullStr(steamName), toMs(r.now()), userID)))
}

// SetTelegramMFA enables or disables Telegram as a second factor for userID.
func (r *Users) SetTelegramMFA(ctx context.Context, userID int64, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET telegram_mfa_enabled = ?, updated_at = ? WHERE id = ?`,
		v, toMs(r.now()), userID))
}

// ListUsersParams filters and pages List.
type ListUsersParams struct {
	// Query matches username, email or display name (substring, case-insensitive).
	Query       string
	Role        Role
	Status      UserStatus
	UserGroupID *int64
	Limit       int
	Offset      int
}

// List returns a page of users ordered by id and the total match count.
func (r *Users) List(ctx context.Context, p ListUsersParams) ([]*User, int, error) {
	var (
		where []string
		args  []any
	)
	if q := strings.TrimSpace(p.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, `(username LIKE ? ESCAPE '\' OR email LIKE ? ESCAPE '\' OR display_name LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	if p.Role != "" {
		where = append(where, "role = ?")
		args = append(args, p.Role)
	}
	if p.Status != "" {
		where = append(where, "status = ?")
		args = append(args, p.Status)
	}
	if p.UserGroupID != nil {
		where = append(where, "user_group_id = ?")
		args = append(args, *p.UserGroupID)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := r.q.QueryRowContext(ctx, `SELECT count(*) FROM users`+cond, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	limit := clampLimit(p.Limit, 50, 1000)
	rows, err := r.q.QueryContext(ctx, `SELECT `+userColumns+` FROM users`+cond+` ORDER BY id LIMIT ? OFFSET ?`,
		append(args, limit, max(p.Offset, 0))...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, mapErr(rows.Err())
}

// Update writes the mutable profile/role fields of u (not the password, not
// the e-mail verification state). Changing the address (case-insensitively)
// clears email_verified_at and turns e-mail 2FA off: re-read the user to see
// the effect.
func (r *Users) Update(ctx context.Context, u *User) error {
	u.UpdatedAt = r.now()
	return r.serviceGuard(ctx, u.ID, expectOne(r.q.ExecContext(ctx, `UPDATE users SET username = ?, email = ?, display_name = ?,
		avatar_url = ?, note = ?, role = ?, status = ?, user_group_id = ?, totp_required = ?, locale = ?,
		is_ldap = ?, ldap_dn = ?,
		email_verified_at = CASE WHEN coalesce(email, '') = coalesce(?, '') COLLATE NOCASE THEN email_verified_at END,
		email_2fa_enabled = CASE WHEN coalesce(email, '') = coalesce(?, '') COLLATE NOCASE THEN email_2fa_enabled ELSE 0 END,
		updated_at = ? WHERE id = ? AND (is_service = 0 OR (? <> 'admin' AND ? = 0))`,
		strings.TrimSpace(u.Username), nullStr(u.Email), u.DisplayName, u.AvatarURL, u.Note, u.Role, u.Status,
		nullID(u.UserGroupID), boolInt(u.TOTPRequired), nullStr(u.Locale),
		boolInt(u.IsLDAP), nullStr(u.LDAPDN),
		nullStr(u.Email), nullStr(u.Email),
		toMs(u.UpdatedAt), u.ID, u.Role, boolInt(u.IsLDAP))))
}

// SetAccessWindows turns access-window mode on or off for the service
// account id. ErrServiceAccount: id is not a service account; ErrNotFound:
// no such user.
func (r *Users) SetAccessWindows(ctx context.Context, id int64, on bool) error {
	err := expectOne(r.q.ExecContext(ctx, `UPDATE users SET access_windows = ?, updated_at = ? WHERE id = ? AND is_service = 1`,
		boolInt(on), toMs(r.now()), id))
	if errors.Is(err, ErrNotFound) {
		if _, gerr := r.GetByID(ctx, id); gerr == nil {
			return ErrServiceAccount
		}
	}
	return err
}

// UpdateProfile writes only the fields a user edits on their own profile
// (display name, e-mail, locale), with the e-mail rules of Update. Writing the
// whole row from the session's snapshot would put back a role, status or
// totp_required an admin changed while the request was in flight.
func (r *Users) UpdateProfile(ctx context.Context, id int64, displayName, email, locale string) error {
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET email = ?, display_name = ?, locale = ?,
		email_verified_at = CASE WHEN coalesce(email, '') = coalesce(?, '') COLLATE NOCASE THEN email_verified_at END,
		email_2fa_enabled = CASE WHEN coalesce(email, '') = coalesce(?, '') COLLATE NOCASE THEN email_2fa_enabled ELSE 0 END,
		updated_at = ? WHERE id = ?`,
		nullStr(email), displayName, nullStr(locale), nullStr(email), nullStr(email), toMs(r.now()), id))
}

// SetEmailVerified marks the user's address verified (at != nil) or not.
// Verification applies only while the stored address equals email
// (case-insensitive); otherwise ErrNotFound. Clearing it also turns e-mail
// 2FA off.
func (r *Users) SetEmailVerified(ctx context.Context, id int64, email string, at *time.Time) error {
	if at == nil {
		return expectOne(r.q.ExecContext(ctx, `UPDATE users SET email_verified_at = NULL, email_2fa_enabled = 0,
			updated_at = ? WHERE id = ?`, toMs(r.now()), id))
	}
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET email_verified_at = ?, updated_at = ?
		WHERE id = ? AND email IS NOT NULL AND email = ?`, toMs(*at), toMs(r.now()), id, strings.TrimSpace(email)))
}

// SetEmail2FA turns the e-mail second factor on or off. Enabling requires a
// verified address (ErrNotFound otherwise).
func (r *Users) SetEmail2FA(ctx context.Context, id int64, enabled bool) error {
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET email_2fa_enabled = ?, updated_at = ?
		WHERE id = ? AND (? = 0 OR (email IS NOT NULL AND email_verified_at IS NOT NULL))`,
		boolInt(enabled), toMs(r.now()), id, boolInt(enabled)))
}

// EmailVerified reports whether the user has an address and it is verified.
func (u *User) EmailVerified() bool { return u.Email != "" && u.EmailVerifiedAt != nil }

// SetPassword stores a new password hash (empty hash clears the password).
func (r *Users) SetPassword(ctx context.Context, id int64, hash, algo string) error {
	now := r.now()
	changed := sql.NullInt64{Int64: toMs(now), Valid: hash != ""}
	return r.serviceGuard(ctx, id, expectOne(r.q.ExecContext(ctx, `UPDATE users SET password_hash = ?, password_algo = ?,
		password_changed_at = ?, updated_at = ? WHERE id = ? AND (is_service = 0 OR ? = '')`,
		nullStr(hash), nullStr(algo), changed, toMs(now), id, hash)))
}

// serviceGuard turns the ErrNotFound of an update that the is_service
// condition refused into ErrServiceAccount.
func (r *Users) serviceGuard(ctx context.Context, id int64, err error) error {
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	var svc int
	if r.q.QueryRowContext(ctx, `SELECT is_service FROM users WHERE id = ?`, id).Scan(&svc) == nil && svc == 1 {
		return ErrServiceAccount
	}
	return err
}

// RehashPassword replaces the stored hash after a successful login with an
// outdated algorithm; password_changed_at is left untouched.
func (r *Users) RehashPassword(ctx context.Context, id int64, hash, algo string) error {
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET password_hash = ?, password_algo = ? WHERE id = ? AND is_service = 0`,
		hash, algo, id))
}

// TouchLastLogin records a successful login.
func (r *Users) TouchLastLogin(ctx context.Context, id int64) error {
	return expectOne(r.q.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, toMs(r.now()), id))
}

// Delete removes a user (tokens, identities, books cascade).
func (r *Users) Delete(ctx context.Context, id int64) error {
	return expectOne(r.q.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id))
}

// Count returns the number of users.
func (r *Users) Count(ctx context.Context) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, mapErr(err)
}

// CountActiveAdmins returns the number of enabled admins (last-admin protection).
func (r *Users) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active'`).Scan(&n)
	return n, mapErr(err)
}
