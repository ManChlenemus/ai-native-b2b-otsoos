\set ON_ERROR_STOP on

BEGIN;

CREATE SCHEMA IF NOT EXISTS observability;
REVOKE ALL ON SCHEMA observability FROM PUBLIC;

-- Usage can arrive before LiteLLM commits its own spend row. Keep the two
-- identifiers from the same provider attempt and join the ledgers at read time.
CREATE TABLE IF NOT EXISTS observability.provider_usage_observation (
    gateway_call_id text NOT NULL CHECK (gateway_call_id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'),
    response_id text NOT NULL CHECK (response_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
    usage_status text NOT NULL,
    input_tokens integer,
    output_tokens integer,
    PRIMARY KEY (gateway_call_id, response_id),
    CHECK (
        (usage_status = 'provider_reported' AND input_tokens IS NOT NULL AND input_tokens >= 0
            AND output_tokens IS NOT NULL AND output_tokens >= 0)
        OR (usage_status IN ('missing', 'invalid') AND input_tokens IS NULL AND output_tokens IS NULL)
    )
);

REVOKE ALL ON TABLE observability.provider_usage_observation FROM PUBLIC;

COMMIT;
