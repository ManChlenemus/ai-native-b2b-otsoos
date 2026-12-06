from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import time
import uuid


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        mode = payload['messages'][-1]['content']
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
            completion.update(object='chat.completion', choices=[dict(index=0, message=dict(role='assistant', content='ok'), finish_reason='stop')])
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


ThreadingHTTPServer(('', 8000), Fixture).serve_forever()
