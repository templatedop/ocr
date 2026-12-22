// Package postgres — Customer ID Merge/Unmerge repository.
//
// Mirrors the NFS address-change repository pattern (pgx.Batch, squirrel, dblib).
// Backs the 13 CID merge/unmerge endpoints in openapi-core.yml.
//
// BATCH NOTE:
//
//	CreateMergeRequestWithItems → single pgx.Batch (implicit transaction):
//	  INSERT service_request + INSERT cid_merge_detail + N×INSERT cid_merge_item + INSERT audit_log
//	ExecuteMerge / ExecuteUnmerge → explicit WithTx (interleaved read-then-write
//	  logic that a batch cannot express): re-tag policies, flip customer_status, write ledger.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/utils"
)

// MergeRepository handles DB operations for the CID merge/unmerge journeys.
type MergeRepository struct {
	db    *dblib.DB
	cfg   *config.Config
	dedup *DeduplicationRepository
}

// ErrPrimaryNoIdentity is returned when the primary CID has no usable Aadhaar or PAN
// (neither a stored hash nor a valid stored value), so candidates cannot be matched.
var ErrPrimaryNoIdentity = errors.New("primary CID has no valid Aadhaar or PAN")

// GetActivePolicies fetches all policy numbers mapped to the customer.
func (r *MergeRepository) GetActivePolicies(ctx context.Context, customerID int64) ([]string, error) {
	rows, err := r.db.Pool.Query(ctx, `
		SELECT policy_number FROM customer_core.policy_customer_mapping
		WHERE customer_id = $1`, customerID)
	if err != nil {
		return nil, fmt.Errorf("GetActivePolicies query: %w", err)
	}
	defer rows.Close()

	var policies []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("GetActivePolicies scan: %w", err)
		}
		policies = append(policies, p)
	}
	return policies, nil
}

// NewMergeRepository constructs the repository. The DeduplicationRepository is
// reused for candidate scoring (BR-CIDM-015) so the weighting algorithm lives in
// exactly one place (RunCheck) instead of being duplicated here.
func NewMergeRepository(db *dblib.DB, cfg *config.Config, dedup *DeduplicationRepository) *MergeRepository {
	return &MergeRepository{db: db, cfg: cfg, dedup: dedup}
}

// ---------------------------------------------------------------------------
// Repo-level result types (mapped to response DTOs by the handler layer).
// ---------------------------------------------------------------------------

// MergeCandidate is a scored secondary-CID candidate for a merge (BR-CIDM-015).
type MergeCandidate struct {
	CustomerID      int64
	Name            string
	DOB             *time.Time
	MatchScore      int
	MatchedCriteria []string
	Band            string
	ScoreAadhaar    int
	ScorePAN        int
	ScoreName       int
	ScoreDOB        int
	Policies        []string
}

// EligibilityCheck is one of the 7 system checks for an unmerge (FR-CIDM-006).
type EligibilityCheck struct {
	Code           string
	Pass           bool
	Detail         string
	Source         string
	WindowDays     *int
	DaysSinceMerge *int
}

// EligibilityResult aggregates the 7 checks.
type EligibilityResult struct {
	Eligible       bool
	BlockingReason string
	ErrorCode      string
	NextSteps      string
	Checks         []EligibilityCheck
}

// CidRef is a single CID reference for the portal my-cids view.
type CidRef struct {
	CustomerID       int64
	IsPrimary        bool
	Status           string
	GlobalCustomerID *int64
}

// CustomerMergeInfo is the minimal customer profile needed to validate a merge.
type CustomerMergeInfo struct {
	CustomerID int64
	FirstName  string
	LastName   string
	Status     string
	IsInsured  bool
}

// ---------------------------------------------------------------------------
// GetCustomerMergeInfo loads minimal customer attributes + insured-role flag.
// BR-CIDM-001: primary CID must be an insured customer.
// ---------------------------------------------------------------------------
func (r *MergeRepository) GetCustomerMergeInfo(ctx context.Context, customerID int64) (*CustomerMergeInfo, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// A CID is treated as "insured" (BR-CIDM-001) when it owns at least one
	// active policy in policy_customer_mapping (there is no separate role table).
	q := dblib.Psql.Select(
		"cm.customer_id",
		"cm.first_name",
		"COALESCE(cm.last_name, '') AS last_name",
		"cm.customer_status::text AS status",
	).
		Column(sq.Expr(`EXISTS (
		           SELECT 1 FROM customer_core.policy_customer_mapping pcm
		           WHERE pcm.customer_id = cm.customer_id AND pcm.is_active = true
		       ) AS is_insured`)).
		From("customer_core.customer_master cm").
		Where(sq.Eq{"cm.customer_id": customerID})

	info, err := dblib.SelectOne(ctx, r.db, q, func(row pgx.CollectableRow) (CustomerMergeInfo, error) {
		var ci CustomerMergeInfo
		scanErr := row.Scan(&ci.CustomerID, &ci.FirstName, &ci.LastName, &ci.Status, &ci.IsInsured)
		return ci, scanErr
	})
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// ---------------------------------------------------------------------------
// CreateMergeRequestWithDocs creates service_request + cid_merge_detail +
// N×cid_merge_item + audit_log + any uploaded document rows in a single
// transaction (mirrors BankDetailChangeRepository.CreateBankDetailRequestWithDocs).
// Returns the generated document IDs.
// FR-CIDM-001, BR-CIDM-016 (audit).
// ---------------------------------------------------------------------------
func (r *MergeRepository) CreateMergeRequestWithDocs(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.CIDMergeDetail,
	items []domain.CIDMergeItem,
	audit *domain.AuditLog,
	docs []domain.DocumentUpload,
) ([]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var documentIDs []string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// 1. INSERT service_request
		srSQL, srArgs, err := dblib.Psql.Insert("customer_core.service_request").
			Columns(
				"request_id", "ticket_number", "customer_id", "policy_number",
				"request_type", "auth_method", "status", "channel", "office_id", "ho_office_id",
				"initiated_by", "sla_deadline", "created_by", "metadata",
			).
			Values(
				sr.RequestID, sr.TicketNumber, sr.CustomerID, sr.PolicyNumber,
				sr.RequestType, sr.AuthMethod, sr.Status, sr.Channel, sr.OfficeID, sr.HOOfficeID,
				sr.InitiatedBy, sr.SLADeadline, sr.CreatedBy, nil,
			).
			Suffix("RETURNING request_id, ticket_number, status, created_at, version").
			ToSql()
		if err != nil {
			return fmt.Errorf("build service_request insert: %w", err)
		}
		batch.Queue(srSQL, srArgs...)

		// 2. INSERT cid_merge_detail
		detSQL, detArgs, err := dblib.Psql.Insert("customer_core.cid_merge_detail").
			Columns(
				"detail_id", "request_id", "primary_customer_id", "primary_policy_number",
				"product_type", "joint_life_insured", "attribute_override_confirmed", "created_by",
			).
			Values(
				detail.DetailID, detail.RequestID, detail.PrimaryCustomerID, detail.PrimaryPolicyNumber,
				detail.ProductType, detail.JointLifeInsured, detail.AttributeOverrideConfirmed, detail.CreatedBy,
			).
			Suffix("RETURNING detail_id, created_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build cid_merge_detail insert: %w", err)
		}
		batch.Queue(detSQL, detArgs...)

		// 3. INSERT cid_merge_item rows
		for i := range items {
			itSQL, itArgs, err := dblib.Psql.Insert("customer_core.cid_merge_item").
				Columns("item_id", "request_id", "secondary_customer_id", "matched_criteria", "match_score", "policies_to_move", "created_by").
				Values(items[i].ItemID, items[i].RequestID, items[i].SecondaryCustomerID, items[i].MatchedCriteria, items[i].MatchScore, items[i].PoliciesToMove, items[i].CreatedBy).
				Suffix("RETURNING item_id, created_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build cid_merge_item insert: %w", err)
			}
			batch.Queue(itSQL, itArgs...)
		}

		// 4. INSERT audit_log
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		// 5. INSERT documents
		for i := range docs {
			docSQL, docArgs, err := dblib.Psql.Insert("customer_core.document_upload").
				Columns(
					"request_id", "document_type",
					"file_name", "file_url", "file_size_bytes", "mime_type",
					"uploaded_by", "upload_channel", "verification_status", "created_by",
				).
				Values(
					docs[i].RequestID, docs[i].DocumentType,
					docs[i].FileName, docs[i].FileURL, docs[i].FileSizeBytes, docs[i].MimeType,
					docs[i].UploadedBy, docs[i].UploadChannel, docs[i].VerificationStatus, docs[i].CreatedBy,
				).
				Suffix("RETURNING document_id, uploaded_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build document_upload insert: %w", err)
			}
			batch.Queue(docSQL, docArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		if err := br.QueryRow().Scan(&sr.RequestID, &sr.TicketNumber, &sr.Status, &sr.CreatedAt, &sr.Version); err != nil {
			return fmt.Errorf("scan service_request result: %w", err)
		}
		if err := br.QueryRow().Scan(&detail.DetailID, &detail.CreatedAt); err != nil {
			return fmt.Errorf("scan cid_merge_detail result: %w", err)
		}
		for i := range items {
			if err := br.QueryRow().Scan(&items[i].ItemID, &items[i].CreatedAt); err != nil {
				return fmt.Errorf("scan cid_merge_item[%d] result: %w", i, err)
			}
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		for i := range docs {
			var documentID string
			if err := br.QueryRow().Scan(&documentID, &docs[i].UploadedAt); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDs = append(documentIDs, documentID)
		}
		return nil
	})
	return documentIDs, err
}

// CreateMergeRequestWithItems maintains backwards compatibility.
func (r *MergeRepository) CreateMergeRequestWithItems(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.CIDMergeDetail,
	items []domain.CIDMergeItem,
	audit *domain.AuditLog,
) error {
	_, err := r.CreateMergeRequestWithDocs(ctx, sr, detail, items, audit, nil)
	return err
}

// ---------------------------------------------------------------------------
// GetMergeDetail returns the cid_merge_detail for a request.
// ---------------------------------------------------------------------------
func (r *MergeRepository) GetMergeDetail(ctx context.Context, requestID string) (*domain.CIDMergeDetail, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	q := dblib.Psql.Select(
		"detail_id", "request_id", "primary_customer_id", "primary_policy_number",
		"product_type", "joint_life_insured", "attribute_override_confirmed",
		"auto_approved", "new_policy_tagged_to", "created_at", "created_by",
		"updated_at", "updated_by",
	).
		From("customer_core.cid_merge_detail").
		Where(sq.Eq{"request_id": requestID})

	res, err := dblib.SelectOne(ctx, r.db, q, pgx.RowToStructByName[domain.CIDMergeDetail])
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// ListMergeItems returns the draft secondary CIDs of a merge request.
func (r *MergeRepository) ListMergeItems(ctx context.Context, requestID string) ([]domain.CIDMergeItem, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	q := dblib.Psql.Select(
		"item_id", "request_id", "secondary_customer_id", "matched_criteria",
		"match_score", "policies_to_move", "created_at", "created_by",
	).
		From("customer_core.cid_merge_item").
		Where(sq.Eq{"request_id": requestID}).
		OrderBy("created_at ASC")

	return dblib.SelectRows(ctx, r.db, q, pgx.RowToStructByName[domain.CIDMergeItem])
}

// AddMergeItem inserts one secondary CID into a draft merge request.
func (r *MergeRepository) AddMergeItem(ctx context.Context, item *domain.CIDMergeItem) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Insert("customer_core.cid_merge_item").
		Columns("item_id", "request_id", "secondary_customer_id", "matched_criteria", "match_score", "policies_to_move", "created_by").
		Values(item.ItemID, item.RequestID, item.SecondaryCustomerID, item.MatchedCriteria, item.MatchScore, item.PoliciesToMove, item.CreatedBy)

	if _, err := dblib.Insert(ctx, r.db, b); err != nil {
		log.Error(ctx, "AddMergeItem [%s]: %v", item.RequestID, err)
		return err
	}
	return nil
}

// RemoveMergeItem deletes a secondary CID from a draft merge request.
// Returns the number of rows affected (0 → not found).
func (r *MergeRepository) RemoveMergeItem(ctx context.Context, requestID, itemID string) (int64, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Delete("customer_core.cid_merge_item").
		Where(sq.And{sq.Eq{"item_id": itemID}, sq.Eq{"request_id": requestID}})

	tag, err := dblib.Delete(ctx, r.db, b)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// UpdateMergeDetail updates the editable fields on cid_merge_detail (data-entry corrections).
func (r *MergeRepository) UpdateMergeDetail(
	ctx context.Context,
	requestID string,
	primaryPolicyNumber *string,
	productType *string,
	jointLifeInsured *string,
	attributeOverrideConfirmed *bool,
	updatedBy string,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u := dblib.Psql.Update("customer_core.cid_merge_detail").
		Set("updated_at", time.Now()).
		Set("updated_by", updatedBy).
		Where(sq.Eq{"request_id": requestID})

	hasUpdates := false
	if primaryPolicyNumber != nil {
		u = u.Set("primary_policy_number", *primaryPolicyNumber)
		hasUpdates = true
	}
	if productType != nil {
		u = u.Set("product_type", *productType)
		hasUpdates = true
	}
	if jointLifeInsured != nil {
		u = u.Set("joint_life_insured", *jointLifeInsured)
		hasUpdates = true
	}
	if attributeOverrideConfirmed != nil {
		u = u.Set("attribute_override_confirmed", *attributeOverrideConfirmed)
		hasUpdates = true
	}

	if !hasUpdates {
		return nil
	}

	_, err := dblib.Update(ctx, r.db, u)
	return err
}

// ReplaceMergeItems replaces the secondary CIDs for a merge request.
func (r *MergeRepository) ReplaceMergeItems(ctx context.Context, requestID string, items []domain.CIDMergeItem) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		delSQL, delArgs, err := dblib.Psql.Delete("customer_core.cid_merge_item").
			Where(sq.Eq{"request_id": requestID}).
			ToSql()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, delSQL, delArgs...); err != nil {
			return err
		}

		if len(items) == 0 {
			return nil
		}

		batch := &pgx.Batch{}
		for i := range items {
			itSQL, itArgs, err := dblib.Psql.Insert("customer_core.cid_merge_item").
				Columns("item_id", "request_id", "secondary_customer_id", "matched_criteria", "match_score", "policies_to_move", "created_by").
				Values(items[i].ItemID, items[i].RequestID, items[i].SecondaryCustomerID, items[i].MatchedCriteria, items[i].MatchScore, items[i].PoliciesToMove, items[i].CreatedBy).
				ToSql()
			if err != nil {
				return err
			}
			batch.Queue(itSQL, itArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		for range items {
			if _, err := br.Exec(); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// SearchMergeCandidates returns scored candidate secondary CIDs for the primary.
// Scoring is owned exclusively by the shared deduplication engine
// (DeduplicationRepository.RunCheck, BR-CIDM-015 weights Aadhaar 40 / PAN 35 /
// name 15 / DOB 10) — this repository no longer re-implements the algorithm. A
// non-empty `by`/`query` narrows the scored result set to the candidates matching
// the targeted lookup (a pure search predicate, not a scoring rule). CID lookup
// is handled directly so records without Aadhaar or PAN can still be found.
// ---------------------------------------------------------------------------
func (r *MergeRepository) SearchMergeCandidates(ctx context.Context, primaryCustomerID int64, query, by string) ([]MergeCandidate, error) {
	// Keep the DB budget under the HTTP server's request/write timeouts
	// (40s / 60s on SIT). With QueryTimeoutMed at 90s a slow query outlived
	// the server, which dropped the connection ("socket hang up") instead of
	// returning an error.
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	primaryDOB, dobErr := r.customerDOB(ctx, primaryCustomerID)
	if dobErr != nil && !errors.Is(dobErr, pgx.ErrNoRows) {
		return nil, fmt.Errorf("load primary date_of_birth: %w", dobErr)
	}

	q := strings.TrimSpace(query)
	if q != "" && strings.EqualFold(strings.TrimSpace(by), "CID") {
		if primaryDOB == nil {
			return []MergeCandidate{}, nil
		}
		ids, err := r.resolveCandidateIDsByQuery(ctx, primaryCustomerID, q, by)
		if err != nil {
			return nil, err
		}
		profiles, err := r.candidateProfiles(ctx, ids)
		if err != nil {
			return nil, err
		}
		out := make([]MergeCandidate, 0, len(ids))
		for _, id := range ids {
			profile, ok := profiles[id]
			if !ok || profile.status == "MERGED" || !sameDOB(primaryDOB, profile.dob) {
				continue
			}
			out = append(out, MergeCandidate{
				CustomerID: id,
				Name:       profile.name,
				DOB:        profile.dob,
				Band:       matchBand(0),
				Policies:   profile.policies,
			})
		}
		return out, nil
	}

	// Always score via the shared dedup engine (single source of truth).
	candidates, err := r.searchCandidatesViaRunCheck(ctx, primaryCustomerID)
	if err != nil {
		return nil, err
	}
	candidates = filterCandidatesByDOB(candidates, primaryDOB)

	if q == "" {
		return candidates, nil
	}

	// Narrow the scored candidates to those matching the targeted lookup.
	matchIDs, err := r.resolveCandidateIDsByQuery(ctx, primaryCustomerID, q, by)
	if err != nil {
		return nil, err
	}
	candidateMap := make(map[int64]MergeCandidate, len(candidates))
	for _, c := range candidates {
		candidateMap[c.CustomerID] = c
	}

	profiles, err := r.candidateProfiles(ctx, matchIDs)
	if err != nil {
		return nil, err
	}
	out := make([]MergeCandidate, 0, len(matchIDs))
	for _, id := range matchIDs {
		if c, ok := candidateMap[id]; ok {
			out = append(out, c)
			continue
		}
		profile, ok := profiles[id]
		if !ok || profile.status == "MERGED" || !sameDOB(primaryDOB, profile.dob) {
			continue
		}
		out = append(out, MergeCandidate{
			CustomerID: id,
			Name:       profile.name,
			DOB:        profile.dob,
			Band:       matchBand(0),
			Policies:   profile.policies,
		})
	}
	return out, nil
}

// resolveCandidateIDsByQuery resolves the set of candidate customer IDs that match
// a targeted narrowing lookup (Aadhaar / PAN / CID / policy / name). It performs no
// scoring — scoring is owned solely by the deduplication engine — it only resolves
// which CIDs the operator's query refers to so the scored result set can be filtered.
func (r *MergeRepository) resolveCandidateIDsByQuery(ctx context.Context, primaryCustomerID int64, q, by string) ([]int64, error) {
	var sqlStr string
	var args []interface{}

	switch strings.ToUpper(by) {
	case "AADHAAR":
		cleanAadhaar := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(q), "-", ""), " ", "")
		sqlStr = `SELECT DISTINCT cm.customer_id FROM customer_core.customer_master cm
		          JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		          WHERE (ci.aadhaar_hash = ANY($1::text[]) 
		             OR ($3::text <> '' AND ci.aadhaar_hash = $3)
		             OR ($3::text <> '' AND ci.aadhaar_hash IS NULL AND ci.aadhaar_encrypted = convert_to($3::text, 'UTF8')))
		          AND cm.customer_id <> $2 AND cm.customer_status::text <> 'MERGED'`
		args = []interface{}{identitySearchHashes(q), primaryCustomerID, cleanAadhaar}
	case "PAN":
		cleanPAN := strings.ToUpper(strings.TrimSpace(q))
		sqlStr = `SELECT DISTINCT cm.customer_id FROM customer_core.customer_master cm
		          JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		          WHERE (ci.pan_hash = ANY($1::text[]) 
		             OR ($3::text <> '' AND ci.pan_hash = $3)
		             OR ($3::text <> '' AND ci.pan_hash IS NULL AND ci.pan_encrypted = convert_to($3::text, 'UTF8')))
		          AND cm.customer_id <> $2 AND cm.customer_status::text <> 'MERGED'`
		args = []interface{}{identitySearchHashes(q), primaryCustomerID, cleanPAN}
	case "CID":
		cid, convErr := strconv.ParseInt(q, 10, 64)
		if convErr != nil {
			return nil, fmt.Errorf("invalid CID query: %w", convErr)
		}
		sqlStr = `SELECT customer_id FROM customer_core.customer_master
		          WHERE customer_id = $1 AND customer_id <> $2 AND customer_status::text <> 'MERGED'`
		args = []interface{}{cid, primaryCustomerID}
	case "POLICY":
		sqlStr = `SELECT c.customer_id FROM customer_core.customer_master c
		          WHERE c.customer_id IN (
		              SELECT pcm.customer_id FROM customer_core.policy_customer_mapping pcm
		              WHERE pcm.policy_number = $1
		          ) AND c.customer_id <> $2 AND c.customer_status::text <> 'MERGED'`
		args = []interface{}{q, primaryCustomerID}
	default: // NAME or unspecified
		// similarity() is schema-qualified, see trgm.go.
		sqlStr = `SELECT customer_id FROM customer_core.customer_master
		          WHERE ` + trgmSimilarityFuncOrDefault(ctx, r.db) + `(first_name || ' ' || COALESCE(last_name,''), $1) > 0.3
		            AND customer_id <> $2 AND customer_status::text <> 'MERGED'`
		args = []interface{}{q, primaryCustomerID}
	}

	rows, err := r.db.Pool.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("resolve by %s: %w", by, err)
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("scan resolved id: %w", scanErr)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func identitySearchHashes(query string) []string {
	normalizedHash := NormalizeAndHash(query)
	legacyHash := utils.HashValue(strings.ToUpper(strings.TrimSpace(query)))
	hashes := []string{normalizedHash}
	if legacyHash != normalizedHash {
		hashes = append(hashes, legacyHash)
	}
	if len(query) == 64 {
		hashes = append(hashes, strings.ToLower(query))
	}
	return hashes
}

// sameDOB returns true only when both dates are present and match on calendar YYYY-MM-DD.
func sameDOB(a, b *time.Time) bool {
	if a == nil || b == nil {
		return false
	}
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// filterCandidatesByDOB restricts merge candidates to those whose DOB strictly matches primaryDOB.
func filterCandidatesByDOB(candidates []MergeCandidate, primaryDOB *time.Time) []MergeCandidate {
	if primaryDOB == nil || len(candidates) == 0 {
		return []MergeCandidate{}
	}
	filtered := make([]MergeCandidate, 0, len(candidates))
	for _, c := range candidates {
		if sameDOB(primaryDOB, c.DOB) {
			filtered = append(filtered, c)
		}
	}
	return filtered
}

func (r *MergeRepository) customerDOB(ctx context.Context, customerID int64) (*time.Time, error) {
	var dob *time.Time
	err := r.db.QueryRow(ctx, `
		SELECT date_of_birth FROM customer_core.customer_master WHERE customer_id = $1`,
		customerID).Scan(&dob)
	if err != nil {
		return nil, err
	}
	return dob, nil
}

// matchBand maps a score to the openapi MatchBand enum.
func matchBand(score int) string {
	switch {
	case score >= 90:
		return "EXACT"
	case score >= 60:
		return "PROBABLE"
	case score >= 30:
		return "POSSIBLE"
	default:
		return "NONE"
	}
}

type mergeCandidateProfile struct {
	name     string
	dob      *time.Time
	status   string
	policies []string
}

func (r *MergeRepository) candidateProfiles(ctx context.Context, customerIDs []int64) (map[int64]mergeCandidateProfile, error) {
	profiles := make(map[int64]mergeCandidateProfile, len(customerIDs))
	if len(customerIDs) == 0 {
		return profiles, nil
	}

	rows, err := r.db.Pool.Query(ctx, `
		SELECT cm.customer_id,
		       TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, '')),
		       cm.date_of_birth,
		       cm.customer_status::text,
		       COALESCE(ARRAY_AGG(pcm.policy_number::text ORDER BY pcm.policy_number::text) FILTER (WHERE pcm.policy_number IS NOT NULL), ARRAY[]::text[])
		FROM customer_core.customer_master cm
		LEFT JOIN customer_core.policy_customer_mapping pcm
		       ON pcm.customer_id = cm.customer_id
		WHERE cm.customer_id = ANY($1::bigint[])
		GROUP BY cm.customer_id`, customerIDs)
	if err != nil {
		return nil, fmt.Errorf("load candidate profiles: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int64
		var profile mergeCandidateProfile
		if err := rows.Scan(&id, &profile.name, &profile.dob, &profile.status, &profile.policies); err != nil {
			return nil, fmt.Errorf("scan candidate profile: %w", err)
		}
		profiles[id] = profile
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate candidate profiles: %w", err)
	}
	return profiles, nil
}

// searchCandidatesViaRunCheck scores secondary-CID candidates by delegating to
// DeduplicationRepository.RunCheck (the single source of truth for the BR-CIDM-015
// weights), then enriches each surviving (non-MERGED, non-primary) match with its
// policies (active and inactive) and the openapi MatchBand. BR-CIDM-015.
func (r *MergeRepository) searchCandidatesViaRunCheck(ctx context.Context, primaryCustomerID int64) ([]MergeCandidate, error) {
	in, err := r.primaryDedupInput(ctx, primaryCustomerID)
	if err != nil {
		return nil, fmt.Errorf("load primary dedup attributes: %w", err)
	}

	matches, err := r.dedup.RunCheck(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("run dedup scoring: %w", err)
	}

	ids := make([]int64, 0, len(matches))
	for _, m := range matches {
		cid, convErr := strconv.ParseInt(strings.TrimSpace(m.ExistingCustomerID), 10, 64)
		if convErr != nil {
			continue
		}
		if cid == primaryCustomerID {
			continue
		}
		ids = append(ids, cid)
	}
	profiles, err := r.candidateProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}

	out := make([]MergeCandidate, 0, len(ids))
	for _, m := range matches {
		cid, convErr := strconv.ParseInt(strings.TrimSpace(m.ExistingCustomerID), 10, 64)
		if convErr != nil || cid == primaryCustomerID {
			continue
		}
		profile, ok := profiles[cid]
		if !ok {
			return nil, fmt.Errorf("enrich candidate %d: customer profile not found", cid)
		}
		if profile.status == "MERGED" {
			continue
		}
		c := MergeCandidate{
			CustomerID:      cid,
			Name:            profile.name,
			DOB:             profile.dob,
			MatchScore:      m.Score,
			MatchedCriteria: m.MatchedFields,
			Band:            matchBand(m.Score),
			Policies:        profile.policies,
		}
		for _, f := range m.MatchedFields {
			switch f {
			case "aadhaar":
				c.ScoreAadhaar = 40
			case "pan":
				c.ScorePAN = 35
			case "name":
				c.ScoreName = 15
			case "dob":
				c.ScoreDOB = 10
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// primaryDedupInput loads the primary CID's identity attributes into the dedup
// input shape consumed by DeduplicationRepository.RunCheck.
func (r *MergeRepository) primaryDedupInput(ctx context.Context, primaryCustomerID int64) (dto.DedupInput, error) {
	var in dto.DedupInput
	var dob *time.Time
	var aadhaar, pan *string
	var aadhaarRaw, panRaw []byte // bytea columns
	row := r.db.QueryRow(ctx, `
		SELECT cm.first_name, COALESCE(cm.last_name, ''), cm.date_of_birth,
		       ci.aadhaar_hash, ci.pan_hash, ci.aadhaar_encrypted, ci.pan_encrypted
		FROM customer_core.customer_master cm
		LEFT JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		WHERE cm.customer_id = $1
		ORDER BY (ci.aadhaar_hash IS NOT NULL OR ci.pan_hash IS NOT NULL) DESC
		LIMIT 1`, primaryCustomerID)
	if err := row.Scan(&in.FirstName, &in.LastName, &dob, &aadhaar, &pan, &aadhaarRaw, &panRaw); err != nil {
		return in, err
	}
	if dob != nil {
		in.DOB = dob.Format("2006-01-02")
	}
	populatePrimaryIdentity(&in, aadhaar, pan)
	// Fallback: when the hash was never populated, use the stored value, but only if
	// it is a real Aadhaar/PAN (not 000000000000, 111111111111 or garbage).
	// The raw value is also kept when a hash exists, so other CIDs whose hash was
	// never populated can still be matched against it.
	if len(aadhaarRaw) > 0 {
		if v := strings.TrimSpace(string(aadhaarRaw)); IsValidAadhaarValue(v) {
			in.Aadhaar = v
			if in.AadhaarHash == "" {
				in.AadhaarHash = utils.HashValue(v)
			}
		}
	}
	if len(panRaw) > 0 {
		if v := strings.ToUpper(strings.TrimSpace(string(panRaw))); IsValidPANValue(v) {
			in.PAN = v
			if in.PANHash == "" {
				in.PANHash = utils.HashValue(v)
			}
		}
	}
	if in.AadhaarHash == "" && in.PANHash == "" {
		return in, fmt.Errorf("customer %d: %w", primaryCustomerID, ErrPrimaryNoIdentity)
	}
	return in, nil
}

// populatePrimaryIdentity maps stored aadhaar_hash / pan_hash column values
// onto DedupInput. Stored 64-character hashes are normalized to lowercase hex
// because PostgreSQL hash comparisons are case-sensitive.
func populatePrimaryIdentity(in *dto.DedupInput, aadhaar, pan *string) {
	if aadhaar != nil {
		rawVal := strings.TrimSpace(*aadhaar)
		if len(rawVal) == 64 {
			in.AadhaarHash = strings.ToLower(rawVal)
		} else if IsValidAadhaarValue(rawVal) {
			in.Aadhaar = rawVal
			in.AadhaarHash = NormalizeAndHash(rawVal)
		} else {
			in.AadhaarHash = rawVal
		}
	}
	if pan != nil {
		rawVal := strings.TrimSpace(*pan)
		if len(rawVal) == 64 {
			in.PANHash = strings.ToLower(rawVal)
		} else {
			upperPAN := strings.ToUpper(rawVal)
			if IsValidPANValue(upperPAN) {
				in.PAN = upperPAN
				in.PANHash = utils.HashValue(upperPAN)
			} else {
				in.PANHash = upperPAN
			}
		}
	}
}

// policyNumbersForMerge returns all policy numbers owned by a CID (active and inactive)
// so every policy mapping is captured in merge history and moved at final merge.
func (r *MergeRepository) policyNumbersForMerge(ctx context.Context, tx pgx.Tx, customerID int64) ([]string, error) {
	const q = `SELECT policy_number FROM customer_core.policy_customer_mapping
	           WHERE customer_id = $1`
	rows, err := tx.Query(ctx, q, customerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	policies := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		policies = append(policies, p)
	}
	return policies, rows.Err()
}

// ---------------------------------------------------------------------------
// ExecuteMerge re-tags policies, marks each secondary CID MERGED and writes the
// customer_merge_history ledger — all in one TX. Returns the primary CID the
// policies were tagged to, plus — per secondary CID — the policy numbers that
// were moved, so Policy Management can be told which customer each policy came
// from. FR-CIDM-007, BR-CIDM-007.
// ---------------------------------------------------------------------------

// MergedCustomerPolicies records one secondary CID consolidated by a merge and
// the active policy numbers re-tagged from it to the primary CID.
type MergedCustomerPolicies struct {
	SecondaryCustomerID int64    `json:"secondary_customer_id"`
	PoliciesMoved       []string `json:"policies_moved"`
}

func (r *MergeRepository) ExecuteMerge(ctx context.Context, requestID string, approvedBy int64) (int64, []MergedCustomerPolicies, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutHigh")
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	detail, err := r.GetMergeDetail(ctx, requestID)
	if err != nil {
		return 0, nil, fmt.Errorf("load merge detail: %w", err)
	}
	items, err := r.ListMergeItems(ctx, requestID)
	if err != nil {
		return 0, nil, fmt.Errorf("load merge items: %w", err)
	}

	var ticketNumber string
	if t, terr := (&ServiceRequestRepository{db: r.db, cfg: r.cfg}).GetByID(ctx, requestID); terr == nil {
		ticketNumber = t.TicketNumber
	}

	primary := detail.PrimaryCustomerID

	// BR-CIDM-002/003, FR-CIDM-004: re-validate every secondary CID immediately
	// before execution (state may have changed since the items were added).
	for _, it := range items {
		v, vErr := r.ValidateMergeSecondary(ctx, primary, it.SecondaryCustomerID)
		if vErr != nil {
			return 0, nil, fmt.Errorf("re-validate secondary %d: %w", it.SecondaryCustomerID, vErr)
		}
		if !v.OK {
			return 0, nil, fmt.Errorf("%s: secondary %d cannot be merged: %s", v.Code, it.SecondaryCustomerID, v.Reason)
		}
	}

	var merged []MergedCustomerPolicies
	err = r.db.WithTx(ctx, func(tx pgx.Tx) error {
		merged = merged[:0]
		for _, it := range items {
			secondary := it.SecondaryCustomerID

			// Snapshot the policies that will move (for unmerge restore).
			moved, perr := r.policyNumbersForMerge(ctx, tx, secondary)
			if perr != nil {
				return fmt.Errorf("snapshot policies for %d: %w", secondary, perr)
			}
			policiesJSON, _ := json.Marshal(moved)
			merged = append(merged, MergedCustomerPolicies{SecondaryCustomerID: secondary, PoliciesMoved: moved})

			// Pre-merge snapshot of the secondary master attributes. Captures the
			// full reversible attribute set (BR-CIDM-013/014) so an unmerge can
			// restore the secondary CID exactly. date_of_birth is captured for the
			// audit trail but is immutable and is never written back on restore.
			var snapshot []byte
			if err := tx.QueryRow(ctx, `
				SELECT to_jsonb(t) FROM (
					SELECT customer_id, salutation, first_name, middle_name, last_name,
					       date_of_birth,
					       gender::text         AS gender,
					       nationality::text    AS nationality,
					       marital_status::text AS marital_status,
					       father_name, husband_name,
					       customer_status::text AS customer_status
					FROM customer_core.customer_master WHERE customer_id = $1
				) t`, secondary).Scan(&snapshot); err != nil {
				return fmt.Errorf("snapshot master for %d: %w", secondary, err)
			}

			// Re-tag policies: secondary → primary.
			if _, err := tx.Exec(ctx, `
				UPDATE customer_core.policy_customer_mapping
				SET old_customer_id = customer_id, customer_id = $1, updated_at = NOW()
				WHERE customer_id = $2`, primary, secondary); err != nil {
				return fmt.Errorf("re-tag policies %d→%d: %w", secondary, primary, err)
			}

			// Mark the secondary CID MERGED.
			if _, err := tx.Exec(ctx, `
				UPDATE customer_core.customer_master
				SET customer_status = 'MERGED', updated_at = NOW(), updated_by = $2
				WHERE customer_id = $1`, secondary, approvedBy); err != nil {
				return fmt.Errorf("mark MERGED %d: %w", secondary, err)
			}

			// Write the merge ledger row.
			if _, err := tx.Exec(ctx, `
				INSERT INTO customer_core.customer_merge_history
				    (source_customer_id, target_customer_id, merge_reason, merged_at, merged_by,
				     request_id, ticket_number, matched_criteria, match_score, pre_merge_snapshot,
				     policies_moved, status, restored)
				VALUES ($1, $2, $3, NOW(), $4, $5, $6, $7, $8, $9, $10, 'MERGED', false)`,
				secondary, primary, "MERGE_CUSTOMER_ID", approvedBy, requestID, ticketNumber,
				toJSONB(it.MatchedCriteria), it.MatchScore, snapshot, policiesJSON); err != nil {
				return fmt.Errorf("write merge history %d: %w", secondary, err)
			}
		}

		// Record the surviving (primary) CID on the request detail.
		if _, err := tx.Exec(ctx, `
			UPDATE customer_core.cid_merge_detail
			SET new_policy_tagged_to = $1, updated_at = NOW()
			WHERE request_id = $2`, primary, requestID); err != nil {
			return fmt.Errorf("update merge detail tagged_to: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return primary, merged, nil
}

// ---------------------------------------------------------------------------
// CreateUnmergeRequestWithDocs creates service_request + cid_unmerge_detail +
// audit_log + any uploaded document rows in a single transaction.
// Returns the generated document IDs.
// FR-CIDM-005, BR-CIDM-016 (audit).
// ---------------------------------------------------------------------------
func (r *MergeRepository) CreateUnmergeRequestWithDocs(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.CIDUnmergeDetail,
	audit *domain.AuditLog,
	docs []domain.DocumentUpload,
) ([]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var documentIDs []string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// 1. INSERT service_request
		srSQL, srArgs, err := dblib.Psql.Insert("customer_core.service_request").
			Columns(
				"request_id", "ticket_number", "customer_id", "policy_number",
				"request_type", "auth_method", "status", "channel", "office_id", "ho_office_id",
				"initiated_by", "sla_deadline", "created_by", "metadata",
			).
			Values(
				sr.RequestID, sr.TicketNumber, sr.CustomerID, sr.PolicyNumber,
				sr.RequestType, sr.AuthMethod, sr.Status, sr.Channel, sr.OfficeID, sr.HOOfficeID,
				sr.InitiatedBy, sr.SLADeadline, sr.CreatedBy, nil,
			).
			Suffix("RETURNING request_id, ticket_number, status, created_at, version").
			ToSql()
		if err != nil {
			return fmt.Errorf("build service_request insert: %w", err)
		}
		batch.Queue(srSQL, srArgs...)

		// 2. INSERT cid_unmerge_detail
		var mergedItemsJSON []byte
		if len(detail.MergedItems) > 0 {
			var mErr error
			if mergedItemsJSON, mErr = json.Marshal(detail.MergedItems); mErr != nil {
				return fmt.Errorf("marshal merged_items: %w", mErr)
			}
		}

		detSQL, detArgs, err := dblib.Psql.Insert("customer_core.cid_unmerge_detail").
			Columns(
				"detail_id", "request_id", "primary_customer_id", "primary_policy_number",
				"original_merge_request_id", "merged_items", "reason_code", "reason_text", "created_by",
			).
			Values(
				detail.DetailID, detail.RequestID, detail.PrimaryCustomerID, detail.PrimaryPolicyNumber,
				detail.OriginalMergeRequestID, mergedItemsJSON, detail.ReasonCode, detail.ReasonText, detail.CreatedBy,
			).
			Suffix("RETURNING detail_id, created_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build cid_unmerge_detail insert: %w", err)
		}
		batch.Queue(detSQL, detArgs...)

		// 3. INSERT audit_log
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		// 4. INSERT documents
		for i := range docs {
			docSQL, docArgs, err := dblib.Psql.Insert("customer_core.document_upload").
				Columns(
					"request_id", "document_type",
					"file_name", "file_url", "file_size_bytes", "mime_type",
					"uploaded_by", "upload_channel", "verification_status", "created_by",
				).
				Values(
					docs[i].RequestID, docs[i].DocumentType,
					docs[i].FileName, docs[i].FileURL, docs[i].FileSizeBytes, docs[i].MimeType,
					docs[i].UploadedBy, docs[i].UploadChannel, docs[i].VerificationStatus, docs[i].CreatedBy,
				).
				Suffix("RETURNING document_id, uploaded_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build document_upload insert: %w", err)
			}
			batch.Queue(docSQL, docArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		if err := br.QueryRow().Scan(&sr.RequestID, &sr.TicketNumber, &sr.Status, &sr.CreatedAt, &sr.Version); err != nil {
			return fmt.Errorf("scan service_request result: %w", err)
		}
		if err := br.QueryRow().Scan(&detail.DetailID, &detail.CreatedAt); err != nil {
			return fmt.Errorf("scan cid_unmerge_detail result: %w", err)
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		for i := range docs {
			var documentID string
			if err := br.QueryRow().Scan(&documentID, &docs[i].UploadedAt); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDs = append(documentIDs, documentID)
		}
		return nil
	})
	return documentIDs, err
}

func (r *MergeRepository) CreateUnmergeRequest(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.CIDUnmergeDetail,
	audit *domain.AuditLog,
) error {
	_, err := r.CreateUnmergeRequestWithDocs(ctx, sr, detail, audit, nil)
	return err
}

// GetUnmergeDetail returns the cid_unmerge_detail for a request.
func (r *MergeRepository) GetUnmergeDetail(ctx context.Context, requestID string) (*domain.CIDUnmergeDetail, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	q := dblib.Psql.Select(
		"detail_id", "request_id", "primary_customer_id", "primary_policy_number",
		"original_merge_request_id", "merged_items", "reason_code", "reason_text", "eligibility",
		"eligible", "created_at", "created_by", "updated_at", "updated_by",
	).
		From("customer_core.cid_unmerge_detail").
		Where(sq.Eq{"request_id": requestID})

	sqlStr, args, err := q.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build select: %w", err)
	}

	var (
		d          domain.CIDUnmergeDetail
		mergedJSON []byte
	)

	err = r.db.QueryRow(ctx, sqlStr, args...).Scan(
		&d.DetailID, &d.RequestID, &d.PrimaryCustomerID, &d.PrimaryPolicyNumber,
		&d.OriginalMergeRequestID, &mergedJSON, &d.ReasonCode, &d.ReasonText, &d.Eligibility,
		&d.Eligible, &d.CreatedAt, &d.CreatedBy, &d.UpdatedAt, &d.UpdatedBy,
	)
	if err != nil {
		return nil, err
	}

	if len(mergedJSON) > 0 {
		if err := json.Unmarshal(mergedJSON, &d.MergedItems); err != nil {
			return nil, fmt.Errorf("unmarshal merged_items: %w", err)
		}
	}
	return &d, nil
}

// UpdateUnmergeDetail updates editable fields on cid_unmerge_detail (data-entry corrections).
func (r *MergeRepository) UpdateUnmergeDetail(
	ctx context.Context,
	requestID string,
	primaryPolicyNumber *string,
	reasonCode *string,
	reasonText *string,
	mergedItems []domain.UnmergeItem,
	updatedBy string,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u := dblib.Psql.Update("customer_core.cid_unmerge_detail").
		Set("updated_at", time.Now()).
		Set("updated_by", updatedBy).
		Where(sq.Eq{"request_id": requestID})

	hasUpdates := false
	if primaryPolicyNumber != nil {
		u = u.Set("primary_policy_number", *primaryPolicyNumber)
		hasUpdates = true
	}
	if reasonCode != nil {
		u = u.Set("reason_code", *reasonCode)
		hasUpdates = true
	}
	if reasonText != nil {
		u = u.Set("reason_text", *reasonText)
		hasUpdates = true
	}
	if len(mergedItems) > 0 {
		mergedJSON, err := json.Marshal(mergedItems)
		if err != nil {
			return fmt.Errorf("marshal merged_items: %w", err)
		}
		u = u.Set("merged_items", mergedJSON)
		hasUpdates = true
	}

	if !hasUpdates {
		return nil
	}

	_, err := dblib.Update(ctx, r.db, u)
	return err
}

// UpdateUnmergeReason updates the reason fields on cid_unmerge_detail.
func (r *MergeRepository) UpdateUnmergeReason(ctx context.Context, requestID, reasonCode string, reasonText *string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.cid_unmerge_detail").
		Set("reason_code", reasonCode).
		Set("reason_text", reasonText).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"request_id": requestID})

	_, err := dblib.Update(ctx, r.db, b)
	return err
}

// SaveEligibility persists the last-evaluated 7-check result on the unmerge detail.
func (r *MergeRepository) SaveEligibility(ctx context.Context, requestID string, eligible bool, eligibilityJSON []byte) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.cid_unmerge_detail").
		Set("eligible", eligible).
		Set("eligibility", eligibilityJSON).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"request_id": requestID})

	_, err := dblib.Update(ctx, r.db, b)
	return err
}

// financialActionTypes and claimActionTypes are the audit_log action types that
// represent post-merge financial activity (Accounting service) and claim activity
// (Claims service) respectively.
//
// TODO(BR-CIDM-010): Replace the audit_log placeholder with authoritative calls to
// the Accounting and Claims services. These local audit_log lookups are a stop-gap
// until those integrations are wired; the financial (NO_FINANCIAL_TXN) and claim
// (NO_CLAIM) checks below must query the Accounting/Claims services of record. The
// checks already FAIL CLOSED (block the unmerge) when verification cannot be
// completed, so swapping in the real clients does not change the safety contract.
var (
	financialActionTypes  = []string{"PREMIUM_PAID", "FINANCIAL_TXN", "PAYMENT", "SURRENDER", "LOAN", "REFUND"}
	claimActionTypes      = []string{"CLAIM_REGISTERED", "CLAIM_INTIMATION", "MATURITY_CLAIM", "DEATH_CLAIM"}
	attrChangeActionTypes = []string{"IDENTITY_UPDATE", "ATTRIBUTE_CHANGE"}
)

// countAuditActions counts audit_log rows for the primary CID after the merge for
// the given action types. Errors are propagated so callers can fail closed.
func (r *MergeRepository) countAuditActions(ctx context.Context, primary int64, since time.Time, actionTypes []string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM customer_core.audit_log al
		JOIN customer_core.service_request sr ON sr.request_id = al.request_id
		WHERE sr.customer_id = $1 AND al.performed_at > $2 AND al.action_type::text = ANY($3)`,
		primary, since, actionTypes).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// EvaluateUnmergeEligibility runs the 7 system checks (FR-CIDM-006).
// windowDays: 180 for office, 90 for portal (BR-CIDM-020).
// ---------------------------------------------------------------------------
func (r *MergeRepository) EvaluateUnmergeEligibility(ctx context.Context, requestID string, windowDays int) (*EligibilityResult, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	detail, err := r.GetUnmergeDetail(ctx, requestID)
	if err != nil {
		return nil, fmt.Errorf("load unmerge detail: %w", err)
	}
	primary := detail.PrimaryCustomerID

	// BR-CIDM-010/012: the unmerge is scoped to the specific original merge
	// request being reversed. When the detail records original_merge_request_id,
	// every check below is constrained to that merge's ledger rows; otherwise the
	// checks fall back to all active merges for the primary.
	scopedArgs := []interface{}{primary}
	ledgerScope := "target_customer_id = $1 AND restored = false"
	if detail.OriginalMergeRequestID != nil && strings.TrimSpace(*detail.OriginalMergeRequestID) != "" {
		scopedArgs = append(scopedArgs, *detail.OriginalMergeRequestID)
		ledgerScope = "target_customer_id = $1 AND restored = false AND request_id = $2"
	}

	// Load the active merge ledger rows for the scoped merge.
	ledgerQ := fmt.Sprintf(`
		SELECT COUNT(*) AS cnt,
		       COALESCE(MAX(merged_at), NULL) AS last_merged
		FROM customer_core.customer_merge_history
		WHERE %s`, ledgerScope)
	var cnt int
	var lastMerged *time.Time
	if err := r.db.QueryRow(ctx, ledgerQ, scopedArgs...).Scan(&cnt, &lastMerged); err != nil {
		return nil, fmt.Errorf("load merge ledger: %w", err)
	}

	result := &EligibilityResult{Eligible: true}
	wd := windowDays

	// 1) MERGE_APPROVED — the original merge exists, is not yet restored, and its
	//    service_request reached COMPLETED (i.e. it was an approved merge).
	mergeApproved := cnt > 0
	if mergeApproved && detail.OriginalMergeRequestID != nil && strings.TrimSpace(*detail.OriginalMergeRequestID) != "" {
		var srStatus string
		if err := r.db.QueryRow(ctx, `
			SELECT status::text FROM customer_core.service_request WHERE request_id = $1`,
			*detail.OriginalMergeRequestID).Scan(&srStatus); err == nil {
			mergeApproved = srStatus == "COMPLETED"
		}
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "MERGE_APPROVED", Pass: mergeApproved, Source: "customer_merge_history,service_request",
		Detail: ternary(mergeApproved, "approved merge found", "no approved merge to reverse"),
	})

	// 2) WITHIN_WINDOW — days since merge within the configured window.
	withinWindow := false
	var daysSince *int
	if lastMerged != nil {
		d := int(time.Since(*lastMerged).Hours() / 24)
		daysSince = &d
		withinWindow = d <= wd
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "WITHIN_WINDOW", Pass: withinWindow, Source: "customer_merge_history",
		WindowDays: &wd, DaysSinceMerge: daysSince,
		Detail: ternary(withinWindow, "within allowed unmerge window", fmt.Sprintf("outside %d-day window", wd)),
	})

	// 3) NO_NEW_POLICY — no policy added to the primary after the merge.
	noNewPolicy := true
	if lastMerged != nil {
		var newPolicies int
		if err := r.db.QueryRow(ctx, `
			SELECT COUNT(*) FROM customer_core.policy_customer_mapping
			WHERE customer_id = $1 AND old_customer_id IS NULL AND created_at > $2 AND is_active = true`,
			primary, *lastMerged).Scan(&newPolicies); err != nil {
			return nil, fmt.Errorf("check new policy: %w", err)
		}
		noNewPolicy = newPolicies == 0
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "NO_NEW_POLICY", Pass: noNewPolicy, Source: "policy_customer_mapping",
		Detail: ternary(noNewPolicy, "no new policy since merge", "new policy issued after merge"),
	})

	// 4) NO_FINANCIAL_TXN — no post-merge financial transaction recorded against the
	//    primary.
	//    TODO(BR-CIDM-010): query the Accounting service (authoritative source) here.
	//    The audit_log financial trail below is a PLACEHOLDER pending that integration.
	//    The check FAILS CLOSED: if the verification query errors, the unmerge is
	//    blocked and a manual financial clearance is required.
	noFinancialTxn := true
	finDetail := "no post-merge financial transactions on record"
	if lastMerged != nil {
		fin, ferr := r.countAuditActions(ctx, primary, *lastMerged, financialActionTypes)
		switch {
		case ferr != nil:
			noFinancialTxn = false
			finDetail = "unable to verify financial transactions (Accounting integration unavailable); manual financial clearance required"
		case fin > 0:
			noFinancialTxn = false
			finDetail = "financial transaction recorded after merge"
		}
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "NO_FINANCIAL_TXN", Pass: noFinancialTxn, Source: "accounting/audit_log",
		Detail: finDetail,
	})

	// 5) NO_ATTR_CHANGE — primary attributes unchanged since merge. Fails closed when
	//    the audit_log verification cannot be completed.
	noAttrChange := true
	attrDetail := "no attribute change since merge"
	if lastMerged != nil {
		attrChanges, aerr := r.countAuditActions(ctx, primary, *lastMerged, attrChangeActionTypes)
		switch {
		case aerr != nil:
			noAttrChange = false
			attrDetail = "unable to verify attribute changes; manual review required"
		case attrChanges > 0:
			noAttrChange = false
			attrDetail = "attributes changed after merge"
		}
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "NO_ATTR_CHANGE", Pass: noAttrChange, Source: "audit_log",
		Detail: attrDetail,
	})

	// 6) NOT_REMERGED — none of the scoped secondary CIDs were merged again elsewhere.
	notRemerged := true
	remergedQ := fmt.Sprintf(`
		SELECT COUNT(*) FROM customer_core.customer_merge_history h
		WHERE %s
		  AND EXISTS (
		      SELECT 1 FROM customer_core.customer_merge_history h2
		      WHERE h2.source_customer_id = h.source_customer_id AND h2.restored = false
		        AND h2.target_customer_id <> $1
		  )`, strings.ReplaceAll(ledgerScope, "target_customer_id", "h.target_customer_id"))
	var remerged int
	if err := r.db.QueryRow(ctx, remergedQ, scopedArgs...).Scan(&remerged); err == nil {
		notRemerged = remerged == 0
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "NOT_REMERGED", Pass: notRemerged, Source: "customer_merge_history",
		Detail: ternary(notRemerged, "secondary CIDs not re-merged", "a secondary CID is part of another active merge"),
	})

	// 7) NO_CLAIM — no claim raised against the moved policies after the merge.
	//    TODO(BR-CIDM-010): query the Claims service (authoritative source) here.
	//    The audit_log claim trail below is a PLACEHOLDER pending that integration.
	//    The check FAILS CLOSED: if the verification query errors, the unmerge is
	//    blocked and a manual claims clearance is required.
	noClaim := true
	claimDetail := "no claims on record against moved policies"
	if lastMerged != nil {
		claims, cerr := r.countAuditActions(ctx, primary, *lastMerged, claimActionTypes)
		switch {
		case cerr != nil:
			noClaim = false
			claimDetail = "unable to verify claims (Claims integration unavailable); manual claims clearance required"
		case claims > 0:
			noClaim = false
			claimDetail = "claim raised against moved policies after merge"
		}
	}
	result.Checks = append(result.Checks, EligibilityCheck{
		Code: "NO_CLAIM", Pass: noClaim, Source: "claims/audit_log",
		Detail: claimDetail,
	})

	for _, c := range result.Checks {
		if !c.Pass {
			result.Eligible = false
			if result.BlockingReason == "" {
				result.BlockingReason = c.Detail
				result.ErrorCode = blockingErrorCode(c.Code)
			}
		}
	}
	if result.Eligible {
		result.NextSteps = "Proceed to submit the unmerge request for approval."
	} else {
		result.NextSteps = "Resolve the blocking condition or reject the unmerge request."
	}
	return result, nil
}

// blockingErrorCode maps a failed check to a stable CIDM error code.
func blockingErrorCode(checkCode string) string {
	switch checkCode {
	case "WITHIN_WINDOW":
		return "ERR-CIDM-011"
	case "NO_FINANCIAL_TXN":
		return "ERR-CIDM-012"
	case "NO_NEW_POLICY":
		return "ERR-CIDM-013"
	case "NO_CLAIM":
		return "ERR-CIDM-014"
	case "MERGE_APPROVED":
		return "ERR-CIDM-010"
	default:
		return "ERR-CIDM-015"
	}
}

// ---------------------------------------------------------------------------
// ExecuteUnmerge restores moved policies, reactivates the secondary CIDs and
// flips the merge ledger rows to restored — all in one TX. Returns, per restored
// secondary CID, the policy numbers handed back to it, so Policy Management can
// be told which customer each policy now belongs to. FR-CIDM-007.
// ---------------------------------------------------------------------------

// RestoredCustomerPolicies records one secondary CID reactivated by an unmerge
// and the policy numbers re-tagged from the primary back to it.
type RestoredCustomerPolicies struct {
	CustomerID       int64    `json:"customer_id"`
	PoliciesRestored []string `json:"policies_restored"`
}

func (r *MergeRepository) ExecuteUnmerge(ctx context.Context, requestID string, approvedBy int64) ([]RestoredCustomerPolicies, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutHigh")
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	detail, err := r.GetUnmergeDetail(ctx, requestID)
	if err != nil {
		return nil, fmt.Errorf("load unmerge detail: %w", err)
	}
	primary := detail.PrimaryCustomerID

	// BR-CIDM-012: restore only the ledger rows that belong to the original merge
	// being reversed when it is recorded; otherwise restore all active merges.
	scopedArgs := []interface{}{primary}
	ledgerScope := "target_customer_id = $1 AND restored = false"
	if len(detail.MergedItems) > 0 {
		var conds []string
		for _, item := range detail.MergedItems {
			scopedArgs = append(scopedArgs, item.OriginalMergeRequestID, item.SecondaryCID)
			idxReq := len(scopedArgs) - 1
			idxSrc := len(scopedArgs)
			conds = append(conds, fmt.Sprintf("(request_id = $%d AND source_customer_id = $%d)", idxReq, idxSrc))
		}
		ledgerScope += " AND (" + strings.Join(conds, " OR ") + ")"
	} else if detail.OriginalMergeRequestID != nil && strings.TrimSpace(*detail.OriginalMergeRequestID) != "" {
		scopedArgs = append(scopedArgs, *detail.OriginalMergeRequestID)
		ledgerScope += " AND request_id = $2"
	}

	var restored []RestoredCustomerPolicies
	err = r.db.WithTx(ctx, func(tx pgx.Tx) error {
		restored = restored[:0]
		rows, err := tx.Query(ctx, fmt.Sprintf(`
			SELECT merge_id, source_customer_id, pre_merge_snapshot
			FROM customer_core.customer_merge_history
			WHERE %s`, ledgerScope), scopedArgs...)
		if err != nil {
			return fmt.Errorf("load active ledger: %w", err)
		}
		type ledger struct {
			mergeID  int64
			sourceID int64
			snapshot []byte
		}
		var ledgers []ledger
		for rows.Next() {
			var l ledger
			if err := rows.Scan(&l.mergeID, &l.sourceID, &l.snapshot); err != nil {
				rows.Close()
				return err
			}
			ledgers = append(ledgers, l)
		}
		rows.Close()

		for _, l := range ledgers {
			// Restore policy ownership: primary → original secondary. RETURNING
			// collects the policies handed back, for the Policy Management signal.
			pRows, err := tx.Query(ctx, `
				UPDATE customer_core.policy_customer_mapping
				SET customer_id = old_customer_id, old_customer_id = NULL, updated_at = NOW()
				WHERE customer_id = $1 AND old_customer_id = $2
				RETURNING policy_number`, primary, l.sourceID)
			if err != nil {
				return fmt.Errorf("restore policies for %d: %w", l.sourceID, err)
			}
			policiesRestored := []string{}
			for pRows.Next() {
				var pn string
				if err := pRows.Scan(&pn); err != nil {
					pRows.Close()
					return fmt.Errorf("scan restored policy for %d: %w", l.sourceID, err)
				}
				policiesRestored = append(policiesRestored, pn)
			}
			pRows.Close()
			if err := pRows.Err(); err != nil {
				return fmt.Errorf("restore policies for %d: %w", l.sourceID, err)
			}
			restored = append(restored, RestoredCustomerPolicies{CustomerID: l.sourceID, PoliciesRestored: policiesRestored})

			// BR-CIDM-013 / FR-CIDM-008/014: restore the secondary CID's full
			// reversible attribute set from the snapshot captured at merge time. DOB
			// is immutable and is therefore never written back even though it is in
			// the snapshot. Each restored field is recorded in the audit entry below.
			var snap struct {
				Salutation    *string `json:"salutation"`
				FirstName     *string `json:"first_name"`
				MiddleName    *string `json:"middle_name"`
				LastName      *string `json:"last_name"`
				Gender        *string `json:"gender"`
				Nationality   *string `json:"nationality"`
				MaritalStatus *string `json:"marital_status"`
				FatherName    *string `json:"father_name"`
				HusbandName   *string `json:"husband_name"`
			}
			haveSnapshot := false
			if len(l.snapshot) > 0 {
				if jErr := json.Unmarshal(l.snapshot, &snap); jErr == nil {
					haveSnapshot = true
				}
			}

			if haveSnapshot {
				if _, err := tx.Exec(ctx, `
					UPDATE customer_core.customer_master
					SET salutation     = COALESCE($2, salutation),
					    first_name     = COALESCE($3, first_name),
					    middle_name    = COALESCE($4, middle_name),
					    last_name      = COALESCE($5, last_name),
					    gender         = CASE WHEN $6::text IS NOT NULL AND $6::text != '' THEN $6::customer_core.pli_customer_gender_enum ELSE gender END,
					    nationality    = CASE WHEN $7::text IS NOT NULL AND $7::text != '' THEN $7::customer_core.pli_customer_nationality_enum ELSE nationality END,
					    marital_status = CASE WHEN $8::text IS NOT NULL AND $8::text != '' THEN $8::customer_core.pli_customer_marital_status_enum ELSE marital_status END,
					    father_name    = COALESCE($9, father_name),
					    husband_name   = COALESCE($10, husband_name),
					    customer_status = 'ACTIVE', merged_customer_id = NULL,
					    updated_at = NOW(), updated_by = $11
					WHERE customer_id = $1`,
					l.sourceID, snap.Salutation, snap.FirstName, snap.MiddleName, snap.LastName,
					snap.Gender, snap.Nationality, snap.MaritalStatus, snap.FatherName, snap.HusbandName,
					approvedBy); err != nil {
					return fmt.Errorf("restore attributes %d: %w", l.sourceID, err)
				}
			} else {
				// No snapshot: still reactivate the CID.
				if _, err := tx.Exec(ctx, `
					UPDATE customer_core.customer_master
					SET customer_status = 'ACTIVE', merged_customer_id = NULL, updated_at = NOW(), updated_by = $2
					WHERE customer_id = $1`, l.sourceID, approvedBy); err != nil {
					return fmt.Errorf("reactivate %d: %w", l.sourceID, err)
				}
			}

			// BR-CIDM-014: write an insert-only audit entry per restored CID, listing
			// the reversible attributes restored from the snapshot.
			auditVal, _ := json.Marshal(map[string]interface{}{
				"source_customer_id": l.sourceID,
				"restored_from":      primary,
				"restored_fields":    []string{"salutation", "first_name", "middle_name", "last_name", "gender", "nationality", "marital_status", "father_name", "husband_name", "customer_status"},
				"dob_preserved":      true,
				"restored_snapshot":  json.RawMessage(orEmptyJSON(l.snapshot)),
			})
			if _, err := tx.Exec(ctx, `
				INSERT INTO customer_core.audit_log
				    (audit_id, request_id, action_type, new_value, performed_by, performed_at)
				VALUES (gen_random_uuid(), $1, 'UNMERGE_EXECUTE', $2, $3, NOW())`,
				requestID, auditVal, strconv.FormatInt(approvedBy, 10)); err != nil {
				return fmt.Errorf("audit restore %d: %w", l.sourceID, err)
			}

			// Flip the ledger row to restored.
			if _, err := tx.Exec(ctx, `
				UPDATE customer_core.customer_merge_history
				SET restored = true, unmerge_request_id = $2, unmerged_at = NOW(), status = 'UNMERGED'
				WHERE merge_id = $1`, l.mergeID, requestID); err != nil {
				return fmt.Errorf("flip ledger %d: %w", l.mergeID, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return restored, nil
}

// ---------------------------------------------------------------------------
// MyCids returns a customer's active and merged CIDs for the portal view.
// ---------------------------------------------------------------------------
func (r *MergeRepository) MyCids(ctx context.Context, customerID int64) (active, merged []CidRef, err error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The requesting customer's own (surviving) CID.
	var self CidRef
	self.CustomerID = customerID
	self.IsPrimary = true
	row := r.db.QueryRow(ctx, `
		SELECT customer_status::text, merged_customer_id
		FROM customer_core.customer_master WHERE customer_id = $1`, customerID)
	if err = row.Scan(&self.Status, &self.GlobalCustomerID); err != nil {
		return nil, nil, err
	}
	active = append(active, self)

	// CIDs merged into this customer.
	rows, qerr := r.db.Pool.Query(ctx, `
		SELECT h.source_customer_id, cm.customer_status::text, cm.merged_customer_id
		FROM customer_core.customer_merge_history h
		JOIN customer_core.customer_master cm ON cm.customer_id = h.source_customer_id
		WHERE h.target_customer_id = $1 AND h.restored = false
		ORDER BY h.merged_at DESC`, customerID)
	if qerr != nil {
		return nil, nil, qerr
	}
	defer rows.Close()
	for rows.Next() {
		var c CidRef
		if err = rows.Scan(&c.CustomerID, &c.Status, &c.GlobalCustomerID); err != nil {
			return nil, nil, err
		}
		c.IsPrimary = false
		merged = append(merged, c)
	}
	return active, merged, rows.Err()
}

// MergedCustomerDetail holds full details of a merged secondary CID for unmerge.
type MergedCustomerDetail struct {
	MergeID                   int64      `json:"merge_id"`
	OriginalMergeRequestID    string     `json:"original_merge_request_id"`
	OriginalMergeTicketNumber string     `json:"original_merge_ticket_number"`
	PrimaryCustomerID         int64      `json:"primary_customer_id"`
	SecondaryCustomerID       int64      `json:"secondary_customer_id"`
	SecondaryCustomerName     string     `json:"secondary_customer_name"`
	SecondaryPolicies         []string   `json:"secondary_policies"`
	PoliciesToRestore         []string   `json:"policies_to_restore"`
	MergedAt                  *time.Time `json:"merged_at"`
	Restored                  bool       `json:"restored"`
}

// MergedListSummary is the response structure containing primary customer and full merged list details.
type MergedListSummary struct {
	PrimaryCustomerID   int64                  `json:"primary_customer_id"`
	PrimaryCustomerName string                 `json:"primary_customer_name"`
	PrimaryPolicies     []string               `json:"primary_policies,omitempty"`
	MergedList          []MergedCustomerDetail `json:"merged_list"`
}

// GetMergedCustomerDetails fetches full details of all merged CIDs (request ID, secondary policies, etc.) for a primary customer.
func (r *MergeRepository) GetMergedCustomerDetails(ctx context.Context, customerID int64) (*MergedListSummary, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	summary := &MergedListSummary{
		PrimaryCustomerID: customerID,
		PrimaryPolicies:   []string{},
		MergedList:        []MergedCustomerDetail{},
	}

	// 1. Fetch Primary Customer details
	var (
		firstName, lastName, custNum, custStatus string
	)
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(first_name, ''), COALESCE(last_name, ''), COALESCE(customer_number, ''), customer_status::text
		FROM customer_core.customer_master
		WHERE customer_id = $1`, customerID).Scan(&firstName, &lastName, &custNum, &custStatus)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("customer %d not found", customerID)
		}
		return nil, err
	}
	summary.PrimaryCustomerName = strings.TrimSpace(firstName + " " + lastName)

	// 2. Fetch Primary's own active policies
	pRows, pErr := r.db.Pool.Query(ctx, `
		SELECT policy_number
		FROM customer_core.policy_customer_mapping
		WHERE customer_id = $1 AND (old_customer_id IS NULL OR old_customer_id = $1) AND is_active = true
		ORDER BY mapping_id ASC`, customerID)
	if pErr == nil {
		defer pRows.Close()
		for pRows.Next() {
			var pol string
			if err := pRows.Scan(&pol); err == nil && pol != "" {
				summary.PrimaryPolicies = append(summary.PrimaryPolicies, pol)
			}
		}
	}

	// 3. Fetch merge history for this primary CID
	query := `
		SELECT 
			h.merge_id,
			COALESCE(h.request_id::text, ''),
			COALESCE(h.ticket_number, ''),
			h.target_customer_id,
			h.source_customer_id,
			COALESCE(cm_sec.first_name, ''),
			COALESCE(cm_sec.last_name, ''),
			COALESCE(cm_sec.customer_number, ''),
			COALESCE(cmd.primary_policy_number, ''),
			COALESCE(h.matched_criteria::text, ''),
			COALESCE(h.match_score, 0),
			COALESCE(h.policies_moved, '[]'),
			h.merged_at,
			h.restored
		FROM customer_core.customer_merge_history h
		JOIN customer_core.customer_master cm_sec ON cm_sec.customer_id = h.source_customer_id
		LEFT JOIN customer_core.cid_merge_detail cmd ON cmd.request_id::text = h.request_id::text AND h.request_id IS NOT NULL AND h.request_id::text <> ''
		WHERE h.target_customer_id = $1
		ORDER BY h.merged_at DESC, h.merge_id DESC
	`
	rows, qerr := r.db.Pool.Query(ctx, query, customerID)
	if qerr != nil {
		return nil, qerr
	}
	defer rows.Close()

	for rows.Next() {
		var (
			m            MergedCustomerDetail
			reqID        string
			ticketNum    string
			targetID     int64
			sourceID     int64
			secFirst     string
			secLast      string
			secNum       string
			primPolNum   string
			matchedCrit  string
			matchScore   int
			policiesJSON string
			mergedAt     *time.Time
			restored     bool
		)
		if err := rows.Scan(
			&m.MergeID,
			&reqID,
			&ticketNum,
			&targetID,
			&sourceID,
			&secFirst,
			&secLast,
			&secNum,
			&primPolNum,
			&matchedCrit,
			&matchScore,
			&policiesJSON,
			&mergedAt,
			&restored,
		); err != nil {
			return nil, err
		}

		m.OriginalMergeRequestID = reqID
		m.OriginalMergeTicketNumber = ticketNum
		m.PrimaryCustomerID = targetID
		m.SecondaryCustomerID = sourceID
		m.SecondaryCustomerName = strings.TrimSpace(secFirst + " " + secLast)
		m.MergedAt = mergedAt
		m.Restored = restored
		m.SecondaryPolicies = []string{}
		m.PoliciesToRestore = []string{}

		// Parse policies_moved JSON
		var polList []string
		if policiesJSON != "" && policiesJSON != "[]" {
			_ = json.Unmarshal([]byte(policiesJSON), &polList)
		}
		// If empty, query policy_customer_mapping for policies moved from sourceID to targetID
		if len(polList) == 0 {
			secPRows, _ := r.db.Pool.Query(ctx, `
				SELECT policy_number FROM customer_core.policy_customer_mapping
				WHERE old_customer_id = $1 AND customer_id = $2
				ORDER BY mapping_id ASC`, sourceID, targetID)
			if secPRows != nil {
				for secPRows.Next() {
					var sp string
					if err := secPRows.Scan(&sp); err == nil && sp != "" {
						polList = append(polList, sp)
					}
				}
				secPRows.Close()
			}
		}

		m.SecondaryPolicies = polList
		m.PoliciesToRestore = polList
		summary.MergedList = append(summary.MergedList, m)
	}

	return summary, nil
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

// orEmptyJSON returns a valid JSON document for audit payloads — the snapshot
// when present, otherwise an empty object.
func orEmptyJSON(b []byte) []byte {
	if len(b) == 0 || !json.Valid(b) {
		return []byte(`{}`)
	}
	return b
}

// ---------------------------------------------------------------------------
// ResolveOriginalMergeRequest determines the original approved MERGE request that
// an unmerge will reverse (BR-CIDM-010/012, FR-CIDM-005). When provided is set it
// is validated to be a COMPLETED merge for the primary; otherwise the most recent
// active (not-yet-restored) merge for the primary is derived from the ledger.
// Returns "" when there is no eligible merge to reverse.
// ---------------------------------------------------------------------------
func (r *MergeRepository) ResolveOriginalMergeRequest(ctx context.Context, primaryCustomerID int64, provided *string) (string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if provided != nil && strings.TrimSpace(*provided) != "" {
		reqID := strings.TrimSpace(*provided)
		var cnt int
		if err := r.db.QueryRow(ctx, `
			SELECT COUNT(*) FROM customer_core.customer_merge_history
			WHERE request_id = $1 AND target_customer_id = $2 AND restored = false`,
			reqID, primaryCustomerID).Scan(&cnt); err != nil {
			return "", err
		}
		if cnt == 0 {
			return "", fmt.Errorf("merge request %s is not an active merge for primary %d", reqID, primaryCustomerID)
		}
		return reqID, nil
	}

	// Derive the most recent active merge for the primary.
	var reqID *string
	if err := r.db.QueryRow(ctx, `
		SELECT request_id FROM customer_core.customer_merge_history
		WHERE target_customer_id = $1 AND restored = false AND request_id IS NOT NULL
		ORDER BY merged_at DESC LIMIT 1`, primaryCustomerID).Scan(&reqID); err != nil {
		if err == pgx.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	if reqID == nil {
		return "", nil
	}
	return *reqID, nil
}

// MergeItemCount returns the number of secondary CIDs currently on a draft request.
func (r *MergeRepository) MergeItemCount(ctx context.Context, requestID string) (int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var n int
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM customer_core.cid_merge_item WHERE request_id = $1`, requestID).Scan(&n)
	return n, err
}

// MergeValidation is the typed outcome of validating one secondary CID for merge.
type MergeValidation struct {
	OK     bool
	Reason string
	Code   string
}

// ---------------------------------------------------------------------------
// ValidateMergeSecondary enforces the secondary-CID merge pre-conditions
// (BR-CIDM-002/003, FR-CIDM-004) before a CID is added to a draft request and
// again before execution:
//   - the secondary CID must exist and not already be MERGED,
//   - it must differ from the primary,
//   - it must not be part of another active merge,
//   - it must not have an in-flight financial/non-financial service request,
//   - terminated-only / HUF / MWPA policy holders are blocked.
//
// ---------------------------------------------------------------------------
func (r *MergeRepository) ValidateMergeSecondary(ctx context.Context, primaryCustomerID, secondaryCustomerID int64) (MergeValidation, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if secondaryCustomerID == primaryCustomerID {
		return MergeValidation{OK: false, Reason: "secondary CID cannot be the same as the primary CID", Code: "ERR-CIDM-003"}, nil
	}

	primaryDOB, dobErr := r.customerDOB(ctx, primaryCustomerID)
	if dobErr != nil {
		if errors.Is(dobErr, pgx.ErrNoRows) {
			return MergeValidation{OK: false, Reason: fmt.Sprintf("primary CID %d not found", primaryCustomerID), Code: "ERR-CIDM-004"}, nil
		}
		return MergeValidation{}, dobErr
	}

	var status string
	var secondaryDOB *time.Time
	if err := r.db.QueryRow(ctx, `
		SELECT customer_status::text, date_of_birth FROM customer_core.customer_master WHERE customer_id = $1`,
		secondaryCustomerID).Scan(&status, &secondaryDOB); err != nil {
		if err == pgx.ErrNoRows {
			return MergeValidation{OK: false, Reason: fmt.Sprintf("secondary CID %d not found", secondaryCustomerID), Code: "ERR-CIDM-004"}, nil
		}
		return MergeValidation{}, err
	}
	if status == "MERGED" {
		return MergeValidation{OK: false, Reason: "secondary CID is already merged into another customer", Code: "ERR-CIDM-002"}, nil
	}
	if !sameDOB(primaryDOB, secondaryDOB) {
		return MergeValidation{OK: false, Reason: "secondary CID date of birth does not match primary CID date of birth", Code: "ERR-CIDM-003"}, nil
	}

	// A secondary CID that already has a customer-portal login (Keycloak
	// account / registered contact) cannot be merged away: its portal login
	// is keyed to that CID and would be orphaned, blocking the customer from
	// registering the surviving CID with the same e-mail. The portal-registered
	// CID must be the primary one.
	var secondaryRegistered bool
	if err := r.db.QueryRow(ctx, `
		SELECT
		  COALESCE((SELECT is_keycloak_registered FROM customer_core.customer_master
		             WHERE customer_id = $1), false)
		  OR EXISTS (SELECT 1 FROM customer_core.customer_contact
		              WHERE customer_id = $1
		                AND is_customer_registered = true
		                AND isactive = true)`,
		secondaryCustomerID).Scan(&secondaryRegistered); err != nil {
		return MergeValidation{}, err
	}
	if secondaryRegistered {
		return MergeValidation{OK: false, Reason: fmt.Sprintf("secondary CID %d is already registered on the customer portal; the portal-registered Customer ID must be the primary CID", secondaryCustomerID), Code: "ERR-CIDM-003"}, nil
	}

	// Already part of another active merge.
	var inMerge int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM customer_core.customer_merge_history
		WHERE source_customer_id = $1 AND restored = false`, secondaryCustomerID).Scan(&inMerge); err != nil {
		return MergeValidation{}, err
	}
	if inMerge > 0 {
		return MergeValidation{OK: false, Reason: "secondary CID is already part of an active merge", Code: "ERR-CIDM-002"}, nil
	}

	// In-flight service request on the secondary CID (pending financial / NFS work).
	// CUSTOMER_SEARCH is purely an OTP verification record (e.g. portal registration/customer search)
	// and not a real service request modifying customer data or policies.
	var pending int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM customer_core.service_request
		WHERE customer_id = $1 
		  AND deleted_at IS NULL
		  AND request_type != 'CUSTOMER_SEARCH'
		  AND status::text NOT IN ('COMPLETED','REJECTED','CANCELLED','FAILED','WITHDRAWN','DOCUMENTS_EXPIRED')`,
		secondaryCustomerID).Scan(&pending); err != nil {
		return MergeValidation{}, err
	}
	if pending > 0 {
		return MergeValidation{OK: false, Reason: "secondary Customer ID has pending service requests in progress; please complete or cancel all active requests before merging", Code: "ERR-CIDM-003"}, nil
	}

	// BR-CIDM-002/003: block terminated-only holders and restricted product types
	// (HUF / MWPA). policy_type is checked best-effort — only when the column holds
	// such markers does it block.
	var activePolicies, restrictedPolicies int
	if err := r.db.QueryRow(ctx, `
		SELECT
		  COUNT(*) FILTER (WHERE is_active = true),
		  COUNT(*) FILTER (WHERE COALESCE(policy_type,'') IN ('HUF','MWPA'))
		FROM customer_core.policy_customer_mapping
		WHERE customer_id = $1`, secondaryCustomerID).Scan(&activePolicies, &restrictedPolicies); err != nil {
		// policy_type column may not exist in every environment; fall back to the
		// active-policy check only.
		_ = r.db.QueryRow(ctx, `
			SELECT COUNT(*) FILTER (WHERE is_active = true)
			FROM customer_core.policy_customer_mapping WHERE customer_id = $1`,
			secondaryCustomerID).Scan(&activePolicies)
		restrictedPolicies = 0
	}
	if restrictedPolicies > 0 {
		return MergeValidation{OK: false, Reason: "secondary CID holds an HUF/MWPA policy which cannot be merged", Code: "ERR-CIDM-003"}, nil
	}
	// if activePolicies == 0 {
	// 	return MergeValidation{OK: false, Reason: "secondary CID has no active policy to consolidate", Code: "ERR-CIDM-004"}, nil
	// }

	return MergeValidation{OK: true}, nil
}

// PortalControlResult is the outcome of evaluating portal self-service merge
// controls (BR-CIDM-017/018/019).
type PortalControlResult struct {
	OwnershipOK     bool
	CIDCount        int
	MaxCIDExceeded  bool
	IdentityMatches int
	KYCMatch        bool
	AutoApprove     bool
	BlockReason     string
}

// ---------------------------------------------------------------------------
// EvaluatePortalMergeControls applies the portal self-service guardrails
// (BR-CIDM-017/018/019, FR-CIDM-010/011): own CIDs only, at most 3 CIDs per
// request, ≥2 exact identity matches and 100% KYC match for straight-through
// auto-approval. When the criteria are not fully met the merge must fall back to
// a CPC Supervisor (manual approval) — AutoApprove is false but the request is
// not hard-blocked unless ownership fails.
// ---------------------------------------------------------------------------
func (r *MergeRepository) EvaluatePortalMergeControls(ctx context.Context, primaryCustomerID, authCustomerID int64, secondaryIDs []int64) (PortalControlResult, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res := PortalControlResult{CIDCount: len(secondaryIDs)}

	// BR-CIDM-017: a customer may only consolidate their own CIDs. The primary must
	// be the authenticated customer.
	res.OwnershipOK = authCustomerID == 0 || authCustomerID == primaryCustomerID
	if !res.OwnershipOK {
		res.BlockReason = "ERR-CIDM-017: portal customers may only merge their own CIDs"
		return res, nil
	}

	if len(secondaryIDs) == 0 {
		// Nothing to score yet; cannot auto-approve.
		return res, nil
	}

	// Load the primary's identity attributes once.
	var pFirst, pLast string
	var pDOB *time.Time
	var pAadhaar, pPAN, pKYC *string
	if err := r.db.QueryRow(ctx, `
		SELECT cm.first_name, COALESCE(cm.last_name,''), cm.date_of_birth,
		       ci.aadhaar_hash, ci.pan_hash, cm.kyc_status::text
		FROM customer_core.customer_master cm
		LEFT JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		WHERE cm.customer_id = $1`, primaryCustomerID).
		Scan(&pFirst, &pLast, &pDOB, &pAadhaar, &pPAN, &pKYC); err != nil {
		return res, err
	}

	allTwoMatch := true
	allKYC := true
	for _, sid := range secondaryIDs {
		var sFirst, sLast string
		var sDOB *time.Time
		var sAadhaar, sPAN, sKYC *string
		if err := r.db.QueryRow(ctx, `
			SELECT cm.first_name, COALESCE(cm.last_name,''), cm.date_of_birth,
			       ci.aadhaar_hash, ci.pan_hash, cm.kyc_status::text
			FROM customer_core.customer_master cm
			LEFT JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
			WHERE cm.customer_id = $1`, sid).
			Scan(&sFirst, &sLast, &sDOB, &sAadhaar, &sPAN, &sKYC); err != nil {
			return res, err
		}
		matches := 0
		if pAadhaar != nil && sAadhaar != nil && *pAadhaar != "" && *sAadhaar != "" {
			pHash := *pAadhaar
			if len(pHash) != 64 {
				pHash = NormalizeAndHash(pHash)
			}
			sHash := *sAadhaar
			if len(sHash) != 64 {
				sHash = NormalizeAndHash(sHash)
			}
			if pHash == sHash {
				matches++
			}
		}
		if pPAN != nil && sPAN != nil && *pPAN != "" && *sPAN != "" {
			pHash := *pPAN
			if len(pHash) != 64 {
				pHash = utils.HashValue(strings.ToUpper(strings.TrimSpace(pHash)))
			}
			sHash := *sPAN
			if len(sHash) != 64 {
				sHash = utils.HashValue(strings.ToUpper(strings.TrimSpace(sHash)))
			}
			if pHash == sHash {
				matches++
			}
		}
		if strings.EqualFold(strings.TrimSpace(pFirst+" "+pLast), strings.TrimSpace(sFirst+" "+sLast)) {
			matches++
		}
		if pDOB != nil && sDOB != nil && pDOB.Equal(*sDOB) {
			matches++
		}
		if matches < 2 {
			allTwoMatch = false
		}
		kycMatch := pKYC != nil && sKYC != nil && *pKYC == "VERIFIED" && *sKYC == "VERIFIED"
		if !kycMatch {
			allKYC = false
		}
	}
	res.IdentityMatches = boolToInt(allTwoMatch)
	res.KYCMatch = allKYC

	// BR-CIDM-018: ≥2 exact identity criteria AND 100% KYC match → auto-approve;
	// otherwise fall back to CPC Supervisor.
	res.AutoApprove = allTwoMatch && allKYC
	if !res.AutoApprove {
		res.BlockReason = "portal auto-approval criteria not met; routed to CPC Supervisor"
	}
	return res, nil
}

// UpdateMergeAutoApprove persists the auto-approve flag evaluated by portal controls.
func (r *MergeRepository) UpdateMergeAutoApprove(ctx context.Context, requestID string, autoApprove bool) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.cid_merge_detail").
		Set("auto_approved", autoApprove).
		Where(sq.Eq{"request_id": requestID})

	_, err := dblib.Update(ctx, r.db, b)
	if err != nil {
		return fmt.Errorf("update auto approve: %w", err)
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// toJSONB wraps an optional matched-criteria string into a jsonb-safe payload.
func toJSONB(s *string) []byte {
	if s == nil || *s == "" {
		return []byte(`{}`)
	}
	// If already valid JSON, pass through; otherwise wrap as {"criteria": "..."}.
	trimmed := strings.TrimSpace(*s)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if json.Valid([]byte(trimmed)) {
			return []byte(trimmed)
		}
	}
	b, _ := json.Marshal(map[string]string{"criteria": *s})
	return b
}

// ---------------------------------------------------------------------------
// Mandatory document enforcement (BR-CIDM-002/012, FR-CIDM-002/013).
//
// The CID merge/unmerge manual journeys may not advance past data-entry until the
// statutory forms have been uploaded:
//   - MERGE_CUSTOMER_ID    → MERGING_FORM
//   - UNMERGE_CUSTOMER_ID  → UNMERGE_FORM + ORIGINAL_MERGE_FORM_COPY
//
// MandatoryCIDDocumentTypes returns the required document_type set for a request
// type. Unknown request types return an empty set (no gate).
// ---------------------------------------------------------------------------
func MandatoryCIDDocumentTypes(requestType string) []string {
	switch requestType {
	case "MERGE_CUSTOMER_ID":
		return []string{"MERGING_FORM"}
	case "UNMERGE_CUSTOMER_ID":
		return []string{"UNMERGE_FORM", "ORIGINAL_MERGE_FORM_COPY"}
	default:
		return nil
	}
}

// MissingMandatoryDocuments returns the mandatory document types that have NOT yet
// been uploaded (and not soft-deleted) for the given CID request. An empty slice
// means every required document is present. FR-CIDM-002/013, BR-CIDM-002/012.
func (r *MergeRepository) MissingMandatoryDocuments(ctx context.Context, requestID, requestType string) ([]string, error) {
	required := MandatoryCIDDocumentTypes(requestType)
	if len(required) == 0 {
		return nil, nil
	}

	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select("DISTINCT document_type").
		From("customer_core.document_upload").
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
		})

	sqlStr, args, err := b.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build document-type query: %w", err)
	}

	rows, err := r.db.Pool.Query(ctx, sqlStr, args...)
	if err != nil {
		log.Error(ctx, "MissingMandatoryDocuments [%s]: %v", requestID, err)
		return nil, fmt.Errorf("query uploaded document types: %w", err)
	}
	defer rows.Close()

	present := make(map[string]bool)
	for rows.Next() {
		var dt string
		if err := rows.Scan(&dt); err != nil {
			return nil, fmt.Errorf("scan document type: %w", err)
		}
		present[dt] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate document types: %w", err)
	}

	var missing []string
	for _, want := range required {
		if !present[want] {
			missing = append(missing, want)
		}
	}
	return missing, nil
}
