-- Migration: 016_pincode_seed_data.sql
-- Purpose: Seed pincode-state mapping data for testing and validation
-- References: BR-CUST-002

-- Insert sample pincode-state mappings for major cities across India
INSERT INTO pincode_state_mapping (pincode, state, district, region, is_active) 
VALUES 
    -- Delhi
    ('110001', 'Delhi', 'Central Delhi', 'North India', true),
    ('110002', 'Delhi', 'Central Delhi', 'North India', true),
    ('110003', 'Delhi', 'Central Delhi', 'North India', true),
    
    -- Maharashtra
    ('400001', 'Maharashtra', 'Mumbai', 'West India', true),
    ('400002', 'Maharashtra', 'Mumbai', 'West India', true),
    ('411001', 'Maharashtra', 'Pune', 'West India', true),
    
    -- Karnataka
    ('560001', 'Karnataka', 'Bangalore', 'South India', true),
    ('560002', 'Karnataka', 'Bangalore', 'South India', true),
    ('560003', 'Karnataka', 'Bangalore', 'South India', true),
    
    -- Tamil Nadu
    ('600001', 'Tamil Nadu', 'Chennai', 'South India', true),
    ('600002', 'Tamil Nadu', 'Chennai', 'South India', true),
    ('600003', 'Tamil Nadu', 'Chennai', 'South India', true),
    
    -- West Bengal
    ('700001', 'West Bengal', 'Kolkata', 'East India', true),
    ('700002', 'West Bengal', 'Kolkata', 'East India', true),
    
    -- Uttar Pradesh
    ('201001', 'Uttar Pradesh', 'Ghaziabad', 'North India', true),
    ('226001', 'Uttar Pradesh', 'Lucknow', 'North India', true),
    
    -- Rajasthan
    ('302001', 'Rajasthan', 'Jaipur', 'North India', true),
    ('302002', 'Rajasthan', 'Jaipur', 'North India', true),
    
    -- Gujarat
    ('380001', 'Gujarat', 'Ahmedabad', 'West India', true),
    ('380002', 'Gujarat', 'Ahmedabad', 'West India', true)
ON CONFLICT (pincode) DO NOTHING;

-- Verify seed data
DO $$
BEGIN
    IF (SELECT COUNT(*) FROM pincode_state_mapping WHERE is_active = true) < 10 THEN
        RAISE WARNING 'Pincode seed data incomplete - expected at least 10 entries';
    END IF;
END $$;

-- Create comment
COMMENT ON TABLE pincode_state_mapping IS 'NOTE: This is seed data for testing. Production deployment requires full India Post pincode database (~20,000 entries)';
