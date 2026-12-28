// Package models defines the row structs matching the database schema
// exactly (REWRITE_SPEC.md "Database schema").
package models

// LegacyOwnerUsername and LegacyOwnerPasswordHash identify the
// migration-only data owner created while backfilling month.user_id.
const (
	LegacyOwnerUsername     = "_legacy_data_owner"
	LegacyOwnerPasswordHash = "!"
)

// IsLegacyOwner reports whether credentials identify the migration-only owner
// (port of schema_migrations.is_legacy_owner).
func IsLegacyOwner(username, passwordHash string) bool {
	return username == LegacyOwnerUsername && passwordHash == LegacyOwnerPasswordHash
}

// User mirrors table "user".
type User struct {
	ID           int64
	Username     string
	PasswordHash string
}

// Month mirrors table month.
type Month struct {
	ID        int64
	UserID    int64
	Name      string
	Archived  NullBool
	CreatedAt NullTime
}

// Account mirrors table account.
type Account struct {
	ID        int64
	MonthID   int64
	Name      string
	PosX      NullInt64
	PosY      NullInt64
	Width     NullInt64
	Height    NullInt64
	CreatedAt NullTime
}

// Income mirrors table income. Amount is kept as a plain string with at most
// two decimals ("12.34") to avoid float rounding issues.
type Income struct {
	ID          int64
	AccountID   int64
	Name        string
	Amount      string
	Contributor NullString
	CreatedAt   NullTime
}

// Bill mirrors table bill.
type Bill struct {
	ID                int64
	AccountID         int64
	LinkedIncomeID    NullInt64
	TransferAccountID NullInt64
	Name              string
	Amount            string
	DueDate           NullString // "YYYY-MM-DD"
	Category          NullString
	IsPaid            NullBool
	Owner             NullString
	CreatedAt         NullTime
}

// RegistrationGate mirrors table registration_gate.
type RegistrationGate struct {
	ID        int64
	ClaimedAt NullTime
}

// OidcIdentity mirrors table oidc_identity.
type OidcIdentity struct {
	ID          int64
	UserID      int64
	Issuer      string
	Subject     string
	Email       NullString
	CreatedAt   NullTime
	LastLoginAt NullTime
}
