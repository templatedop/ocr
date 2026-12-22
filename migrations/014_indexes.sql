-- Migration: 014_indexes.sql
-- Purpose: Create all indexes for performance optimization
-- References: BRD Section 4.3 (Index Strategy)

-- Enable pg_trgm extension for trigram similarity search
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- ==========================================
-- customer_master indexes
-- ==========================================

-- Unique constraints (already created with table, but listed here for reference)
-- UNIQUE: customer_id, customer_number

-- B-tree indexes for exact lookups and deduplication
CREATE INDEX IF NOT EXISTS idx_customer_aadhaar_masked 
    ON customer_master(aadhaar_masked) 
    WHERE aadhaar_masked IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_customer_pan_number 
    ON customer_master(pan_number) 
    WHERE pan_number IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_customer_eia_id 
    ON customer_master(eia_id) 
    WHERE eia_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_customer_gcif_id 
    ON customer_master(gcif_id) 
    WHERE gcif_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_customer_dob 
    ON customer_master(dob);

-- GIN trigram index for full-text search on name fields
CREATE INDEX IF NOT EXISTS idx_customer_search_gin 
    ON customer_master 
    USING gin (
        (first_name || ' ' || COALESCE(middle_name, '') || ' ' || COALESCE(last_name, '')) gin_trgm_ops
    );

-- Composite index for status filtering
CREATE INDEX IF NOT EXISTS idx_customer_status_created 
    ON customer_master(status, created_at DESC);

-- ==========================================
-- customer_address indexes
-- ==========================================

-- Composite index for active address lookup
CREATE INDEX IF NOT EXISTS idx_address_customer_active 
    ON customer_address(customer_id, is_active, address_type);

-- Index for address version queries
CREATE INDEX IF NOT EXISTS idx_address_customer_version 
    ON customer_address(customer_id, version DESC);

-- Index for pincode-based searches
CREATE INDEX IF NOT EXISTS idx_address_pincode 
    ON customer_address(pincode);

-- ==========================================
-- customer_contact indexes
-- ==========================================

-- Composite index for primary contact lookup
CREATE INDEX IF NOT EXISTS idx_contact_customer_primary 
    ON customer_contact(customer_id, contact_type, is_primary);

-- Index for contact value search (mobile/email lookup)
CREATE INDEX IF NOT EXISTS idx_contact_value 
    ON customer_contact(contact_value);

-- ==========================================
-- customer_employment indexes
-- ==========================================

-- Index for customer employment lookup
CREATE INDEX IF NOT EXISTS idx_employment_customer 
    ON customer_employment(customer_id) 
    WHERE is_active = true;

-- Index for PAO/DDO code lookup (for government employees)
CREATE INDEX IF NOT EXISTS idx_employment_pao_ddo 
    ON customer_employment(pao_ddo_code) 
    WHERE pao_ddo_code IS NOT NULL;

-- ==========================================
-- customer_bank_account indexes
-- ==========================================

-- Composite index for bank account purpose lookup
CREATE INDEX IF NOT EXISTS idx_bank_customer_purpose 
    ON customer_bank_account(customer_id, purpose, is_active);

-- Index for IFSC code lookup
CREATE INDEX IF NOT EXISTS idx_bank_ifsc 
    ON customer_bank_account(ifsc_code);

-- ==========================================
-- customer_payment_instrument indexes
-- ==========================================

-- Index for payment instrument by customer
CREATE INDEX IF NOT EXISTS idx_instrument_customer 
    ON customer_payment_instrument(customer_id, status);

-- Index for bank account instruments
CREATE INDEX IF NOT EXISTS idx_instrument_bank_account 
    ON customer_payment_instrument(bank_account_id);

-- ==========================================
-- customer_preference indexes
-- ==========================================

-- Unique constraint already covers (customer_id, preference_key)
-- Additional index for preference key lookup across customers
CREATE INDEX IF NOT EXISTS idx_preference_key 
    ON customer_preference(preference_key);

-- ==========================================
-- customer_role indexes
-- ==========================================

-- Composite index for role lookup by customer and policy
CREATE INDEX IF NOT EXISTS idx_role_customer_policy_role 
    ON customer_role(customer_id, policy_id, role_type);

-- Index for policy-based role lookup
CREATE INDEX IF NOT EXISTS idx_role_policy 
    ON customer_role(policy_id, is_active);

-- Index for role type queries
CREATE INDEX IF NOT EXISTS idx_role_type_active 
    ON customer_role(role_type, is_active);

-- ==========================================
-- deduplication_result indexes
-- ==========================================

-- Index for deduplication event lookup
-- UNIQUE constraint already covers event_id

-- Index for matched customer lookup
CREATE INDEX IF NOT EXISTS idx_dedup_matched_customer 
    ON deduplication_result(matched_customer_id) 
    WHERE matched_customer_id IS NOT NULL;

-- Index for recommendation analysis
CREATE INDEX IF NOT EXISTS idx_dedup_recommendation 
    ON deduplication_result(recommendation, created_at DESC);

-- ==========================================
-- pincode_state_mapping indexes
-- ==========================================

-- UNIQUE constraint already covers pincode
-- Additional index for state lookup
CREATE INDEX IF NOT EXISTS idx_pincode_state 
    ON pincode_state_mapping(state) 
    WHERE is_active = true;

-- ==========================================
-- Performance notes
-- ==========================================
-- 1. GIN trigram index enables fast fuzzy name search (similarity ≥ 0.6)
-- 2. Partial indexes (WHERE clause) reduce index size for nullable/filtered columns
-- 3. Composite indexes support multi-column queries efficiently
-- 4. All foreign key columns are indexed for join performance
