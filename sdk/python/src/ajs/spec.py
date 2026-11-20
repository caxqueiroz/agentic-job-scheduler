"""The built job spec and its content-hash version."""

from __future__ import annotations

import copy
import hashlib
import json
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from ajs.jcs import JSONValue, canonical_bytes, canonicalize
from ajs.normalize import normalize_spec


def compute_version(document: Mapping[str, JSONValue]) -> str:
    """Return the version of a spec document: a SHA-256 of its canonical JSON.

    The document is first normalised as Go's protojson round trip does
    (defaults dropped, enum names, lowerCamelCase field names, protojson
    durations), and ``version`` itself is left out, so any spelling of the
    same spec gets the version the Go service computes.
    """
    body = normalize_spec({key: value for key, value in document.items() if key != "version"})
    return "sha256:" + hashlib.sha256(canonical_bytes(body)).hexdigest()


@dataclass(frozen=True)
class JobSpec:
    """A job spec in the proto3 JSON form of ``ajs.v1.JobSpec``."""

    document: Mapping[str, JSONValue]
    version: str

    @property
    def name(self) -> str:
        return str(self.document["name"])

    @property
    def task_ids(self) -> list[str]:
        tasks = self.document["tasks"]
        assert isinstance(tasks, list)
        return [str(t["id"]) for t in tasks if isinstance(t, Mapping)]

    def to_dict(self) -> dict[str, Any]:
        """Return the spec, version included, as plain JSON data (a copy)."""
        out: dict[str, Any] = copy.deepcopy(dict(self.document))
        out["version"] = self.version
        return out

    def to_json(self, *, indent: int | None = None) -> str:
        """Return the spec as JSON: canonical (RFC 8785) by default, or indented."""
        data = self.to_dict()
        if indent is None:
            return canonicalize(data)
        return json.dumps(data, indent=indent, sort_keys=True, ensure_ascii=False) + "\n"
