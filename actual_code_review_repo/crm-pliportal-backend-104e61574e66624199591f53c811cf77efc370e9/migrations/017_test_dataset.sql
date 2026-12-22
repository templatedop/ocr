INSERT INTO customer_master (
    customer_id, customer_number, first_name, last_name, dob, gender,
    nationality, country_of_residence, is_insured_proposer_same,
    kyc_status, aml_status, fraud_flag, status, version
) VALUES (
    '11111111-1111-1111-1111-111111111111', '1-00000099', 'Seed', 'User', '1985-05-10', 'MALE',
    'INDIAN', 'INDIA', true,
    'NOT_STARTED', 'NOT_CHECKED', 'NONE', 'ACTIVE', 1
);

INSERT INTO customer_address (
    customer_id, address_type, line1, city, district, state, country, pincode
) VALUES (
    '11111111-1111-1111-1111-111111111111', 'COMMUNICATION', '99 Seed Street', 'Mumbai', 'Mumbai', 'Maharashtra', 'INDIA', '400001'
);

INSERT INTO customer_contact (
    customer_id, contact_type, contact_value, is_primary
) VALUES (
    '11111111-1111-1111-1111-111111111111', 'MOBILE', '9876543210', true
);

UPDATE customer_id_sequence
SET current_value = CASE WHEN current_value < 99 THEN 99 ELSE current_value END
WHERE product_type = 'PLI';
