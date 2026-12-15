-- A complete private reconciliation document is replaced atomically per account.
-- The immutable imported ledger remains the sole source of point amounts.
CREATE TABLE revenue_settings (
    account_id INTEGER PRIMARY KEY CHECK (account_id > 0),
    settings TEXT NOT NULL CHECK (json_valid(settings) AND json_type(settings) = 'object')
) STRICT;
