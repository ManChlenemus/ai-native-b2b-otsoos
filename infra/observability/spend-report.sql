\set ON_ERROR_STOP on
\if :{?grafana_password}
\else
    \getenv grafana_password GRAFANA_SPEND_DB_PASSWORD
\endif
\if :{?conditional_routes}
\else
    \set conditional_routes fixture
\endif

\ir provider-usage.sql

BEGIN;

SELECT 'CREATE ROLE grafana_spend_reader'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'grafana_spend_reader')
\gexec
ALTER ROLE grafana_spend_reader WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD :'grafana_password';
ALTER ROLE grafana_spend_reader SET default_transaction_read_only = on;
SELECT format('GRANT CONNECT ON DATABASE %I TO grafana_spend_reader', current_database())
\gexec

CREATE SCHEMA IF NOT EXISTS observability;
REVOKE ALL ON SCHEMA observability FROM PUBLIC, grafana_spend_reader;

-- Only evidence from the provider-response boundary can populate this table.
-- Request metadata and LiteLLM's normalized counters are insufficient evidence.
CREATE TABLE IF NOT EXISTS observability.provider_usage_evidence (
    spend_id text PRIMARY KEY REFERENCES public."LiteLLM_SpendLogs" (request_id) ON DELETE CASCADE,
    usage_status text NOT NULL,
    input_tokens integer,
    output_tokens integer,
    CHECK (
        (usage_status = 'provider_reported' AND input_tokens IS NOT NULL AND input_tokens >= 0
            AND output_tokens IS NOT NULL AND output_tokens >= 0)
        OR (usage_status = 'missing' AND input_tokens IS NULL AND output_tokens IS NULL)
    )
);

CREATE OR REPLACE VIEW observability.litellm_spend WITH (security_barrier = true) AS
WITH ledger AS (
    SELECT
        spend."startTime" AT TIME ZONE 'UTC' AS started_at,
        spend.request_id AS spend_id,
        COALESCE(NULLIF(spend.litellm_call_id, ''), spend.metadata->>'litellm_call_id') AS gateway_call_id,
        spend.metadata#>>'{spend_logs_metadata,model_call_id}' AS model_call_id,
        spend.metadata#>>'{spend_logs_metadata,job_id}' AS job_id,
        spend.metadata#>>'{spend_logs_metadata,trace_id}' AS trace_id,
        spend.model_group AS route,
        spend.model,
        CASE COALESCE(NULLIF(spend.status, ''), spend.metadata->>'status')
            WHEN 'success' THEN 'success'
            WHEN 'failure' THEN 'failure'
            ELSE 'unknown'
        END AS request_status,
        spend.prompt_tokens,
        spend.completion_tokens,
        spend.spend,
        COALESCE(observed.usage_status, evidence.usage_status) AS evidence_status,
        CASE WHEN observed.usage_status IS NOT NULL THEN observed.input_tokens ELSE evidence.input_tokens END AS input_tokens,
        CASE WHEN observed.usage_status IS NOT NULL THEN observed.output_tokens ELSE evidence.output_tokens END AS output_tokens
    FROM public."LiteLLM_SpendLogs" AS spend
    LEFT JOIN observability.provider_usage_observation AS observed
        ON observed.gateway_call_id = COALESCE(NULLIF(spend.litellm_call_id, ''), spend.metadata->>'litellm_call_id')
        AND observed.response_id = spend.request_id
    LEFT JOIN observability.provider_usage_evidence AS evidence ON evidence.spend_id = spend.request_id
), classified AS (
    SELECT ledger.*,
        '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' AS uuid_pattern,
        prompt_tokens >= 0 AND completion_tokens >= 0
            AND (prompt_tokens > 0 OR completion_tokens > 0) AS has_gateway_counters,
        COALESCE(route = ANY (string_to_array(:'conditional_routes', ',')), false) AS is_fixture
    FROM ledger
), priced AS (
    SELECT classified.*,
        CASE
            WHEN spend > 0 AND spend < 'Infinity'::double precision THEN spend::numeric
            -- The configured assistant route has a zero token tariff. A fixture
            -- with a nonzero tariff has known zero cost only with confirmed zero usage.
            WHEN spend = 0 AND request_status = 'success' AND evidence_status = 'provider_reported'
                AND ((route = 'assistant' AND NOT is_fixture) OR (is_fixture AND input_tokens = 0 AND output_tokens = 0))
                THEN 0::numeric
        END AS cost_usd
    FROM classified
)
SELECT
    started_at,
    CASE WHEN spend_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$' THEN spend_id END AS spend_id,
    CASE WHEN gateway_call_id ~* uuid_pattern AND gateway_call_id <> '00000000-0000-0000-0000-000000000000'
        THEN lower(gateway_call_id) END AS gateway_call_id,
    CASE WHEN model_call_id ~* uuid_pattern AND model_call_id <> '00000000-0000-0000-0000-000000000000'
        THEN lower(model_call_id) END AS model_call_id,
    CASE WHEN job_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$' THEN job_id END AS job_id,
    CASE WHEN trace_id ~ '^[0-9a-f]{32}$' AND trace_id <> '00000000000000000000000000000000'
        THEN trace_id END AS trace_id,
    CASE WHEN route ~ '^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$' THEN route END AS route,
    CASE WHEN model ~ '^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$' THEN model END AS model,
    request_status,
    CASE WHEN model_call_id ~* uuid_pattern AND model_call_id <> '00000000-0000-0000-0000-000000000000'
        THEN 'correlated' ELSE 'unmatched' END AS correlation_status,
    COALESCE(evidence_status, CASE WHEN has_gateway_counters THEN 'gateway_reported_unverified' ELSE 'missing' END)
        AS usage_status,
    input_tokens,
    output_tokens,
    CASE WHEN has_gateway_counters THEN prompt_tokens END AS reported_input_tokens,
    CASE WHEN has_gateway_counters THEN completion_tokens END AS reported_output_tokens,
    CASE WHEN is_fixture THEN 'conditional_fixture' ELSE 'configured_route' END AS cost_kind,
    CASE
        WHEN cost_usd IS NOT NULL THEN 'gateway_calculated'
        WHEN request_status = 'failure' THEN 'no_cost_recorded_on_failure'
        ELSE 'missing'
    END AS cost_status,
    cost_usd
FROM priced;

REVOKE ALL ON TABLE public."LiteLLM_SpendLogs" FROM grafana_spend_reader;
REVOKE ALL ON TABLE observability.provider_usage_evidence FROM PUBLIC, grafana_spend_reader;
REVOKE ALL ON TABLE observability.provider_usage_observation FROM PUBLIC, grafana_spend_reader;
REVOKE ALL ON TABLE observability.litellm_spend FROM PUBLIC, grafana_spend_reader;
GRANT USAGE ON SCHEMA observability TO grafana_spend_reader;
GRANT SELECT ON TABLE observability.litellm_spend TO grafana_spend_reader;

COMMIT;
