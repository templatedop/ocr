-- Diagnose empty "address": [] on GET /policy/customer-mapping/1384/details
-- Run against customercoredb.

-- 1. Exactly what the API query sees (should be your address rows)
SELECT address_id, address_type::text, address_line1, city, district, state,
       pincode, isactive, version_id, effective_from, effective_to, deleted_at
FROM   customer_core.customer_address
WHERE  customer_id = 1384
ORDER  BY address_id;

-- 2. Bucket the rows: active / inactive / NULL isactive
--    NULL is the silent killer -- "isactive = true" drops those rows.
SELECT COUNT(*)                                    AS total_rows,
       COUNT(*) FILTER (WHERE isactive IS TRUE)    AS active_rows,
       COUNT(*) FILTER (WHERE isactive IS FALSE)   AS inactive_rows,
       COUNT(*) FILTER (WHERE isactive IS NULL)    AS null_isactive_rows,
       COUNT(*) FILTER (WHERE address_line1 IS NULL) AS null_line1_rows
FROM   customer_core.customer_address
WHERE  customer_id = 1384;

-- 3. Does the customer itself pass the API's ACTIVE filter?
SELECT customer_id, customer_number, first_name, customer_status::text
FROM   customer_core.customer_master
WHERE  customer_id = 1384;

-- 4. CID merge check -- did the addresses stay on an older customer_id?
SELECT policy_number, customer_id, old_customer_id
FROM   customer_core.policy_customer_mapping
WHERE  customer_id = 1384;

-- 5. Did an address change land only in address_version_history
--    (the NFS flow writes there AND to customer_address -- if only this
--     table has rows, CustomerAddressUpdate never ran)
SELECT version_id, address_type::text, address_line1, city, pincode,
       version_number, is_active, effective_from, effective_to
FROM   customer_core.address_version_history
WHERE  customer_id = 1384
ORDER  BY effective_from DESC;

-- 6. Audit trail -- who deactivated what, and when
SELECT log_id, address_id, action, address_type, address_line1,
       isactive, version_id
FROM   customer_core.customer_address_log
WHERE  customer_id = 1384
ORDER  BY log_id DESC
LIMIT  20;
