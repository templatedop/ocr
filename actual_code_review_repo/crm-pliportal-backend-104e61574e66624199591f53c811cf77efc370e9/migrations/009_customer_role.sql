-- Migration: 009_customer_role.sql
-- Purpose: Customer role assignments across policies (policyholder, nominee, etc.)
-- References: FR-CUST-011, FR-CUST-023

CREATE TABLE IF NOT EXISTS customer_role (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Role assignment
    role_type VARCHAR(30) NOT NULL CHECK (role_type IN (
        'POLICYHOLDER',
        'LIFE_ASSURED',
        'NOMINEE',
        'ASSIGNEE',
        'APPOINTEE',
        'PREMIUM_PAYER',
        'PROPOSER',
        'TRUSTEE',
        'KARTA',
        'CO_PARCENER'
    )),
    policy_id UUID NOT NULL,
    
    -- Lifecycle
    effective_from DATE NOT NULL,
    effective_to DATE,
    is_active BOOLEAN NOT NULL DEFAULT true,
    
    -- Role-specific fields
    relationship VARCHAR(30) CHECK (relationship IN (
        'SELF', 'SPOUSE', 'PARENT', 'CHILD', 'SIBLING', 'OTHER', NULL
    )),
    share_percentage DECIMAL(5,2) CHECK (share_percentage >= 0 AND share_percentage <= 100),
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_role IS 'Customer role assignments per policy - a customer can have multiple roles across multiple policies';
COMMENT ON COLUMN customer_role.policy_id IS 'Reference to policy (UUID) - not FK as policy is in different service DB';
COMMENT ON COLUMN customer_role.share_percentage IS 'For NOMINEE role - sum of all nominee shares for a policy must equal 100';
COMMENT ON COLUMN customer_role.relationship IS 'Required for NOMINEE role - relationship to life assured';
