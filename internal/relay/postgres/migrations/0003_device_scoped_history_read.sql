-- Device-scoped read access for the first self-history API.
-- The existing tenant policy remains the permissive baseline; this restrictive
-- SELECT policy additionally requires the server to bind the transaction to
-- the exact credential-owned device.
-- signal-migration-statement
CREATE POLICY node_history_device_read ON signal.node_observation_history
    AS RESTRICTIVE
    FOR SELECT
    USING (
        tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid
        AND device_id = NULLIF(current_setting('signal.device_id', TRUE), '')
    );
