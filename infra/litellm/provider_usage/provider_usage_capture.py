"""Groq response observer for the pinned LiteLLM v1.112.2 adapter."""

import functools
import logging
import os
import queue
import re
import threading
import time

from httpx import ResponseNotRead
from litellm.integrations.custom_logger import CustomLogger
from litellm.llms.groq.chat.transformation import GroqChatConfig

from provider_usage import StreamUsage, extract_usage, response_identifier


LOGGER = logging.getLogger(__name__)
CALL_ID = re.compile(r'[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\Z')
MAX_JSON_BYTES = 4 * 1024 * 1024
INSERT = """
    INSERT INTO observability.provider_usage_observation AS stored
        (gateway_call_id, response_id, usage_status, input_tokens, output_tokens)
    VALUES (%s, %s, %s, %s, %s)
    ON CONFLICT (gateway_call_id, response_id) DO UPDATE SET
        usage_status = 'invalid', input_tokens = NULL, output_tokens = NULL
    WHERE (stored.usage_status, stored.input_tokens, stored.output_tokens)
        IS DISTINCT FROM (EXCLUDED.usage_status, EXCLUDED.input_tokens, EXCLUDED.output_tokens)
"""


class EvidenceWriter:
    def __init__(self, database_url):
        self.database_url = database_url
        self.pending = queue.Queue(maxsize=256)
        self.last_warning = None
        threading.Thread(target=self._write, name='provider-usage', daemon=True).start()

    def _warn(self, reason):
        now = time.monotonic()
        if self.last_warning is None or now - self.last_warning >= 30:
            self.last_warning = now
            LOGGER.warning('provider_usage_evidence_unavailable: %s', reason)

    def record(self, call_id, response_id, usage):
        if not isinstance(call_id, str) or not CALL_ID.fullmatch(call_id) or response_id is None or usage is None:
            return
        try:
            self.pending.put_nowait((call_id, response_id, *usage))
        except queue.Full:
            self._warn('queue_full')

    def _write(self):
        import psycopg

        connection = None
        while True:
            evidence = self.pending.get()
            for _ in range(2):
                try:
                    if connection is None:
                        connection = psycopg.connect(self.database_url, autocommit=True, connect_timeout=2,
                                                     options='-c statement_timeout=1000 -c lock_timeout=1000')
                    connection.execute(INSERT, evidence)
                    break
                except psycopg.Error as error:
                    if connection is not None:
                        connection.close()
                        connection = None
                    self._warn(error.sqlstate or type(error).__name__)


def observe_stream(stream, save):
    for line in stream:
        save(line)
        yield line


async def observe_async_stream(stream, save):
    async for line in stream:
        save(line)
        yield line


def install(writer):
    transform = GroqChatConfig.transform_response
    iterator = GroqChatConfig.get_model_response_iterator_for_request

    @functools.wraps(transform)
    def observe_response(self, model, raw_response, model_response, logging_obj, *args, **kwargs):
        evidence = None
        try:
            if len(raw_response.content) <= MAX_JSON_BYTES:
                payload = raw_response.json()
                evidence = (response_identifier(payload), extract_usage(payload))
        except (ValueError, RecursionError, ResponseNotRead):
            pass
        result = transform(self, model, raw_response, model_response, logging_obj, *args, **kwargs)
        if evidence is not None:
            writer.record(logging_obj.litellm_call_id, *evidence)
        return result

    @functools.wraps(iterator)
    def observe_iterator(self, streaming_response, sync_stream, json_mode, optional_params, logging_obj=None):
        if logging_obj is not None:
            state = StreamUsage()
            saved = False

            def save(line):
                nonlocal saved
                state.observe(line)
                usage = state.finish()
                if usage is not None and not saved:
                    writer.record(logging_obj.litellm_call_id, state.response_id, usage)
                    saved = True

            if sync_stream and hasattr(streaming_response, '__next__'):
                streaming_response = observe_stream(streaming_response, save)
            elif not sync_stream and hasattr(streaming_response, '__aiter__'):
                streaming_response = observe_async_stream(streaming_response, save)
        return iterator(self, streaming_response, sync_stream, json_mode, optional_params, logging_obj)

    observe_response._otsoos_provider_usage = True
    GroqChatConfig.transform_response = observe_response
    GroqChatConfig.get_model_response_iterator_for_request = observe_iterator


class ProviderUsageCallback(CustomLogger):
    def __init__(self):
        super().__init__()
        if os.environ.get('OTSOOS_PROVIDER_USAGE_CAPTURE') != '1':
            return
        # LiteLLM and Prisma may add driver-specific parameters to DATABASE_URL.
        database_url = os.environ.get('OTSOOS_PROVIDER_USAGE_DATABASE_URL')
        if not database_url:
            LOGGER.warning('provider_usage_evidence_unavailable')
            return
        if not getattr(GroqChatConfig.transform_response, '_otsoos_provider_usage', False):
            install(EvidenceWriter(database_url))


proxy_handler = ProviderUsageCallback()
