"""Make the example jobs and test jobs importable as top-level modules, and
the examples as the ``examples`` package (as the worker image imports them).

``examples`` is a namespace package with two portions: the SDK's snippets in
``sdk/python/examples`` and the end-to-end examples in the repository's
``examples/``. The repository root goes last, so nothing there shadows the
SDK's modules.
"""

import sys
from pathlib import Path

SDK = Path(__file__).resolve().parents[1]
REPO = SDK.parents[1]

for path in (SDK, SDK / "src", SDK / "examples", SDK / "tests" / "jobs", SDK / "tests"):
    if str(path) not in sys.path:
        sys.path.insert(0, str(path))
if str(REPO) not in sys.path:
    sys.path.append(str(REPO))
