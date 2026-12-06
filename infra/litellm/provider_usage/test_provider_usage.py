import json
import unittest

from provider_usage import StreamUsage, extract_usage


class ExtractUsageTest(unittest.TestCase):
    def test_missing_and_null_leave_counts_unknown(self):
        fixtures = (
            {},
            {'usage': None},
            {'x_groq': {'usage': None}},
            {'choices': [{'usage': {'prompt_tokens': 3, 'completion_tokens': 5}}]},
        )
        for payload in fixtures:
            with self.subTest(payload=payload):
                self.assertEqual(extract_usage(payload), ('missing', None, None))

    def test_complete_counts_include_explicit_zero_and_groq_usage(self):
        cases = [
            ({'usage': {'prompt_tokens': 0, 'completion_tokens': 0}}, (0, 0)),
            ({'usage': None, 'x_groq': {'usage': {'prompt_tokens': 3, 'completion_tokens': 5}}}, (3, 5)),
            ({'usage': {'prompt_tokens': 2147483647, 'completion_tokens': 0}}, (2147483647, 0)),
        ]
        for payload, (input_tokens, output_tokens) in cases:
            with self.subTest(payload=payload):
                self.assertEqual(extract_usage(payload), ('provider_reported', input_tokens, output_tokens))

    def test_unusable_counters_never_become_zero_or_confirmed_counts(self):
        cases = [
            'invalid shape', [], {}, {'total_tokens': 8}, {'prompt_tokens': 3}, {'completion_tokens': 5},
            *({'prompt_tokens': count, 'completion_tokens': 5}
              for count in (None, -1, True, '3', 3.0, 2147483648)),
            {'prompt_tokens': 3, 'completion_tokens': False},
        ]
        for usage in cases:
            with self.subTest(usage=usage):
                self.assertEqual(extract_usage({'usage': usage}), ('invalid', None, None))

    def test_overlapping_usage_envelopes_must_agree(self):
        payload = {
            'usage': {'prompt_tokens': 3, 'completion_tokens': 5},
            'x_groq': {'usage': {'prompt_tokens': 3, 'completion_tokens': 5}},
        }
        self.assertEqual(extract_usage(payload), ('provider_reported', 3, 5))
        payload['x_groq']['usage']['completion_tokens'] = 6
        self.assertEqual(extract_usage(payload), ('invalid', None, None))


class StreamUsageTest(unittest.TestCase):
    def test_final_usage_survives_comments_and_empty_usage_frames(self):
        state = StreamUsage()
        marker = 'otsoos-observability-payload-canary'
        for line in (
            ': ' + marker + '\r\n',
            '',
            'data: ' + json.dumps({'id': 'chatcmpl-fixture_123', 'usage': None,
                                    'choices': [{'delta': {'content': marker}}]}),
            json.dumps({'id': 'chatcmpl-fixture_123', 'choices': [{'finish_reason': 'stop'}]}),
            'data: {"id":"chatcmpl-fixture_123","choices":[],"x_groq":{"usage":{"prompt_tokens":3,"completion_tokens":5}}}',
            'data: [DONE]',
        ):
            state.observe(line)
        self.assertEqual(state.finish(), ('provider_reported', 3, 5))
        self.assertEqual(state.response_id, 'chatcmpl-fixture_123')
        self.assertNotIn(marker, repr(vars(state)))

    def test_missing_usage_and_explicit_zero_remain_distinct_after_done(self):
        cases = [
            ('data: {"choices":[]}', ('missing', None, None)),
            ('data: {"choices":[],"usage":null}', ('missing', None, None)),
            ('data: {"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0}}',
             ('provider_reported', 0, 0)),
        ]
        for line, expected in cases:
            with self.subTest(line=line):
                state = StreamUsage()
                state.observe(line)
                state.observe('[DONE]')
                self.assertEqual(state.finish(), expected)

    def test_independent_partial_fragments_do_not_fabricate_confirmed_usage(self):
        state = StreamUsage()
        state.observe('data: {"usage":{"prompt_tokens":3}}')
        state.observe('data: {"usage":{"completion_tokens":5}}')
        state.observe('data: [DONE]')
        self.assertEqual(state.finish(), ('invalid', None, None))

    def test_repeated_complete_frames_are_not_added_and_conflicts_are_invalid(self):
        first = 'data: {"usage":{"prompt_tokens":3,"completion_tokens":5}}'
        cases = [
            (first, ('provider_reported', 3, 5)),
            ('data: {"usage":{"prompt_tokens":3,"completion_tokens":6}}', ('invalid', None, None)),
        ]
        for next_frame, expected in cases:
            with self.subTest(next_frame=next_frame):
                state = StreamUsage()
                state.observe(first)
                state.observe(next_frame)
                state.observe('data: [DONE]')
                self.assertEqual(state.finish(), expected)

    def test_incomplete_stream_leaves_evidence_unknown(self):
        for line in ('data: {"choices":[{"finish_reason":"stop"}]}',
                     'data: {"usage":{"prompt_tokens":3,"completion_tokens":5}}'):
            with self.subTest(line=line):
                state = StreamUsage()
                state.observe(line)
                self.assertIsNone(state.finish())

    def test_response_id_rejects_arbitrary_provider_content(self):
        state = StreamUsage()
        state.observe('data: {"id":"private content with spaces","choices":[]}')
        state.observe('data: [DONE]')
        self.assertIsNone(state.response_id)


if __name__ == '__main__':
    unittest.main()
