"""Check an already running isolated LiteLLM/PostgreSQL fixture stack."""

import argparse
import json
import subprocess
import time
from decimal import Decimal
from http.client import IncompleteRead
from urllib.error import HTTPError
from urllib.request import Request, urlopen
from uuid import uuid4


MASTER_KEY = 'sk-observability-local-fixture'
PAYLOAD_MARKER = 'otsoos-observability-payload-canary'
TRACE_ID = 'e' * 32
EXPECTED = {
    'missing': ('missing', None, None),
    'null': ('missing', None, None),
    'zero': ('provider_reported', 0, 0),
    'positive': ('provider_reported', 3, 5),
    'fragmented': ('provider_reported', 3, 5),
}


def call(base, path, key, payload, headers=None):
    return urlopen(Request(base + path, json.dumps(payload).encode(), {
        'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json', **(headers or {}),
    }), timeout=10)


def request_case(base, key, mode, streaming, call_id):
    payload = dict(model='fixture', messages=[dict(role='user', content=mode)], stream=streaming)
    if streaming:
        payload['stream_options'] = {'include_usage': True}
    try:
        with call(base, '/v1/chat/completions', key, payload, {
            'x-litellm-call-id': call_id,
            'x-litellm-spend-logs-metadata': json.dumps({'model_call_id': call_id, 'trace_id': TRACE_ID}),
            'traceparent': '00-' + TRACE_ID + '-' + 'f' * 16 + '-01',
        }) as response:
            if response.headers.get('x-litellm-call-id') != call_id:
                raise ValueError(f'{(mode, streaming)} response did not preserve its gateway call ID')
            usage = None
            if streaming:
                for line in response:
                    if not line.startswith(b'data: {'):
                        continue
                    event = json.loads(line[6:])
                    if mode == 'cancelled' and event.get('choices'):
                        if not event['choices'][0].get('finish_reason'):
                            return
                        raise ValueError('Cancelled case finished before the client could close it')
                    usage = event.get('usage') or usage
            else:
                usage = json.load(response).get('usage')
            if mode == 'cancelled':
                raise ValueError('Cancelled case did not deliver an initial SSE event')
            if mode == 'positive' and (not usage or usage.get('total_tokens') != 8):
                raise ValueError(f'{(mode, streaming)} response did not report eight tokens')
    except HTTPError as error:
        with error:
            if mode != 'incomplete':
                raise ValueError(f'{(mode, streaming)} returned HTTP {error.code}') from None
    except (IncompleteRead, TimeoutError):
        if mode != 'incomplete':
            raise


def snapshot(container, cases):
    ids = ','.join(f"'{call_id}'" for call_id in cases)
    query = f"""
WITH reports AS (
    SELECT * FROM observability.litellm_spend WHERE model_call_id IN ({ids})
), observations AS (
    SELECT * FROM observability.provider_usage_observation WHERE gateway_call_id::text IN ({ids})
)
SELECT json_build_object(
    'reports', COALESCE((SELECT json_agg(reports) FROM reports), '[]'::json),
    'observations', COALESCE((SELECT json_agg(observations) FROM observations), '[]'::json),
    'observation_columns', (SELECT json_agg(column_name) FROM information_schema.columns
        WHERE table_schema = 'observability' AND table_name = 'provider_usage_observation'),
    'canary_found', EXISTS (SELECT FROM reports WHERE to_jsonb(reports)::text LIKE '%{PAYLOAD_MARKER}%')
        OR EXISTS (SELECT FROM observations WHERE to_jsonb(observations)::text LIKE '%{PAYLOAD_MARKER}%')
);
"""
    completed = subprocess.run(
        ['docker', 'exec', '-i', container, 'psql', '-U', 'fixture', '-d', 'fixture', '-v', 'ON_ERROR_STOP=1', '-XAt'],
        input=query, capture_output=True, text=True, check=False, timeout=10,
    )
    if completed.returncode != 0:
        raise ValueError('Could not query provider usage evidence or the spend view in the fixture database')
    return json.loads(completed.stdout, parse_float=Decimal)


def usage_tuple(row):
    return row['usage_status'], row['input_tokens'], row['output_tokens']


def verify(cases, state):
    if state['canary_found']:
        raise ValueError('The provider content canary was persisted in usage evidence or the spend view')
    if set(state['observation_columns'] or ()) != {
        'gateway_call_id', 'response_id', 'usage_status', 'input_tokens', 'output_tokens',
    }:
        raise ValueError('The observation table does not match the allowed identifiers, status and counters')

    for call_id, (mode, streaming) in cases.items():
        reports = [row for row in state['reports'] if row['model_call_id'] == call_id]
        observations = [row for row in state['observations'] if row['gateway_call_id'] == call_id]
        if any(row['gateway_call_id'] != call_id for row in reports):
            raise ValueError(f'{(mode, streaming)} was joined to a different gateway call')
        if mode == 'incomplete':
            if observations or any(usage_tuple(row)[0] == 'provider_reported' for row in reports):
                raise ValueError('Truncated provider response produced confirmed evidence')
            continue
        if mode == 'cancelled':
            # LiteLLM can either stop consuming upstream or finish it after the client disconnects.
            if any(usage_tuple(row) != ('provider_reported', 3, 5) for row in observations):
                raise ValueError('Early client closure produced incorrect provider evidence')
            if not observations and any(usage_tuple(row)[0] == 'provider_reported' for row in reports):
                raise ValueError('Early client closure showed confirmed counts without provider evidence')
            continue
        if len(reports) != 1 or len(observations) != 1:
            return f'{(mode, streaming)} has {len(reports)} report rows and {len(observations)} observations'
        row = reports[0]
        if usage_tuple(observations[0]) != EXPECTED[mode]:
            return f'{(mode, streaming)} has unexpected evidence status {usage_tuple(observations[0])}'
        if usage_tuple(row) != EXPECTED[mode]:
            return f'{(mode, streaming)} has unexpected report status {usage_tuple(row)}'
        if row['cost_kind'] != 'conditional_fixture':
            return f'{(mode, streaming)} did not use the conditional fixture tariff'
        expected_cost = {'zero': 0, 'positive': Decimal('0.013')}
        if mode in expected_cost and row['cost_usd'] != expected_cost[mode]:
            return f'{(mode, streaming)} had an unexpected fixture cost {row["cost_usd"]}'

    ids = [row['spend_id'] for row in state['reports']]
    if None in ids or len(ids) != len(set(ids)):
        raise ValueError('Expected report rows to have unique confirmed LiteLLM spend IDs')
    return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--gateway', default='http://127.0.0.1:14000')
    parser.add_argument('--db-container', required=True)
    parser.add_argument('--timeout', type=int, default=35, help='How long to wait for spend batching, in seconds')
    args = parser.parse_args()
    cases = {str(uuid4()): (mode, streaming) for streaming in (False, True)
             for mode in ('missing', 'null', 'zero', 'positive')}
    for mode in ('fragmented', 'incomplete', 'cancelled'):
        cases[str(uuid4())] = (mode, True)

    base = args.gateway.rstrip('/')
    with call(base, '/key/generate', MASTER_KEY, {'models': ['fixture']}) as response:
        key = json.load(response)['key']
    for call_id, (mode, streaming) in cases.items():
        request_case(base, key, mode, streaming, call_id)
    # Give the closed client stream and gateway batch writer a chance to finish.
    time.sleep(4)
    deadline = time.monotonic() + args.timeout
    while True:
        state = snapshot(args.db_container, cases)
        failure = verify(cases, state)
        if failure is None:
            print(f'Verified {len(cases)} fixture calls, {len(state["reports"])} spend rows and '
                  f'{len(state["observations"])} provider observations.')
            return
        if time.monotonic() >= deadline:
            raise ValueError(failure)
        time.sleep(1)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, subprocess.TimeoutExpired) as error:
        raise SystemExit(str(error)) from None
