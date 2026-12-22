-- 054_customer_lookup_indexes.sql
-- Supports the per-section subqueries in CustomerRepository.getCustomer
-- (customer_repo.go), which fetch ALL contacts / employments for a customer.
--
-- RUN OUTSIDE A TRANSACTION (CREATE INDEX CONCURRENTLY cannot run in one):
--   psql -f migrations/054_customer_lookup_indexes.sql
-- CONCURRENTLY avoids blocking writes on the live tables.

-- customer_contact had no index leading with customer_id
-- (idx_contact_primary is partial: is_primary AND isactive).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_contact_customer
    ON customer_core.customer_contact (customer_id);

-- idx_employment_customer is partial (is_active = true); getCustomer returns
-- inactive rows too, so it cannot use that one.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_employment_customer_all
    ON customer_core.customer_employment (customer_id, employment_id);

ANALYZE customer_core.customer_contact;
ANALYZE customer_core.customer_employment;
