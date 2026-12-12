"""Comparison classes from the pinned release; do not use Python packaging order alone."""

from itertools import groupby
import json
from releasetracker.versioning import parsed_version

samples = [
    "",
    "latest",
    "v",
    "1.0.0-01",
    "bad1.0",
    "1..2",
    "1+bad..meta",
    "v-1",
    "1.0.0-rc.0",
    "1.0.0-rc.1",
    "1.0.0-rc.11",
    "1.0.0-rc.2",
    "1.0rc2",
    "v1.0.dev1",
    "1.0a0",
    "1.0b0",
    "1.0beta1",
    "1.0.0-beta.1",
    "1.0c2",
    "1.0b1.dev9",
    "1.0b1.post4",
    "1.0b01",
    "1!0",
    "2!0.1",
    "100000000000000000000",
    "00001.00",
    "release/1.0",
    "VERSION/v1.0.0",
    "1",
    "1.0.0",
    "1.0.0.0",
    "1.0.0.1",
    "1.0.post0",
    "1.0.post2",
    "1.0-03",
    "1.0.rev3",
    "1.0R4",
    "1.0.post3.dev1",
    "1.0.0+abc.1",
    "1.0+abc_2",
    "1.0.0-0",
    "1.0.0-A",
    "1.0.0-a",
    "1.0.0-A.2",
    "1.0.0-RC.1+ignored",
    "  v01.02.03  ",
    "version/release/1.2",
    "V2",
    "1.0.0-0.foo",
    "1.0.0-00.foo",
    "2.0.0-alpine3.19",
    "1.2.3-1",
    "1!2.3.4b.dev",
    "1٢.0.0",
    "2𝟛.4.5",
    "12.0.0",
    "23.4.5",
    "٢.0.0",
    "2.0.0+K",
    "2.0+K",
]
valid = sorted(
    (v for v in samples if parsed_version(v) is not None), key=parsed_version
)
print(
    json.dumps(
        {
            "invalid": [v for v in samples if parsed_version(v) is None],
            "ordered": [list(g) for _, g in groupby(valid, key=parsed_version)],
        },
        indent=2,
    )
)
