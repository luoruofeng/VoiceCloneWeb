"""Structured logging and trace context helpers."""

from __future__ import annotations

import json
import logging
import sys
import time
from contextlib import contextmanager

_TRACE_ID = "-"
_REQUEST_ID = "-"
_TASK_ID = "-"


def configure(level: str = "info") -> None:
    root = logging.getLogger()
    root.handlers.clear()
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(_JsonFormatter())
    root.addHandler(handler)
    root.setLevel(getattr(logging, level.upper(), logging.INFO))


class _JsonFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        payload = {
            "ts": time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(record.created)),
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
            "logger": record.name,
            "trace_id": getattr(record, "trace_id", _TRACE_ID),
            "request_id": getattr(record, "request_id", _REQUEST_ID),
            "task_id": getattr(record, "task_id", _TASK_ID),
            "engine": getattr(record, "engine", ""),
        }
        for key, value in getattr(record, "extra_fields", {}).items():
            payload[key] = value
        if record.exc_info:
            payload["exc"] = self.formatException(record.exc_info)
        return json.dumps(payload, ensure_ascii=False)


def bind(trace_id: str, request_id: str, task_id: str = "", engine: str = "") -> None:
    """Attach request identifiers to every log record in this thread."""
    global _TRACE_ID, _REQUEST_ID, _TASK_ID
    _TRACE_ID = trace_id or "-"
    _REQUEST_ID = request_id or "-"
    _TASK_ID = task_id or "-"


def child_logger(name: str, **fields) -> logging.LoggerAdapter:
    return logging.LoggerAdapter(logging.getLogger(name), {"extra_fields": fields})


def parse_traceparent(metadata) -> tuple[str, str]:
    """Extract (trace_id, request_id) from gRPC metadata.

    The Go control plane sends ``traceparent`` (W3C) and ``x-request-id``.
    """
    trace_id, request_id = "-", "-"
    for item in metadata or ():
        if not isinstance(item, tuple) or len(item) != 2:
            continue
        key, value = item
        if key == "traceparent":
            parts = value.split("-")
            if len(parts) == 4:
                trace_id = parts[1]
        elif key == "x-request-id":
            request_id = value
    return trace_id, request_id


@contextmanager
def bound_context(trace_id: str, request_id: str, task_id: str = "", engine: str = ""):
    previous = (_TRACE_ID, _REQUEST_ID, _TASK_ID)
    bind(trace_id, request_id, task_id, engine)
    try:
        yield
    finally:
        bind(previous[0], previous[1], previous[2])
