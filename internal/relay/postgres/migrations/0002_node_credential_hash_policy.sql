-- Add the narrowly scoped credential lookup policy after schema v1 is already deployed.
-- This lets a bearer token resolve its server-owned tenant without exposing the credential registry.
-- signal-migration-statement
CREATE POLICY credential_hash_lookup ON signal.node_credentials
    FOR SELECT
    USING (token_hash = decode(NULLIF(current_setting('signal.credential_hash', TRUE), ''), 'hex'));
