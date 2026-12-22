package postgres

import (
	"context"
	"regexp"
	"sync"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// Bank account numbers are stored in the *account_number_encrypted columns in
// pgp_sym_encrypt format. They used to be encrypted and decrypted in SQL with
// the pgcrypto extension, which is not installed on every database: production
// failed with "function pgp_sym_decrypt(bytea, text) does not exist", which took
// down every read of customer details (profile, mobile/email/address change,
// OTP, ...). They are now handled in Go by pgpsym.go, which is wire-compatible
// with pgcrypto in both directions, so no database extension is needed and
// existing ciphertexts stay readable.
//
// The passphrase is unchanged: the app.encryption_key setting when it is set on
// the database/role, otherwise the built-in default.

const defaultAccountNumberKey = "pli-agent-bank-account-key"

var (
	accountKeyMu sync.Mutex
	accountKey   string // cached only after a successful lookup

	// Legacy rows hold the bare digits instead of ciphertext.
	plainAccountNumber = regexp.MustCompile(`^[0-9]{6,20}$`)
)

func accountNumberKey(ctx context.Context, db *dblib.DB) []byte {
	accountKeyMu.Lock()
	defer accountKeyMu.Unlock()

	if accountKey != "" {
		return []byte(accountKey)
	}
	var k string
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(current_setting('app.encryption_key', true), ''), $1::text)`,
		defaultAccountNumberKey,
	).Scan(&k)
	if err != nil {
		log.Warn(ctx, "accountNumberKey: could not read app.encryption_key, using default: %v", err)
		return []byte(defaultAccountNumberKey)
	}
	accountKey = k
	return []byte(accountKey)
}

// encryptAccountNumberPGP returns the ciphertext pgp_sym_encrypt(plain, key)
// would have produced, ready to store in an *account_number_encrypted column.
func encryptAccountNumberPGP(ctx context.Context, db *dblib.DB, plain string) ([]byte, error) {
	return pgpSymEncrypt([]byte(plain), accountNumberKey(ctx, db))
}

// decodeAccountNumber turns a stored *account_number_encrypted value back into
// the account number: bare digits are returned as-is (legacy rows), anything
// else is decrypted. A value that cannot be decrypted is logged and returned as
// "" so one bad row never fails the whole read; the masked number is unaffected.
func decodeAccountNumber(ctx context.Context, db *dblib.DB, stored []byte) string {
	if len(stored) == 0 {
		return ""
	}
	if plainAccountNumber.Match(stored) {
		return string(stored)
	}
	plain, err := pgpSymDecrypt(stored, accountNumberKey(ctx, db))
	if err != nil {
		log.Error(ctx, "decodeAccountNumber: cannot decrypt stored account number (%d bytes): %v", len(stored), err)
		return ""
	}
	return string(plain)
}
