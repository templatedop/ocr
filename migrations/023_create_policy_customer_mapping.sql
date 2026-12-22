-- Policy-customer mapping populated by Policy Management after policy issuance.
CREATE TABLE IF NOT EXISTS customer_core.policy_customer_mapping (
    policy_number VARCHAR(30) NOT NULL,
    customer_id BIGINT NOT NULL,
    is_active BOOLEAN DEFAULT true NOT NULL,
    created_at TIMESTAMPTZ DEFAULT NOW() NOT NULL,
    CONSTRAINT policy_customer_mapping_pkey PRIMARY KEY (policy_number, customer_id)
);

CREATE INDEX IF NOT EXISTS idx_pcm_customer
    ON customer_core.policy_customer_mapping USING btree (customer_id, is_active);
