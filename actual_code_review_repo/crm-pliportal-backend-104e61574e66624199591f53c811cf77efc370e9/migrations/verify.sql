-- Verify database setup
\dt
\di
SELECT * FROM customer_id_sequence;
SELECT COUNT(*) FROM pincode_state_mapping;