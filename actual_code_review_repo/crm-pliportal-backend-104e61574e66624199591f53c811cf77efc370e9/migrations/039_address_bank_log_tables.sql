-- 1. CLEANUP PREVIOUS TABLES AND FUNCTIONS
DROP TRIGGER IF EXISTS trg_customer_address_audit ON customer_core.customer_address;
DROP TRIGGER IF EXISTS trg_customer_bank_account_audit ON customer_core.customer_bank_account;

DROP FUNCTION IF EXISTS log_customer_address_changes();
DROP FUNCTION IF EXISTS log_customer_bank_account_changes();

DROP TABLE IF EXISTS customer_core.customer_address_log;
DROP TABLE IF EXISTS customer_core.customer_bank_account_log;


-- 2. Create Address Log Table
CREATE TABLE customer_core.customer_address_log (
    log_id BIGSERIAL PRIMARY KEY,
    address_id BIGINT NOT NULL,
    customer_id BIGINT NOT NULL,
    action VARCHAR(20) NOT NULL,
    
    address_type VARCHAR(20),
    address_line1 VARCHAR(200),
    address_line2 VARCHAR(200),
    village VARCHAR(100),
    mandal VARCHAR(100),
    city VARCHAR(100),
    district VARCHAR(100),
    state VARCHAR(50),
    country VARCHAR(50),
    pincode VARCHAR(20),
    is_active BOOLEAN,
    version_id INT,
    
    logged_at TIMESTAMP NOT NULL DEFAULT NOW()
);

-- 3. Create Address Trigger Function
CREATE OR REPLACE FUNCTION log_customer_address_changes()
RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO customer_core.customer_address_log(address_id, customer_id, action, address_type, address_line1, address_line2, village, mandal, city, district, state, country, pincode, is_active, version_id)
        VALUES (NEW.address_id, NEW.customer_id, 'INSERT', NEW.address_type::VARCHAR, NEW.address_line1, NEW.address_line2, NEW.village, NEW.mandal, NEW.city, NEW.district, NEW.state, NEW.country, NEW.pincode, NEW.isactive, NEW.version_id);
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO customer_core.customer_address_log(address_id, customer_id, action, address_type, address_line1, address_line2, village, mandal, city, district, state, country, pincode, is_active, version_id)
        VALUES (OLD.address_id, OLD.customer_id, 'UPDATE_OLD', OLD.address_type::VARCHAR, OLD.address_line1, OLD.address_line2, OLD.village, OLD.mandal, OLD.city, OLD.district, OLD.state, OLD.country, OLD.pincode, OLD.isactive, OLD.version_id);
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO customer_core.customer_address_log(address_id, customer_id, action, address_type, address_line1, address_line2, village, mandal, city, district, state, country, pincode, is_active, version_id)
        VALUES (OLD.address_id, OLD.customer_id, 'DELETE', OLD.address_type::VARCHAR, OLD.address_line1, OLD.address_line2, OLD.village, OLD.mandal, OLD.city, OLD.district, OLD.state, OLD.country, OLD.pincode, OLD.isactive, OLD.version_id);
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- 4. Attach Address Trigger
CREATE TRIGGER trg_customer_address_audit
AFTER INSERT OR UPDATE OR DELETE ON customer_core.customer_address
FOR EACH ROW EXECUTE FUNCTION log_customer_address_changes();


-- 5. Create Bank Account Log Table
CREATE TABLE customer_core.customer_bank_account_log (
    log_id BIGSERIAL PRIMARY KEY,
    bank_id BIGINT NOT NULL,
    customer_id BIGINT NOT NULL,
    action VARCHAR(20) NOT NULL,
    
    account_number_encrypted BYTEA,
    account_number_masked VARCHAR(20),
    ifsc_code VARCHAR(11),
    bank_name VARCHAR(100),
    branch_name VARCHAR(100),
    account_type VARCHAR(20),
    purpose VARCHAR(30),
    is_primary BOOLEAN,
    is_active BOOLEAN,
    
    logged_at TIMESTAMP NOT NULL DEFAULT NOW()
);

-- 6. Create Bank Account Trigger Function
CREATE OR REPLACE FUNCTION log_customer_bank_account_changes()
RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO customer_core.customer_bank_account_log(bank_id, customer_id, action, account_number_encrypted, account_number_masked, ifsc_code, bank_name, branch_name, account_type, purpose, is_primary, is_active)
        VALUES (NEW.bank_id, NEW.customer_id, 'INSERT', NEW.account_number_encrypted, NEW.account_number_masked, NEW.ifsc_code, NEW.bank_name, NEW.branch_name, NEW.account_type::VARCHAR, NEW.purpose, NEW.is_primary, NEW.is_active);
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO customer_core.customer_bank_account_log(bank_id, customer_id, action, account_number_encrypted, account_number_masked, ifsc_code, bank_name, branch_name, account_type, purpose, is_primary, is_active)
        VALUES (OLD.bank_id, OLD.customer_id, 'UPDATE_OLD', OLD.account_number_encrypted, OLD.account_number_masked, OLD.ifsc_code, OLD.bank_name, OLD.branch_name, OLD.account_type::VARCHAR, OLD.purpose, OLD.is_primary, OLD.is_active);
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO customer_core.customer_bank_account_log(bank_id, customer_id, action, account_number_encrypted, account_number_masked, ifsc_code, bank_name, branch_name, account_type, purpose, is_primary, is_active)
        VALUES (OLD.bank_id, OLD.customer_id, 'DELETE', OLD.account_number_encrypted, OLD.account_number_masked, OLD.ifsc_code, OLD.bank_name, OLD.branch_name, OLD.account_type::VARCHAR, OLD.purpose, OLD.is_primary, OLD.is_active);
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- 7. Attach Bank Account Trigger
CREATE TRIGGER trg_customer_bank_account_audit
AFTER INSERT OR UPDATE OR DELETE ON customer_core.customer_bank_account
FOR EACH ROW EXECUTE FUNCTION log_customer_bank_account_changes();
