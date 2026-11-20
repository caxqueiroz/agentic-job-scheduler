"""The committed fixtures the Go tests decode are what the SDK builds today."""

import json

import gen_fixtures


def test_fixtures_are_up_to_date() -> None:
    for name, content in gen_fixtures.fixtures().items():
        path = gen_fixtures.FIXTURES / name
        assert path.exists(), f"{path} is missing; run: uv run python tests/gen_fixtures.py"
        assert path.read_text(encoding="utf-8") == content, (
            f"{path} is out of date; run: uv run python tests/gen_fixtures.py"
        )


def test_explicit_defaults_fixture_keeps_the_linear_version() -> None:
    files = gen_fixtures.fixtures()
    linear = json.loads(files["linear.json"])
    explicit = json.loads(files["explicit_defaults.json"])
    assert explicit != linear
    assert explicit["version"] == linear["version"]
