-- Migration: 008_customer_preference.sql
-- Purpose: Customer communication and notification preferences (key-value store)
-- References: FR-CUST-013

CREATE TABLE IF NOT EXISTS customer_preference (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Key-value preference
    preference_key VARCHAR(50) NOT NULL CHECK (preference_key IN (
        'COMM_LANGUAGE',
        'COMM_CHANNEL',
        'NOTIFICATION_SMS',
        'NOTIFICATION_EMAIL',
        'NOTIFICATION_WHATSAPP',
        'E_BOND_DELIVERY'
    )),
    preference_value VARCHAR(100) NOT NULL,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    
    CONSTRAINT unique_customer_preference_key UNIQUE (customer_id, preference_key)
);

COMMENT ON TABLE customer_preference IS 'Customer preferences as key-value pairs';
COMMENT ON COLUMN customer_preference.preference_key IS 'Preference type: COMM_LANGUAGE, COMM_CHANNEL, NOTIFICATION_*, E_BOND_DELIVERY';
COMMENT ON COLUMN customer_preference.preference_value IS 'Preference value - format depends on key';
