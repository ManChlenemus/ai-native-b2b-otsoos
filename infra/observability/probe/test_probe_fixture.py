import json
import unittest
from http.client import HTTPResponse
from io import BytesIO

from fixture import Fixture, PAYLOAD_MARKER


class InMemorySocket:
    def __init__(self, input_bytes):
        self.input_bytes = input_bytes
        self.output = BytesIO()

    def makefile(self, *_):
        return BytesIO(self.input_bytes)

    def sendall(self, block):
        self.output.write(block)


class QuietFixture(Fixture):
    def log_message(self, *_):
        pass


class ProbeFixtureTest(unittest.TestCase):
    def request(self, mode, *, stream=False):
        payload = dict(model='fixture', messages=[dict(role='user', content=mode)], stream=stream)
        body = json.dumps(payload).encode()
        request = InMemorySocket(
            b'POST /v1/chat/completions HTTP/1.0\r\nContent-Type: application/json\r\n'
            + f'Content-Length: {len(body)}\r\n\r\n'.encode()
            + body
        )
        QuietFixture(request, ('127.0.0.1', 0), None)
        response = HTTPResponse(InMemorySocket(request.output.getvalue()))
        response.begin()
        self.assertEqual(response.status, 200)
        return response

    def test_nonstreaming_usage_reaches_boundary_in_original_shape(self):
        expected = {
            'null': None,
            'zero': dict(prompt_tokens=0, completion_tokens=0, total_tokens=0),
            'positive': dict(prompt_tokens=3, completion_tokens=5, total_tokens=8),
            'partial': dict(prompt_tokens=3, total_tokens=8),
            'invalid': dict(prompt_tokens=-1, completion_tokens=5, total_tokens=4),
        }
        for mode, usage in expected.items():
            with self.subTest(mode=mode), self.request(mode) as response:
                self.assertEqual(json.load(response)['usage'], usage)
        with self.request('missing') as response:
            self.assertNotIn('usage', json.load(response))

    def test_stream_canary_and_comment_precede_final_usage(self):
        with self.request('fragmented', stream=True) as response:
            lines = [line.strip() for line in response if line.strip()]
        self.assertTrue(any(line.startswith(b':') for line in lines))
        data = [json.loads(line[6:]) for line in lines if line.startswith(b'data: {')]
        self.assertIn(PAYLOAD_MARKER, data[0]['choices'][0]['delta']['content'])
        self.assertEqual(data[-1]['usage'], dict(prompt_tokens=3, completion_tokens=5, total_tokens=8))
        self.assertEqual(lines[-1], b'data: [DONE]')

    def test_incomplete_stream_stops_before_usage_and_done(self):
        with self.request('incomplete', stream=True) as response:
            first = json.loads(response.readline()[6:])
            tail = response.read()
        self.assertEqual(first['choices'][0]['delta']['content'], 'ok')
        self.assertNotIn('usage', first)
        self.assertNotIn(b'usage', tail)
        self.assertNotIn(b'[DONE]', tail)


if __name__ == '__main__':
    unittest.main()
