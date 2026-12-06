"""Extract only provider token counts and technical response identifiers."""

import json
import re


MISSING = ('missing', None, None)
INVALID = ('invalid', None, None)
MAX_COUNTER = 2**31 - 1
MAX_SSE_LINE = 256 * 1024
RESPONSE_ID = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z')


def response_identifier(payload):
    identifier = payload.get('id') if isinstance(payload, dict) else None
    if isinstance(identifier, str) and RESPONSE_ID.fullmatch(identifier):
        return identifier
    return None


def extract_usage(payload):
    if not isinstance(payload, dict):
        return INVALID
    groq = payload.get('x_groq')
    candidates = (payload.get('usage'), groq.get('usage') if isinstance(groq, dict) else None)
    result = MISSING
    for usage in candidates:
        if usage is None:
            continue
        if not isinstance(usage, dict):
            return INVALID
        counters = (usage.get('prompt_tokens'), usage.get('completion_tokens'))
        if any(type(value) is not int or not 0 <= value <= MAX_COUNTER for value in counters):
            return INVALID
        reported = ('provider_reported', *counters)
        if result != MISSING and result != reported:
            return INVALID
        result = reported
    return result


class StreamUsage:
    def __init__(self):
        self.response_id = None
        self._conflicting_ids = False
        self._usage = MISSING
        self._done = False

    def observe(self, line):
        if self._done or not isinstance(line, str) or len(line) > MAX_SSE_LINE:
            return
        line = line.strip().removeprefix('data:').lstrip()
        if line == '[DONE]':
            self._done = True
            return
        if not line.startswith('{'):
            return
        try:
            payload = json.loads(line)
        except (ValueError, RecursionError):
            self._usage = INVALID
            return
        identifier = response_identifier(payload)
        if identifier is not None and not self._conflicting_ids:
            if self.response_id is not None and self.response_id != identifier:
                self._conflicting_ids = True
                self.response_id = None
            else:
                self.response_id = identifier
        usage = extract_usage(payload)
        if usage == MISSING:
            return
        if self._usage != MISSING and self._usage != usage:
            self._usage = INVALID
        else:
            self._usage = usage

    def finish(self):
        return self._usage if self._done else None
