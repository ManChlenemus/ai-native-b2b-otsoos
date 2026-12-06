import argparse
import json
import re
import sys
import time
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import urlopen


PAYLOAD_MARKER = 'otsoos-observability-payload-canary'
GO_SERVICE = 'otsoos-gateway-check'
GATEWAY_OPERATIONS = ('litellm.request', 'POST /v1/chat/completions', 'POST /chat/completions', 'Received Proxy Server Request')


class IncompleteTrace(Exception):
    pass


class InvalidTrace(Exception):
    pass


def parent_id(span, trace_id):
    parents = [ref for ref in span.get('references') or [] if ref['refType'] == 'CHILD_OF']
    if len(parents) > 1 or any(ref['traceID'] != trace_id for ref in parents):
        raise InvalidTrace('a span has an invalid parent reference')
    return parents[0]['spanID'] if parents else None


def model_ancestor(span, spans, parents, model_ids):
    seen = {span['spanID']}
    parent = parents[span['spanID']]
    while parent in spans:
        if parent in seen:
            raise InvalidTrace('the span hierarchy contains a cycle')
        if parent in model_ids:
            return parent
        seen.add(parent)
        parent = parents[parent]
    return None


def tags(span):
    return {tag['key']: tag['value'] for tag in span.get('tags') or []}


def check_trace(document, trace_id, gateway_service, gateway_operations, marker):
    matching = [trace for trace in document.get('data') or [] if trace['traceID'] == trace_id]
    if not matching:
        raise IncompleteTrace('Jaeger has no trace for the requested ID yet')
    if len(matching) != 1:
        raise InvalidTrace('Jaeger returned multiple traces with the requested ID')
    trace, = matching
    if marker in json.dumps(trace, ensure_ascii=False):
        raise InvalidTrace('the synthetic payload marker is present in exported trace data')

    spans = {span['spanID']: span for span in trace['spans']}
    if len(spans) != len(trace['spans']) or any(span['traceID'] != trace_id for span in spans.values()):
        raise InvalidTrace('the trace contains duplicate spans or spans with a different trace ID')
    if any(not re.fullmatch(r'[0-9a-f]{16}', span_id) for span_id in spans):
        raise InvalidTrace('the trace contains an invalid span ID')
    parents = {span_id: parent_id(span, trace_id) for span_id, span in spans.items()}
    processes = trace['processes']

    def select(service, *operations):
        return [span for span in spans.values() if span['operationName'] in operations
                and processes[span['processID']]['serviceName'] == service]

    agents = select(GO_SERVICE, 'agent.run')
    models = sorted(select(GO_SERVICE, 'model.call'), key=lambda span: span['startTime'])
    tools = select(GO_SERVICE, 'tool.call')
    if len(agents) != 1 or len(models) != 2 or len(tools) != 1:
        raise IncompleteTrace('expected one Go agent.run, two model.call and one tool.call span')
    agent, = agents
    tool, = tools
    first, second = models
    if any(parents[span['spanID']] != agent['spanID'] for span in [*models, tool]):
        raise InvalidTrace('both Go model calls and the tool call must be children of agent.run')
    if tags(tool).get('tool_name') != 'get_challenge':
        raise InvalidTrace('the Go tool span does not identify get_challenge')
    if not first['startTime'] < tool['startTime'] < second['startTime']:
        raise InvalidTrace('the Go tool call must occur between the two model calls')
    if any(tags(span).get('outcome') != 'ok' for span in [agent, *models, tool]):
        raise InvalidTrace('the Go agent, model and tool calls must all succeed')
    call_ids = {tags(model).get('model_call_id') for model in models}
    if None in call_ids or '' in call_ids or len(call_ids) != 2:
        raise InvalidTrace('both Go model calls must have distinct model call IDs')

    gateway_spans = sorted(select(gateway_service, *gateway_operations), key=lambda span: span['startTime'])
    if len(gateway_spans) != 2:
        raise IncompleteTrace('expected two LiteLLM request spans in the Go trace')
    # Each service sees the two serial requests in the same order, even if their clocks differ.
    model_ids = [model['spanID'] for model in models]
    ancestors = [model_ancestor(span, spans, parents, model_ids) for span in gateway_spans]
    if ancestors != model_ids:
        raise IncompleteTrace('expected one LiteLLM request span to descend from each Go model call')
    return len(spans)


def read_jaeger(args, gateway_operations):
    url = f'{args.jaeger_url.rstrip("/")}/api/traces/{args.trace_id}?raw=true'
    deadline = time.monotonic() + args.wait_seconds
    while True:
        try:
            with urlopen(url, timeout=3) as response:
                return check_trace(json.load(response), args.trace_id, args.gateway_service, gateway_operations, args.marker)
        except IncompleteTrace as error:
            reason = str(error)
        except HTTPError as error:
            reason = f'Jaeger query returned HTTP {error.code}'
        except (URLError, TimeoutError):
            reason = 'the Jaeger query endpoint is unavailable'
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise IncompleteTrace(reason)
        time.sleep(min(1, remaining))


def main():
    parser = argparse.ArgumentParser(description='Verify the Go and LiteLLM tool turn in Jaeger.')
    parser.add_argument('--trace-id', required=True, type=str.lower)
    inputs = parser.add_mutually_exclusive_group(required=True)
    inputs.add_argument('--jaeger-url', help='base URL for the Jaeger query service')
    inputs.add_argument('--file', type=Path, help='saved JSON from Jaeger /api/traces/<trace_id>?raw=true')
    parser.add_argument('--gateway-service', default='litellm')
    parser.add_argument('--gateway-operation', choices=GATEWAY_OPERATIONS, help='require a specific LiteLLM request span name')
    parser.add_argument('--marker', default=PAYLOAD_MARKER)
    parser.add_argument('--wait-seconds', type=int, default=20, help='time to wait for all spans from Jaeger')
    args = parser.parse_args()
    if not re.fullmatch(r'[0-9a-f]{32}', args.trace_id) or not int(args.trace_id, 16):
        parser.error('--trace-id must be a nonzero 32-digit hexadecimal ID')
    if not args.marker or args.wait_seconds < 0:
        parser.error('--marker must be nonempty and --wait-seconds cannot be negative')
    gateway_operations = (args.gateway_operation,) if args.gateway_operation else GATEWAY_OPERATIONS
    try:
        if args.file is not None:
            with args.file.open(encoding='utf-8-sig') as source:
                count = check_trace(json.load(source), args.trace_id, args.gateway_service, gateway_operations, args.marker)
        else:
            count = read_jaeger(args, gateway_operations)
    except (IncompleteTrace, InvalidTrace) as error:
        sys.exit(f'Trace check failed: {error}')
    except (AttributeError, KeyError, OSError, TypeError, ValueError):
        sys.exit('Trace check failed: could not read a valid Jaeger trace document')
    print(f'PASS: shared Go and LiteLLM trace {args.trace_id} ({count} spans), payload marker absent')


if __name__ == '__main__':
    main()
