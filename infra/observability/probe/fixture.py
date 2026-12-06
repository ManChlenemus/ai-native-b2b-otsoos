import json
import re
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


PAYLOAD_MARKER = 'otsoos-observability-payload-canary'
TOOL_CALL_ID = 'call_' + PAYLOAD_MARKER
POSITIVE_USAGE = dict(prompt_tokens=3, completion_tokens=5, total_tokens=8)
USAGE_BY_MODE = {
    'positive': POSITIVE_USAGE,
    'zero': dict(prompt_tokens=0, completion_tokens=0, total_tokens=0),
    'partial': dict(prompt_tokens=3, total_tokens=8),
    'invalid': dict(prompt_tokens=-1, completion_tokens=5, total_tokens=4),
    'fragmented': POSITIVE_USAGE,
    'cancelled': POSITIVE_USAGE,
}


def stream_event(chunk):
    return 'data: ' + json.dumps(chunk) + '\n\n'


def challenge_reply(message):
    if message['role'] == 'user':
        tool_call = dict(id=TOOL_CALL_ID, type='function', function=dict(name='get_challenge', arguments='{}'))
        return dict(role='assistant', content=PAYLOAD_MARKER, tool_calls=[tool_call]), 'tool_calls'
    if message['role'] != 'tool' or message.get('tool_call_id') != TOOL_CALL_ID:
        raise ValueError('expected the fixture tool result')
    result = json.loads(message['content'])
    if not isinstance(result, dict) or result.get('status') != 'ok':
        raise ValueError('expected a successful tool result')
    value = result.get('data')
    if not isinstance(value, str) or not re.fullmatch(r'[0-9a-f]{32}', value):
        raise ValueError('expected the challenge value')
    return dict(role='assistant', content=value), 'stop'


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        message = payload['messages'][-1]
        mode = message['content']
        reply = dict(role='assistant', content='ok')
        finish_reason = 'stop'
        if any(tool.get('function', {}).get('name') == 'get_challenge' for tool in payload.get('tools', [])):
            if payload.get('stream'):
                self.send_error(400, 'The challenge fixture requires a non-streaming request')
                return
            try:
                reply, finish_reason = challenge_reply(message)
            except (TypeError, ValueError):
                self.send_error(400, 'Unexpected challenge fixture request')
                return
            mode = 'positive'
        usage = USAGE_BY_MODE.get(mode)
        completion = dict(id='chatcmpl-' + uuid.uuid4().hex, model='fixture', created=int(time.time()))
        tail = ''
        if payload.get('stream'):
            common = dict(completion, object='chat.completion.chunk')
            content_type = 'text/event-stream'
            content = PAYLOAD_MARKER if mode == 'fragmented' else 'ok'
            first = dict(common, choices=[dict(index=0, delta=dict(role='assistant', content=content), finish_reason=None)])
            if mode == 'fragmented':
                first['usage'] = None
            body = stream_event(first)
            if mode == 'fragmented':
                body = ': ' + PAYLOAD_MARKER + '\n\n' + body
            if mode != 'incomplete':
                tail = stream_event(dict(common, choices=[dict(index=0, delta={}, finish_reason='stop')]))
                if mode != 'missing':
                    tail += stream_event(dict(common, choices=[], usage=usage))
                tail += 'data: [DONE]\n\n'
        else:
            completion.update(object='chat.completion', choices=[dict(index=0, message=reply, finish_reason=finish_reason)])
            if mode != 'missing':
                completion['usage'] = usage
            body = json.dumps(completion)
            content_type = 'application/json'
        encoded = body.encode()
        encoded_tail = tail.encode()
        self.send_response(200)
        self.send_header('Content-Type', content_type)
        self.send_header('Content-Length', str(len(encoded) + len(encoded_tail)))
        self.end_headers()
        try:
            self.wfile.write(encoded)
            if encoded_tail:
                if mode == 'cancelled':
                    self.wfile.flush()
                    time.sleep(2)
                self.wfile.write(encoded_tail)
        except ConnectionError:
            return


if __name__ == '__main__':
    ThreadingHTTPServer(('', 8000), Fixture).serve_forever()
