import json
import re
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


PAYLOAD_MARKER = 'otsoos-observability-payload-canary'
TOOL_CALL_ID = 'call_' + PAYLOAD_MARKER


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
        values = {'zero': (0, 0), 'positive': (3, 5)}
        tokens = values.get(mode)
        usage = None if tokens is None else dict(prompt_tokens=tokens[0], completion_tokens=tokens[1], total_tokens=sum(tokens))
        completion = dict(id='chatcmpl-' + uuid.uuid4().hex, model='fixture', created=int(time.time()))
        if payload.get('stream'):
            common = dict(completion, object='chat.completion.chunk')
            chunks = [
                dict(common, choices=[dict(index=0, delta=dict(role='assistant', content='ok'), finish_reason=None)]),
                dict(common, choices=[dict(index=0, delta={}, finish_reason='stop')]),
            ]
            if mode != 'missing':
                chunks.append(dict(common, choices=[], usage=usage))
            body = ''.join('data: ' + json.dumps(chunk) + '\n\n' for chunk in chunks) + 'data: [DONE]\n\n'
            content_type = 'text/event-stream'
        else:
            completion.update(object='chat.completion', choices=[dict(index=0, message=reply, finish_reason=finish_reason)])
            if mode != 'missing':
                completion['usage'] = usage
            body = json.dumps(completion)
            content_type = 'application/json'
        encoded = body.encode()
        self.send_response(200)
        self.send_header('Content-Type', content_type)
        self.send_header('Content-Length', str(len(encoded)))
        self.end_headers()
        self.wfile.write(encoded)


if __name__ == '__main__':
    ThreadingHTTPServer(('', 8000), Fixture).serve_forever()
