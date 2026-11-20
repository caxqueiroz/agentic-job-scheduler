"""Make the example jobs and test jobs importable as top-level modules."""

import sys
from pathlib import Path

SDK = Path(__file__).resolve().parents[1]

for path in (SDK / "src", SDK / "examples", SDK / "tests" / "jobs", SDK / "tests"):
    if str(path) not in sys.path:
        sys.path.insert(0, str(path))
