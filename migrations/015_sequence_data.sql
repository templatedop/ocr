-- Migration: 015_sequence_data.sql
-- Purpose: Initialize customer number sequences for PLI and RPLI
-- References: BR-CUST-006

-- Create PostgreSQL sequences for customer number generation
CREATE SEQUENCE IF NOT EXISTS customer_number_pli_seq START WITH 1 INCREMENT BY 1;
CREATE SEQUENCE IF NOT EXISTS customer_number_rpli_seq START WITH 1 INCREMENT BY 1;

-- Insert sequence configuration for PLI and RPLI
INSERT INTO customer_id_sequence (product_type, series_prefix, sequence_name, current_value, description) 
VALUES 
    ('PLI', '1', 'customer_number_pli_seq', 0, 'Postal Life Insurance customer number sequence - format: 1-XXXXXXXX'),
    ('RPLI', '5', 'customer_number_rpli_seq', 0, 'Rural Postal Life Insurance customer number sequence - format: 5-XXXXXXXX')
ON CONFLICT (product_type) DO NOTHING;

-- Verify insert
DO $$
BEGIN
    IF (SELECT COUNT(*) FROM customer_id_sequence) < 2 THEN
        RAISE EXCEPTION 'Failed to insert customer_id_sequence data';
    END IF;
END $$;
