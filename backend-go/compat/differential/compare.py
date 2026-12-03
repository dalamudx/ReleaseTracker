"""Compare isolated runs without printing SQL rows, HTTP content, or secret values."""

import argparse
from collections import Counter
from contextlib import closing
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import sqlite3


NOW = datetime(2000, 1, 1, tzinfo=timezone.utc)


def encode(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False)


def digest(data):
    return hashlib.sha256(data).hexdigest()


class Replay:
    """Inject request into an adapter in place of a real outbound transport."""

    def __init__(self, exchanges):
        self.exchanges = exchanges
        self.effects = []

    def request(self, method, url, body=b""):
        key = (method, url, digest(body))
        responses = self.exchanges.get(key, ())
        index = self.effects.count(key)
        self.effects.append(key)
        if index >= len(responses):
            raise AssertionError("unexpected outbound call; no live fallback")
        return responses[index]

    def counts(self):
        return {digest(encode(k).encode()): v for k, v in Counter(self.effects).items()}


def headers(pairs):
    # Preserve presence, repeated fields and value order. Only the transport Date
    # value is volatile. Never discard request IDs, business dates, or a cookie.
    grouped = {}
    for name, value in pairs:
        name = name.lower()
        grouped.setdefault(name, []).append("<http-date>" if name == "date" else value)
    return grouped


def database(path):
    def quote(name):
        return '"' + name.replace('"', '""') + '"'

    def sql_value(v):
        return ["blob", v.hex()] if isinstance(v, bytes) else v

    with closing(sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)) as db:
        db.execute("BEGIN")
        tables = [
            r[0]
            for r in db.execute(
                "SELECT name FROM sqlite_schema WHERE type='table' ORDER BY name"
            )
        ]
        result = {}
        for table in tables:
            cursor = db.execute("SELECT * FROM " + quote(table))
            rows = Counter(
                digest(encode([sql_value(v) for v in row]).encode()) for row in cursor
            )
            result[table] = ([col[0] for col in cursor.description], rows)
        return result


def diff(left_db, right_db, left_trace, right_trace):
    problems = []
    left, right = database(left_db), database(right_db)
    for name in sorted(left.keys() | right.keys()):
        if left.get(name) != right.get(name):
            problems.append("database." + name)

    def normalize(trace):
        if (
            set(trace) != {"responses", "effects", "clock"}
            or trace["clock"] != NOW.isoformat()
        ):
            raise ValueError("invalid trace or non-frozen clock")
        if not isinstance(trace["effects"], dict) or any(
            type(v) is not int or v < 1 for v in trace["effects"].values()
        ):
            raise ValueError("expected positive side-effect counts")
        responses = []
        for r in trace["responses"]:
            if set(r) != {"status", "headers", "body"}:
                raise ValueError("incomplete response")
            responses.append((r["status"], headers(r["headers"]), encode(r["body"])))
        return responses

    a, b = normalize(left_trace), normalize(right_trace)
    if len(a) != len(b):
        problems.append("http.response-count")
    for i, (x, y) in enumerate(zip(a, b)):
        for j, key in enumerate(("status", "headers", "body")):
            if x[j] != y[j]:
                problems.append(f"http[{i}].{key}")
    if left_trace["effects"] != right_trace["effects"]:
        problems.append("outbound.counts")
    return problems


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    for name in ("left_db", "right_db", "left_trace", "right_trace"):
        p.add_argument(name, type=Path)
    args = p.parse_args()
    differences = diff(
        args.left_db,
        args.right_db,
        *(
            json.loads(path.read_bytes())
            for path in (args.left_trace, args.right_trace)
        ),
    )
    print(json.dumps({"differences": differences}))
    raise SystemExit(bool(differences))
