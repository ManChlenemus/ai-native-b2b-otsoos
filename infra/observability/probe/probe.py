import json
import os
import sys
import time
from urllib.request import Request, urlopen
from urllib.error import HTTPError, URLError
from uuid import uuid4


def call(path, key, data=None, **headers):
    return urlopen(Request('http://127.0.0.1:4000' + path,
                           None if data is None else json.dumps(data).encode(),
                           {'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json', **headers}), timeout=8)


deadline = time.monotonic() + int(sys.argv[1])
last_failure = 'no response'
while time.monotonic() < deadline:
    try:
        with call('/health/readiness', os.environ['LITELLM_MASTER_KEY']):
            break
    except HTTPError as error:
        last_failure = f'HTTP {error.code}'
        time.sleep(2)
    except (URLError, TimeoutError) as error:
        last_failure = str(error)
        time.sleep(2)
else:
    raise SystemExit(f'LiteLLM readiness timed out: {last_failure}')

with call('/key/generate', os.environ['LITELLM_MASTER_KEY'], {'models': ['fixture']}) as generated:
    app_key = json.load(generated)['key']

for streaming in (False, True):
    for mode in ('missing', 'null', 'zero', 'positive'):
        call_id = str(uuid4())
        data = dict(model='fixture', messages=[dict(role='user', content=mode)], stream=streaming)
        if streaming:
            data['stream_options'] = {'include_usage': True}
        with call('/v1/chat/completions', app_key, data, **{
            'x-litellm-call-id': call_id,
            'x-litellm-spend-logs-metadata': json.dumps({'model_call_id': call_id, 'trace_id': 'e' * 32}),
            'traceparent': '00-' + 'e' * 32 + '-' + 'f' * 16 + '-01',
        }) as response:
            if streaming:
                usage = [chunk['usage'] for line in response if line.startswith(b'data: {') for chunk in [json.loads(line[6:])] if chunk.get('usage') is not None]
            else:
                usage = json.load(response).get('usage')
            gateway_call_id = response.headers.get('x-litellm-call-id')
            if gateway_call_id != call_id:
                raise SystemExit('LiteLLM did not preserve the synthetic call ID')
            normalized = usage[-1] if streaming and usage else usage
            if mode == 'positive' and (not normalized or normalized.get('total_tokens') != 8):
                raise SystemExit('The positive usage control did not return 8 tokens')
            print(json.dumps(dict(mode=mode, stream=streaming, supplied_call_id=call_id,
                                  gateway_call_id=gateway_call_id, usage=usage)))
