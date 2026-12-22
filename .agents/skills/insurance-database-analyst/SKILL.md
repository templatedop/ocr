---
name: Insurance Database Analyst
description: PostgreSQL database schema design for insurance microservices with DDL scripts, indexing strategies, partitioning, and PostgreSQL-specific optimizations
---

# Insurance Database Analyst Skill

## Purpose
Design comprehensive PostgreSQL database schemas for insurance microservices, creating DDL scripts, entity relationship diagrams, normalization, indexing strategies, partitioning plans, and leveraging PostgreSQL-specific features.

## When to Use
- Designing database schemas from entity models
- Creating DDL scripts (CREATE TABLE, INDEX, CONSTRAINT)
- Optimizing database performance
- Planning partitioning strategies
- Leveraging PostgreSQL advanced features (JSONB, arrays, full-text search)
- Migration script generation

## Key Capabilities

### 1. Schema Design
- Normalized schemas (3NF)
- Foreign key relationships
- Check constraints
- Unique constraints
- Default values
- Audit columns (created_at, updated_at, deleted_at)

### 2. PostgreSQL-Specific Features
- **JSONB**: Flexible data storage
- **Arrays**: Multi-valued attributes
- **ENUM types**: Type-safe enumerations
- **Full-text search**: Built-in search capabilities
- **Materialized views**: Pre-computed aggregations
- **CTEs & Window functions**: Complex queries
- **Triggers**: Automated actions
- **Partitioning**: Table partitioning by date/hash

### 3. Indexing Strategy
- B-tree indexes (default, most queries)
- GIN indexes (JSONB, arrays, full-text search)
- GiST indexes (geometric data)
- Partial indexes (filtered)
- Unique indexes
- Composite indexes

### 4. Performance Optimization
- Connection pooling
- Read replicas
- Query optimization
- EXPLAIN ANALYZE
- Vacuum strategies

## Output Format

### DDL Script

```sql
-- ============================================
-- Insurance Policy Service Database Schema
-- Database: policy_db
-- PostgreSQL Version: 14+
-- ============================================

-- Enable extensions
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS "pg_trgm"; -- For similarity search

-- ============================================
-- ENUM Types
-- ============================================

CREATE TYPE policy_type AS ENUM (
    'TERM_LIFE',
    'ENDOWMENT',
    'WHOLE_LIFE',
    'ULIP',
    'HEALTH'
);

CREATE TYPE policy_status AS ENUM (
    'QUOTE',
    'ISSUED',
    'ACTIVE',
    'LAPSED',
    'SURRENDERED',
    'MATURED',
    'CANCELLED'
);

CREATE TYPE premium_mode AS ENUM (
    'ANNUAL',
    'SEMI_ANNUAL',
    'QUARTERLY',
    'MONTHLY'
);

CREATE TYPE rider_type AS ENUM (
    'ACCIDENTAL_DEATH',
    'CRITICAL_ILLNESS',
    'WAIVER_OF_PREMIUM',
    'HOSPITAL_CASH',
    'INCOME_BENEFIT'
);

-- ============================================
-- Tables
-- ============================================

-- Customers table
CREATE TABLE customers (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    customer_number VARCHAR(20) UNIQUE NOT NULL,
    first_name VARCHAR(100) NOT NULL,
    last_name VARCHAR(100) NOT NULL,
    date_of_birth DATE NOT NULL,
    gender VARCHAR(10),
    email VARCHAR(255) UNIQUE NOT NULL,
    phone VARCHAR(20),
    address JSONB, -- Flexible address structure
    kyc_status VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    kyc_verified_at TIMESTAMP WITH TIME ZONE,
    metadata JSONB, -- Additional flexible data
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMP WITH TIME ZONE, -- Soft delete
    version INTEGER NOT NULL DEFAULT 1, -- Optimistic locking
    
    CONSTRAINT chk_email_format CHECK (email ~* '^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$'),
    CONSTRAINT chk_dob_valid CHECK (date_of_birth < CURRENT_DATE),
    CONSTRAINT chk_age_range CHECK (EXTRACT(YEAR FROM AGE(date_of_birth)) BETWEEN 18 AND 100)
);

-- Policies table (partitioned by created_at)
CREATE TABLE policies (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    policy_number VARCHAR(20) UNIQUE NOT NULL,
    policy_type policy_type NOT NULL,
    customer_id UUID NOT NULL REFERENCES customers(id),
    sum_assured NUMERIC(15, 2) NOT NULL,
    term_years INTEGER NOT NULL,
    premium_mode premium_mode NOT NULL,
    annual_premium NUMERIC(12, 2) NOT NULL,
    status policy_status NOT NULL DEFAULT 'QUOTE',
    issue_date DATE,
    maturity_date DATE,
    last_premium_date DATE,
    next_premium_due_date DATE,
    grace_period_days INTEGER DEFAULT 30,
    surrender_value NUMERIC(12, 2),
    policy_document_url TEXT,
    underwriting_notes JSONB,
    metadata JSONB,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMP WITH TIME ZONE,
    version INTEGER NOT NULL DEFAULT 1,
    
    CONSTRAINT chk_sum_assured_range CHECK (sum_assured BETWEEN 100000 AND 50000000),
    CONSTRAINT chk_term_years_range CHECK (term_years BETWEEN 5 AND 40),
    CONSTRAINT chk_annual_premium_positive CHECK (annual_premium > 0),
    CONSTRAINT chk_maturity_after_issue CHECK (maturity_date IS NULL OR maturity_date > issue_date),
    CONSTRAINT chk_status_transition CHECK (
        (status = 'QUOTE' AND issue_date IS NULL) OR
        (status != 'QUOTE' AND issue_date IS NOT NULL)
    )
) PARTITION BY RANGE (created_at);

-- Partitions for policies (example: yearly partitions)
CREATE TABLE policies_2024 PARTITION OF policies
    FOR VALUES FROM ('2024-01-01') TO ('2025-01-01');

CREATE TABLE policies_2025 PARTITION OF policies
    FOR VALUES FROM ('2025-01-01') TO ('2026-01-01');

-- Riders table
CREATE TABLE riders (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    policy_id UUID NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    rider_type rider_type NOT NULL,
    sum_assured NUMERIC(12, 2) NOT NULL,
    annual_premium NUMERIC(10, 2) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    start_date DATE,
    end_date DATE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMP WITH TIME ZONE,
    
    CONSTRAINT chk_rider_sum_assured CHECK (sum_assured > 0),
    CONSTRAINT chk_rider_premium CHECK (annual_premium > 0),
    CONSTRAINT uq_policy_rider_type UNIQUE (policy_id, rider_type, deleted_at)
);

-- Premiums table (partitioned by payment_date)
CREATE TABLE premiums (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    premium_number VARCHAR(20) UNIQUE NOT NULL,
    policy_id UUID NOT NULL REFERENCES policies(id),
    due_date DATE NOT NULL,
    payment_date DATE,
    amount NUMERIC(12, 2) NOT NULL,
    late_fee NUMERIC(8, 2) DEFAULT 0,
    discount NUMERIC(8, 2) DEFAULT 0,
    final_amount NUMERIC(12, 2) NOT NULL,
    payment_method VARCHAR(50),
    transaction_id VARCHAR(100),
    status VARCHAR(20) NOT NULL DEFAULT 'DUE',
    payment_metadata JSONB,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    
    CONSTRAINT chk_premium_amount CHECK (amount > 0),
    CONSTRAINT chk_final_amount CHECK (final_amount = amount + late_fee - discount),
    CONSTRAINT chk_payment_date CHECK (payment_date IS NULL OR payment_date >= due_date - INTERVAL '30 days')
) PARTITION BY RANGE (created_at);

-- Partitions for premiums
CREATE TABLE premiums_2024 PARTITION OF premiums
    FOR VALUES FROM ('2024-01-01') TO ('2025-01-01');

CREATE TABLE premiums_2025 PARTITION OF premiums
    FOR VALUES FROM ('2025-01-01') TO ('2026-01-01');

-- Policy history (audit trail)
CREATE TABLE policy_history (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    policy_id UUID NOT NULL REFERENCES policies(id),
    changed_by VARCHAR(100) NOT NULL,
    changed_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    old_status policy_status,
    new_status policy_status,
    change_type VARCHAR(50) NOT NULL,
    change_details JSONB,
    notes TEXT
);

-- Beneficiaries table
CREATE TABLE beneficiaries (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    policy_id UUID NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    name VARCHAR(200) NOT NULL,
    relationship VARCHAR(50) NOT NULL,
    date_of_birth DATE,
    percentage NUMERIC(5, 2) NOT NULL,
    contact_info JSONB,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMP WITH TIME ZONE,
    
    CONSTRAINT chk_percentage_range CHECK (percentage BETWEEN 0 AND 100)
);

-- ============================================
-- Indexes
-- ============================================

-- Customers indexes
CREATE INDEX idx_customers_email ON customers(email) WHERE deleted_at IS NULL;
CREATE INDEX idx_customers_phone ON customers(phone) WHERE deleted_at IS NULL;
CREATE INDEX idx_customers_customer_number ON customers(customer_number);
CREATE INDEX idx_customers_kyc_status ON customers(kyc_status) WHERE deleted_at IS NULL;
CREATE INDEX idx_customers_name_search ON customers USING gin(
    (first_name || ' ' || last_name) gin_trgm_ops
); -- Full-text name search

-- Policies indexes
CREATE INDEX idx_policies_customer_id ON policies(customer_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_policy_number ON policies(policy_number);
CREATE INDEX idx_policies_status ON policies(status) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_issue_date ON policies(issue_date) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_next_due_date ON policies(next_premium_due_date) 
    WHERE status = 'ACTIVE' AND deleted_at IS NULL;
CREATE INDEX idx_policies_maturity_date ON policies(maturity_date) 
    WHERE status IN ('ACTIVE', 'ISSUED') AND deleted_at IS NULL;
CREATE INDEX idx_policies_metadata ON policies USING gin(metadata); -- JSONB search

-- Riders indexes
CREATE INDEX idx_riders_policy_id ON riders(policy_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_riders_type ON riders(rider_type) WHERE deleted_at IS NULL;

-- Premiums indexes
CREATE INDEX idx_premiums_policy_id ON premiums(policy_id);
CREATE INDEX idx_premiums_due_date ON premiums(due_date);
CREATE INDEX idx_premiums_status ON premiums(status);
CREATE INDEX idx_premiums_payment_date ON premiums(payment_date) WHERE payment_date IS NOT NULL;
CREATE INDEX idx_premiums_overdue ON premiums(due_date) 
    WHERE status = 'DUE' AND due_date < CURRENT_DATE;

-- Policy history indexes
CREATE INDEX idx_policy_history_policy_id ON policy_history(policy_id);
CREATE INDEX idx_policy_history_changed_at ON policy_history(changed_at);

-- Beneficiaries indexes
CREATE INDEX idx_beneficiaries_policy_id ON beneficiaries(policy_id) WHERE deleted_at IS NULL;

-- ============================================
-- Functions & Triggers
-- ============================================

-- Function to update updated_at timestamp
CREATE OR REPLACE FUNCTION update_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    NEW.version = OLD.version + 1; -- Optimistic locking
    RETURN NEW;
END;
$$ language 'plpgsql';

-- Triggers for updated_at
CREATE TRIGGER update_customers_updated_at BEFORE UPDATE ON customers
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

CREATE TRIGGER update_policies_updated_at BEFORE UPDATE ON policies
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

CREATE TRIGGER update_riders_updated_at BEFORE UPDATE ON riders
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

CREATE TRIGGER update_premiums_updated_at BEFORE UPDATE ON premiums
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

-- Function to log policy status changes
CREATE OR REPLACE FUNCTION log_policy_status_change()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status IS DISTINCT FROM NEW.status THEN
        INSERT INTO policy_history (
            policy_id, changed_by, old_status, new_status, 
            change_type, change_details
        ) VALUES (
            NEW.id, CURRENT_USER, OLD.status, NEW.status,
            'STATUS_CHANGE', jsonb_build_object(
                'old_status', OLD.status,
                'new_status', NEW.status,
                'timestamp', NOW()
            )
        );
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE 'plpgsql';

-- Trigger for policy status logging
CREATE TRIGGER log_policy_status AFTER UPDATE ON policies
    FOR EACH ROW EXECUTE FUNCTION log_policy_status_change();

-- ============================================
-- Materialized Views
-- ============================================

-- Policy summary view (for reporting)
CREATE MATERIALIZED VIEW policy_summary AS
SELECT 
    p.policy_type,
    p.status,
    DATE_TRUNC('month', p.created_at) as month,
    COUNT(*) as policy_count,
    SUM(p.sum_assured) as total_sum_assured,
    SUM(p.annual_premium) as total_annual_premium,
    AVG(p.annual_premium) as avg_annual_premium
FROM policies p
WHERE p.deleted_at IS NULL
GROUP BY p.policy_type, p.status, DATE_TRUNC('month', p.created_at);

CREATE UNIQUE INDEX idx_policy_summary ON policy_summary(policy_type, status, month);

-- Refresh materialized view (schedule this daily)
-- REFRESH MATERIALIZED VIEW CONCURRENTLY policy_summary;

-- ============================================
-- Sample Queries
-- ============================================

-- Get active policies expiring in next 30 days
-- SELECT * FROM policies 
-- WHERE status = 'ACTIVE' 
-- AND maturity_date BETWEEN CURRENT_DATE AND CURRENT_DATE + INTERVAL '30 days'
-- AND deleted_at IS NULL;

-- Get overdue premiums
-- SELECT p.*, pol.policy_number, c.email
-- FROM premiums p
-- JOIN policies pol ON p.policy_id = pol.id
-- JOIN customers c ON pol.customer_id = c.id
-- WHERE p.status = 'DUE' 
-- AND p.due_date < CURRENT_DATE
-- ORDER BY p.due_date;

-- Full-text search on customer names
-- SELECT * FROM customers
-- WHERE (first_name || ' ' || last_name) % 'John Doe' -- Similarity search
-- AND deleted_at IS NULL;

-- JSONB query example
-- SELECT * FROM policies
-- WHERE metadata @> '{"underwriting": {"risk_rating": "LOW"}}'::jsonb;
```
