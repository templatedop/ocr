package postgres

import (
	"context"
	"customer-service/core/dto"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type DeduplicationRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

type dedupLogParams struct {
	EventID               string
	FirstName             string
	LastName              string
	InputDOB              *time.Time
	InputAadhaarHash      interface{}
	InputPANHash          interface{}
	MatchesFound          int
	HighestScore          int
	Recommendation        string
	MatchedCustomerID     interface{}
	MatchedCustomerNumber *string
	MatchedFields         []string
	MatchDetailsJSON      []byte
	CheckDurationMs       int
	ErrorMessage          interface{}
}

func NewDeduplicationRepository(db *dblib.DB, cfg *config.Config) *DeduplicationRepository {
	return &DeduplicationRepository{db: db, cfg: cfg}
}

// qualifySimilarity schema-qualifies similarity() for this repository's
// queries. See trgm.go.
func (r *DeduplicationRepository) qualifySimilarity(ctx context.Context, query string) (string, error) {
	return qualifySimilarity(ctx, r.db, query)
}

func (r *DeduplicationRepository) insertDeduplicationLog(ctx context.Context, p dedupLogParams) error {
	insertSQL := `
	INSERT INTO customer_core.deduplication_result (
		event_id,
		input_first_name,
		input_last_name,
		input_dob,
		input_aadhaar_masked,
		input_pan_number,
		input_aadhaar_hash,
		input_pan_hash,
		matches_found,
		highest_score,
		recommendation,
		matched_customer_id,
		matched_customer_number,
		matched_fields,
		match_details,
		check_duration_ms,
		error_message
	)
	VALUES (
		$1, $2, $3, $4,
		$5, $6, $7, $8,
		$9, $10,
		$11::customer_core.pli_customer_dedup_recommendation_enum,
		$12, $13,
		$14,
		$15,
		$16,
		$17
	)
	`

	_, err := r.db.Pool.Exec(ctx, insertSQL,
		p.EventID,
		p.FirstName,
		p.LastName,
		p.InputDOB,
		nil,
		nil,
		p.InputAadhaarHash,
		p.InputPANHash,
		p.MatchesFound,
		p.HighestScore,
		p.Recommendation,
		p.MatchedCustomerID,
		p.MatchedCustomerNumber,
		p.MatchedFields,
		p.MatchDetailsJSON,
		p.CheckDurationMs,
		p.ErrorMessage,
	)
	return err
}

func (r *DeduplicationRepository) RunCheck(ctx context.Context, input dto.DedupInput) ([]dto.DedupMatch, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	cCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	fullName := strings.TrimSpace(input.FirstName + " " + input.LastName)

	// Only rows scoring >= 30 are returned (see below). Name (15) + DOB (10)
	// tops out at 25, so every returned match must have an Aadhaar (40) or
	// PAN (35) hit. Candidates are therefore collected from the two
	// index-backed hash lookups only (idx_customer_identity_aadhaar_hash /
	// _pan_hash, migration 055) and just those rows are scored.
	//
	// The previous form OR-ed a standalone similarity() / DOB filter into the
	// WHERE clause and joined a DISTINCT ON over all of customer_identity,
	// forcing full scans. On SIT that outran the HTTP write timeout and the
	// server dropped the connection ("socket hang up") on
	// GET /nfs/cid-merge/candidates. Same fix as RunCheckAndLog.
	//
	// Aadhaar/PAN hits use EXISTS over all identity rows of the customer; the
	// old DISTINCT ON join picked an arbitrary identity row.
	//
	// Name matching is weaker evidence when either record has no last name
	// ($5 = input has no last name; cm.last_name empty = stored record has none).
	sql := `
		WITH cand AS (
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $2 <> '' AND ci.aadhaar_hash = $2
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $6::text <> '' AND ci.aadhaar_hash = $6
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $3 <> '' AND ci.pan_hash = $3
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $7::text <> '' AND ci.pan_hash = $7
			UNION
			-- Fallback for rows whose hash was never populated (e.g. migrated data):
			-- compare the stored Aadhaar/PAN value directly (the *_encrypted columns are
			-- bytea holding the raw value, hence convert_to). $6/$7 are only set when
			-- the value passed validation. Uses IS NULL (not COALESCE(...,'')='') so the
			-- partial indexes match: idx_customer_identity_*_nohash (062) for the direct
			-- compare, idx_customer_identity_*_nohash_sha256 (065) for the sha256 compare.
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $6::text <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted = convert_to($6::text, 'UTF8')
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $7::text <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted = convert_to($7::text, 'UTF8')
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $2 <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted IS NOT NULL AND encode(sha256(ci.aadhaar_encrypted), 'hex') = $2
			UNION
			SELECT ci.customer_id
			FROM customer_core.customer_identity ci
			WHERE $3 <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted IS NOT NULL AND encode(sha256(ci.pan_encrypted), 'hex') = $3
		)
		SELECT
			h.customer_id,
			h.customer_number,
			h.full_name,
			(
				CASE WHEN h.aadhaar_hit THEN 40 ELSE 0 END +
				CASE WHEN h.pan_hit THEN 35 ELSE 0 END +
				np.pts +
				CASE WHEN h.dob_hit THEN 10 ELSE 0 END
			) AS score,
			ARRAY_REMOVE(ARRAY[
				CASE WHEN h.aadhaar_hit THEN 'aadhaar' END,
				CASE WHEN h.pan_hit THEN 'pan' END,
				CASE WHEN np.pts > 0 THEN 'name' END,
				CASE WHEN h.dob_hit THEN 'dob' END
			], NULL) AS matched_fields
		FROM (
			SELECT
				cm.customer_id::text AS customer_id,
				COALESCE(cm.customer_number, '') AS customer_number,
				TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, '')) AS full_name,
				EXISTS (
					SELECT 1 FROM customer_core.customer_identity ci
					WHERE ci.customer_id = cm.customer_id
					  AND (($2 <> '' AND ci.aadhaar_hash = $2)
					    OR ($6::text <> '' AND ci.aadhaar_hash = $6)
					    OR ($6::text <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted = convert_to($6::text, 'UTF8'))
					    OR ($2 <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted IS NOT NULL AND encode(sha256(ci.aadhaar_encrypted), 'hex') = $2))
				) AS aadhaar_hit,
				EXISTS (
					SELECT 1 FROM customer_core.customer_identity ci
					WHERE ci.customer_id = cm.customer_id
					  AND (($3 <> '' AND ci.pan_hash = $3)
					    OR ($7::text <> '' AND ci.pan_hash = $7)
					    OR ($7::text <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted = convert_to($7::text, 'UTF8'))
					    OR ($3 <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted IS NOT NULL AND encode(sha256(ci.pan_encrypted), 'hex') = $3))
				) AS pan_hit,
				COALESCE(cm.date_of_birth = $4::date, false) AS dob_hit,
				(similarity(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, '')), $1) > 0.6) AS name_hit,
				($5::boolean OR COALESCE(TRIM(cm.last_name), '') = '') AS name_weak
			FROM cand
			JOIN customer_core.customer_master cm ON cm.customer_id = cand.customer_id
		) h
		CROSS JOIN LATERAL (
			SELECT CASE
				WHEN NOT h.name_hit THEN 0
				WHEN h.name_weak AND NOT (h.dob_hit OR h.aadhaar_hit OR h.pan_hit) THEN 0
				WHEN h.name_weak THEN 10
				ELSE 15
			END AS pts
		) np
		ORDER BY score DESC
		LIMIT 10
	`

	var dob *time.Time
	if input.DOB != "" {
		if parsed, perr := time.Parse("2006-01-02", input.DOB); perr == nil {
			dob = &parsed
		}
	}

	sql, err := r.qualifySimilarity(cCtx, sql)
	if err != nil {
		return nil, err
	}

	aadhaarHash, rawAadhaar, panHash, rawPAN := resolveDedupIdentities(input)

	rows, err := r.db.Pool.Query(cCtx, sql, fullName, aadhaarHash, panHash, dob, strings.TrimSpace(input.LastName) == "", rawAadhaar, rawPAN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []dto.DedupMatch
	for rows.Next() {
		var match dto.DedupMatch
		var matchedFieldsArr []string
		var fullName string

		if err := rows.Scan(&match.ExistingCustomerID, &match.ExistingCustomerNumber, &fullName, &match.Score, &matchedFieldsArr); err != nil {
			return nil, err
		}

		for _, field := range matchedFieldsArr {
			if field != "" {
				match.MatchedFields = append(match.MatchedFields, field)
			}
		}

		if match.Score >= 30 {
			match.Recommendation = dedupRecommendation(match.Score)
			matches = append(matches, match)
		}
	}
	// A timeout mid-iteration surfaces here; without this check it was
	// silently returned as "no matches".
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return matches, nil
}

func (r *DeduplicationRepository) LogResult(ctx context.Context, eventID string, input dto.DedupInput, matches []dto.DedupMatch, duration int) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	matchesFound := len(matches)
	highestScore := 0
	recommendation := "NONE"

	var matchedCustomerID *string
	var matchedCustomerNumber *string
	var matchedFields []string

	if matchesFound > 0 {
		highestScore = matches[0].Score
		matchedCustomerID = &matches[0].ExistingCustomerID
		matchedCustomerNumber = &matches[0].ExistingCustomerNumber
		matchedFields = matches[0].MatchedFields

		if highestScore >= 90 {
			recommendation = "EXACT"
		} else if highestScore >= 60 {
			recommendation = "PROBABLE"
		} else if highestScore >= 30 {
			recommendation = "POSSIBLE"
		}
	}

	matchDetailsJSON, _ := json.Marshal(matches)

	ins := dblib.Psql.Insert("deduplication_result").
		Columns("event_id", "input_first_name", "input_last_name", "input_dob",
			"input_aadhaar_masked", "input_pan_number", "matches_found", "highest_score",
			"recommendation", "matched_customer_id", "matched_customer_number",
			"matched_fields", "match_details", "check_duration_ms").
		Values(eventID, input.FirstName, input.LastName, dblib.NullString(input.DOB),
			dblib.NullString(input.AadhaarHash), dblib.NullString(input.PANHash),
			matchesFound, highestScore, recommendation, matchedCustomerID,
			matchedCustomerNumber, matchedFields, matchDetailsJSON, duration)

	_, err := dblib.Insert(cCtx, r.db, ins)
	return err
}

// [FR-CUST-014] RunCheckAndLog combines deduplication check and result logging in single query
func (r *DeduplicationRepository) RunCheckAndLog(
	ctx context.Context,
	input dto.DedupInput,
	eventID string,
) ([]dto.DedupMatch, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()
	startTime := time.Now()

	fullName := strings.TrimSpace(input.FirstName + " " + input.LastName)

	aadhaarHash, rawAadhaar, panHash, rawPAN := resolveDedupIdentities(input)

	var matches []dto.DedupMatch

	//  STEP 1: GET MATCHES (NO INSERT HERE)
	// $5: input has no last name. See RunDeduplicationCheck for the weak-name rule.
	//
	// Candidates are collected from four index-backed branches (Aadhaar hash,
	// PAN hash, exact normalised name, DOB + fuzzy name) and only those rows are
	// scored. The previous form OR-ed a standalone similarity() filter into the
	// WHERE clause, which forced a full scan of customer_master - fine on small
	// databases, but on SIT (~45M rows) it ran past the activity timeout, the
	// error was swallowed upstream, and duplicates were created.
	//
	// Aadhaar/PAN hits use EXISTS over ALL identity rows of the customer. The
	// previous DISTINCT ON (customer_id) join picked an arbitrary identity row,
	// so a customer with an extra eKYC-only row (NULL hashes) could be missed.
	//
	// Rows reachable only through a fuzzy-name-without-DOB or DOB-only hit score
	// below the 20-point cut-off applied below, so dropping those branches does
	// not change the returned matches.
	query := `
	WITH cand AS (
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $1 <> '' AND ci.aadhaar_hash = $1
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $6::text <> '' AND ci.aadhaar_hash = $6
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $2 <> '' AND ci.pan_hash = $2
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $7::text <> '' AND ci.pan_hash = $7
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $6::text <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted = convert_to($6::text, 'UTF8')
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $7::text <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted = convert_to($7::text, 'UTF8')
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $1 <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted IS NOT NULL AND encode(sha256(ci.aadhaar_encrypted), 'hex') = $1
		UNION
		SELECT ci.customer_id
		FROM customer_core.customer_identity ci
		WHERE $2 <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted IS NOT NULL AND encode(sha256(ci.pan_encrypted), 'hex') = $2
		UNION
		(SELECT cm.customer_id
		FROM customer_core.customer_master cm
		WHERE LOWER(TRIM(TRIM(cm.first_name) || ' ' || TRIM(COALESCE(cm.last_name, '')))) = LOWER(TRIM($3))
		LIMIT 50)
		UNION
		(SELECT cm.customer_id
		FROM customer_core.customer_master cm
		WHERE $4::date IS NOT NULL
		  AND cm.date_of_birth = $4::date
		  AND similarity(LOWER(cm.first_name || ' ' || COALESCE(cm.last_name, '')), LOWER(TRIM($3))) > 0.4
		LIMIT 200)
	)
	SELECT
		h.customer_id,
		h.customer_number,
		(
			CASE WHEN h.aadhaar_hit THEN 40 ELSE 0 END +
			CASE WHEN h.pan_hit THEN 35 ELSE 0 END +
			np.pts +
			CASE WHEN h.dob_hit THEN 10 ELSE 0 END
		) AS score,
		ARRAY_REMOVE(ARRAY[
			CASE WHEN h.aadhaar_hit THEN 'aadhaar' END,
			CASE WHEN h.pan_hit THEN 'pan' END,
			CASE WHEN np.pts > 0 THEN 'name' END,
			CASE WHEN h.dob_hit THEN 'date_of_birth' END
		], NULL) AS matched_fields
	FROM (
		SELECT
			cm.customer_id::text AS customer_id,
			COALESCE(cm.customer_number, '') AS customer_number,
			EXISTS (
				SELECT 1 FROM customer_core.customer_identity ci
				WHERE ci.customer_id = cm.customer_id
				  AND (($1 <> '' AND ci.aadhaar_hash = $1)
				    OR ($6::text <> '' AND ci.aadhaar_hash = $6)
				    OR ($6::text <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted = convert_to($6::text, 'UTF8'))
				    OR ($1 <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted IS NOT NULL AND encode(sha256(ci.aadhaar_encrypted), 'hex') = $1))
			) AS aadhaar_hit,
			EXISTS (
				SELECT 1 FROM customer_core.customer_identity ci
				WHERE ci.customer_id = cm.customer_id
				  AND (($2 <> '' AND ci.pan_hash = $2)
				    OR ($7::text <> '' AND ci.pan_hash = $7)
				    OR ($7::text <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted = convert_to($7::text, 'UTF8'))
				    OR ($2 <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted IS NOT NULL AND encode(sha256(ci.pan_encrypted), 'hex') = $2))
			) AS pan_hit,
			COALESCE(cm.date_of_birth = $4::date, false) AS dob_hit,
			(LOWER(TRIM(TRIM(cm.first_name) || ' ' || TRIM(COALESCE(cm.last_name, '')))) = LOWER(TRIM($3))) AS name_exact,
			(similarity(LOWER(cm.first_name || ' ' || COALESCE(cm.last_name, '')), LOWER(TRIM($3))) > 0.4) AS name_sim,
			($5::boolean OR COALESCE(TRIM(cm.last_name), '') = '') AS name_weak
		FROM cand
		JOIN customer_core.customer_master cm ON cm.customer_id = cand.customer_id
	) h
	CROSS JOIN LATERAL (
		SELECT CASE
			WHEN NOT (h.name_exact OR h.name_sim) THEN 0
			WHEN h.name_weak AND NOT (h.dob_hit OR h.aadhaar_hit OR h.pan_hit) THEN 0
			WHEN h.name_weak AND h.name_exact THEN 15
			WHEN h.name_weak THEN 10
			WHEN h.name_exact THEN 25
			ELSE 15
		END AS pts
	) np
	ORDER BY score DESC
	LIMIT 10;
	`

	// Empty DOB must reach Postgres as NULL: '' cannot be cast to date and would
	// fail the whole check.
	var dobParam interface{}
	if strings.TrimSpace(input.DOB) != "" {
		dobParam = strings.TrimSpace(input.DOB)
	}

	query, err := r.qualifySimilarity(cCtx, query)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Pool.Query(cCtx, query,
		aadhaarHash,
		panHash,
		fullName,
		dobParam,
		strings.TrimSpace(input.LastName) == "",
		rawAadhaar,
		rawPAN,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var highestScore int
	var topCustomerID *string
	var topCustomerNumber *string
	var topMatchedFields []string

	for rows.Next() {
		var match dto.DedupMatch
		err := rows.Scan(
			&match.ExistingCustomerID,
			&match.ExistingCustomerNumber,
			&match.Score,
			&match.MatchedFields,
		)
		if err != nil {
			// Skipping the row could hide the very match that should block
			// creation, so fail the check instead.
			return nil, err
		}

		if match.Score >= 20 {
			match.Recommendation = dedupRecommendation(match.Score)
			matches = append(matches, match)

			if match.Score > highestScore {
				highestScore = match.Score
				topCustomerID = &match.ExistingCustomerID
				topCustomerNumber = &match.ExistingCustomerNumber
				topMatchedFields = match.MatchedFields
			}
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	//  STEP 2: DETERMINE RECOMMENDATION
	recommendation := "NONE"
	if highestScore >= 90 {
		recommendation = "EXACT"
	} else if highestScore >= 60 {
		recommendation = "PROBABLE"
	} else if highestScore >= 20 {
		recommendation = "POSSIBLE"
	}

	var inputDOB *time.Time
	if input.DOB != "" {
		parsedDOB, err := time.Parse("2006-01-02", input.DOB)
		if err != nil {
			return nil, err
		}
		inputDOB = &parsedDOB
	}

	matchDetailsJSON, err := json.Marshal(matches)
	if err != nil {
		return nil, err
	}

	var matchedCustomerID *int64
	if topCustomerID != nil && *topCustomerID != "" {
		parsedCustomerID, err := strconv.ParseInt(*topCustomerID, 10, 64)
		if err != nil {
			return nil, err
		}
		matchedCustomerID = &parsedCustomerID
	}

	var matchedCustNum *string
	if topCustomerNumber != nil && *topCustomerNumber != "" {
		matchedCustNum = topCustomerNumber
	}

	logParams := dedupLogParams{
		EventID:               eventID,
		FirstName:             input.FirstName,
		LastName:              input.LastName,
		InputDOB:              inputDOB,
		InputAadhaarHash:      dblib.NullString(aadhaarHash),
		InputPANHash:          dblib.NullString(panHash),
		MatchesFound:          len(matches),
		HighestScore:          highestScore,
		Recommendation:        recommendation,
		MatchedCustomerID:     matchedCustomerID,
		MatchedCustomerNumber: matchedCustNum,
		MatchedFields:         topMatchedFields,
		MatchDetailsJSON:      matchDetailsJSON,
		CheckDurationMs:       int(time.Since(startTime).Milliseconds()),
		ErrorMessage:          nil,
	}

	if err := r.insertDeduplicationLog(cCtx, logParams); err != nil {
		logParams.MatchedCustomerID = nil
		logParams.ErrorMessage = err.Error()
		_ = r.insertDeduplicationLog(cCtx, logParams)
	}

	return matches, nil
}

func dedupRecommendation(score int) string {
	if score >= 90 {
		return "EXACT"
	}
	if score >= 60 {
		return "PROBABLE"
	}
	if score >= 20 {
		return "POSSIBLE"
	}
	return "NONE"
}
func NormalizeAndHash(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "-", "")
	value = strings.ReplaceAll(value, " ", "")
	value = strings.ToUpper(value)
	return hashValue(value)
}

// resolveDedupIdentities normalizes Aadhaar and PAN hashes/values from DedupInput
// for PostgreSQL matching, ensuring 64-character hex hashes remain lowercase.
func resolveDedupIdentities(input dto.DedupInput) (aadhaarHash, rawAadhaar, panHash, rawPAN string) {
	if v := strings.TrimSpace(input.Aadhaar); IsValidAadhaarValue(v) {
		rawAadhaar = v
	}
	if trimmed := strings.TrimSpace(input.AadhaarHash); trimmed != "" {
		if len(trimmed) == 64 {
			aadhaarHash = strings.ToLower(trimmed)
		} else if IsValidAadhaarValue(trimmed) {
			if rawAadhaar == "" {
				rawAadhaar = trimmed
			}
			aadhaarHash = NormalizeAndHash(trimmed)
		} else {
			aadhaarHash = NormalizeAndHash(trimmed)
		}
	} else if rawAadhaar != "" {
		aadhaarHash = NormalizeAndHash(rawAadhaar)
	}

	if v := strings.ToUpper(strings.TrimSpace(input.PAN)); IsValidPANValue(v) {
		rawPAN = v
	}
	if trimmed := strings.TrimSpace(input.PANHash); trimmed != "" {
		if len(trimmed) == 64 {
			panHash = strings.ToLower(trimmed)
		} else {
			cleanPAN := strings.ToUpper(trimmed)
			if IsValidPANValue(cleanPAN) {
				if rawPAN == "" {
					rawPAN = cleanPAN
				}
				panHash = NormalizeAndHash(cleanPAN)
			} else {
				panHash = NormalizeAndHash(cleanPAN)
			}
		}
	} else if rawPAN != "" {
		panHash = NormalizeAndHash(rawPAN)
	}

	return aadhaarHash, rawAadhaar, panHash, rawPAN
}

func (r *DeduplicationRepository) FindDuplicatesByNameAndDOB(ctx context.Context, firstName, lastName, dob string) ([]dto.DedupMatch, error) {
	cCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	fullName := firstName
	if lastName != "" {
		fullName = fullName + " " + lastName
	}

	// $3: input has no last name. DOB must always match here, so a weak name
	// match (either side has no last name) only gets a reduced weight.
	query := `
		SELECT
			h.customer_id,
			h.customer_number,
			h.first_name,
			h.middle_name,
			h.last_name,
			h.dob,
			(np.pts + CASE WHEN h.dob_hit THEN 10 ELSE 0 END) AS score,
			ARRAY_REMOVE(ARRAY[
				CASE WHEN np.pts > 0 THEN 'name' END,
				CASE WHEN h.dob_hit THEN 'date_of_birth' END
			], NULL) AS matched_fields
		FROM (
			SELECT
				cm.customer_id::text AS customer_id,
				COALESCE(cm.customer_number, '') AS customer_number,
				cm.first_name,
				COALESCE(cm.middle_name, '') AS middle_name,
				COALESCE(cm.last_name, '') AS last_name,
				TO_CHAR(cm.date_of_birth, 'YYYY-MM-DD') AS dob,
				COALESCE(cm.date_of_birth = $2::date, false) AS dob_hit,
				(LOWER(TRIM(TRIM(cm.first_name) || ' ' || TRIM(COALESCE(cm.last_name, '')))) = LOWER(TRIM($1))) AS name_exact,
				(similarity(LOWER(cm.first_name || ' ' || COALESCE(cm.last_name, '')), LOWER(TRIM($1))) > 0.4) AS name_sim,
				($3::boolean OR COALESCE(TRIM(cm.last_name), '') = '') AS name_weak
			FROM customer_core.customer_master cm
			WHERE
				(
					LOWER(TRIM(TRIM(cm.first_name) || ' ' || TRIM(COALESCE(cm.last_name, '')))) = LOWER(TRIM($1))
					OR similarity(LOWER(cm.first_name || ' ' || COALESCE(cm.last_name, '')), LOWER(TRIM($1))) > 0.4
				)
				AND (cm.date_of_birth = $2::date)
		) h
		CROSS JOIN LATERAL (
			SELECT CASE
				WHEN NOT (h.name_exact OR h.name_sim) THEN 0
				WHEN h.name_weak AND h.name_exact THEN 15
				WHEN h.name_weak THEN 10
				WHEN h.name_exact THEN 25
				ELSE 15
			END AS pts
		) np
		ORDER BY score DESC
		LIMIT 10
	`

	query, err := r.qualifySimilarity(cCtx, query)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Pool.Query(cCtx, query, fullName, dob, strings.TrimSpace(lastName) == "")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []dto.DedupMatch
	for rows.Next() {
		var match dto.DedupMatch
		err := rows.Scan(
			&match.ExistingCustomerID,
			&match.ExistingCustomerNumber,
			&match.FirstName,
			&match.MiddleName,
			&match.LastName,
			&match.DOB,
			&match.Score,
			&match.MatchedFields,
		)
		if err != nil {
			continue
		}

		if match.Score >= 20 {
			match.Recommendation = dedupRecommendation(match.Score)
			matches = append(matches, match)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return matches, nil
}

// IsValidAadhaarValue reports whether v looks like a real 12-digit Aadhaar number:
// digits only, not starting with 0/1, and not a repeated digit (000000000000,
// 111111111111, ...), which are placeholder values in migrated data.
func IsValidAadhaarValue(v string) bool {
	if len(v) != 12 || v[0] < '2' || v[0] > '9' {
		return false
	}
	allSame := true
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
		if v[i] != v[0] {
			allSame = false
		}
	}
	return !allSame
}

// IsValidPANValue reports whether v (already upper-cased/trimmed) matches the PAN
// format AAAAA9999A.
func IsValidPANValue(v string) bool {
	if len(v) != 10 {
		return false
	}
	for i := 0; i < 10; i++ {
		c := v[i]
		switch {
		case i < 5 || i == 9:
			if c < 'A' || c > 'Z' {
				return false
			}
		default:
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}
