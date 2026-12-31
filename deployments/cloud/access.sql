\getenv pw NF_APP_PASSWORD
BEGIN;
SELECT 'CREATE ROLE nexus_app LOGIN' WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'nexus_app'
) \gexec
ALTER ROLE nexus_app PASSWORD :'pw';
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CONNECT ON DATABASE nexus TO nexus_app;
GRANT USAGE ON SCHEMA public TO nexus_app;
GRANT SELECT ON roles TO nexus_app;
GRANT SELECT, INSERT, UPDATE ON users, user_roles, api_keys TO nexus_app;
GRANT SELECT, INSERT, DELETE, UPDATE ON sessions TO nexus_app;
GRANT SELECT, INSERT, DELETE ON upstream_services, upstream_instances,
    gateway_routes, rate_limit_policies, cache_policies, circuit_breaker_configs,
    request_logs, audit_logs TO nexus_app;
GRANT SELECT, INSERT ON configuration_revisions TO nexus_app;
GRANT SELECT, UPDATE ON gateway_settings TO nexus_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO nexus_app;
ALTER TABLE audit_logs ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS nf_read ON audit_logs;
DROP POLICY IF EXISTS nf_append ON audit_logs;
DROP POLICY IF EXISTS nf_retention ON audit_logs;
CREATE POLICY nf_read ON audit_logs FOR SELECT TO nexus_app USING (true);
CREATE POLICY nf_append ON audit_logs FOR INSERT TO nexus_app WITH CHECK (true);
CREATE POLICY nf_retention ON audit_logs FOR DELETE TO nexus_app
    USING (at < now() - interval '365 days');
COMMIT;
