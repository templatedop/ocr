package postgres

import (
	"context"
	"fmt"
	"strings"
	"sync"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// pg_trgm's similarity() must be called schema-qualified.
//
// The extension is installed in different schemas on different environments
// (public on some, customer_core on SIT), and the service's connections do not
// reliably have that schema on their search_path. An unqualified similarity()
// then fails with "function similarity(text, text) does not exist". Every query
// in this package that uses similarity() resolves the real location once from
// the catalog and calls "<schema>".similarity(...) instead.

var (
	trgmMu   sync.Mutex
	trgmFunc string // cached only after a successful lookup
)

// trgmSimilarityFunc returns pg_trgm's similarity() qualified with the schema
// the extension lives in, e.g. "customer_core".similarity. A failed lookup is
// not cached, so it is retried on the next call.
func trgmSimilarityFunc(ctx context.Context, db *dblib.DB) (string, error) {
	trgmMu.Lock()
	defer trgmMu.Unlock()

	if trgmFunc != "" {
		return trgmFunc, nil
	}

	var schema string
	err := db.Pool.QueryRow(ctx, `
		SELECT n.nspname
		FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'pg_trgm'`).Scan(&schema)
	if err != nil {
		return "", fmt.Errorf("locate pg_trgm extension (required for name similarity): %w", err)
	}

	trgmFunc = `"` + strings.ReplaceAll(schema, `"`, `""`) + `".similarity`
	return trgmFunc, nil
}

// trgmSimilarityFuncOrDefault is for callers that already treat a failed query
// as non-fatal: if the lookup fails it falls back to the unqualified name, so
// those callers behave exactly as before.
func trgmSimilarityFuncOrDefault(ctx context.Context, db *dblib.DB) string {
	fn, err := trgmSimilarityFunc(ctx, db)
	if err != nil {
		return "similarity"
	}
	return fn
}

// qualifySimilarity rewrites every similarity( call in query to the
// schema-qualified function. It fails if pg_trgm cannot be located.
func qualifySimilarity(ctx context.Context, db *dblib.DB, query string) (string, error) {
	fn, err := trgmSimilarityFunc(ctx, db)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(query, "similarity(", fn+"("), nil
}
