"""The service-auth v1 contract that tool tasks' caller assertions follow.

``contracts/serviceauth/v1/vectors.json`` is copied byte for byte from the
repository, path and commit named in ``SOURCE`` next to it; never edit it by
hand. Its keys are test-only.
"""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from typing import Any

CONTRACT = Path(__file__).parent / "contracts" / "serviceauth" / "v1"


def source() -> dict[str, str]:
    out: dict[str, str] = {}
    for line in (CONTRACT / "SOURCE").read_text(encoding="utf-8").splitlines():
        key, sep, value = line.partition(":")
        if sep:
            out[key.strip()] = value.strip()
    return out


def vectors() -> dict[str, Any]:
    data: dict[str, Any] = json.loads((CONTRACT / "vectors.json").read_bytes())
    return data


def test_the_vectors_match_their_source_pin() -> None:
    pin = source()
    assert set(pin) >= {"repository", "path", "commit", "sha256"}
    assert pin["path"] == "contracts/serviceauth/v1/vectors.json"
    assert len(pin["commit"]) == 40
    digest = hashlib.sha256((CONTRACT / "vectors.json").read_bytes()).hexdigest()
    assert digest == pin["sha256"]


def test_the_vectors_are_test_only_version_1() -> None:
    data = vectors()
    assert data["version"] == 1 and data["test_only"] is True
    assert data["vectors"], "no vectors"
