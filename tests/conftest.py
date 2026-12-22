from pathlib import Path

import pytest
import yaml
from jsonschema import Draft202012Validator

SPEC = Path(__file__).parents[1] / "specification" / "openapi.yaml"


def pytest_addoption(parser):
    parser.addoption(
        "--live", action="store_true", help="also check the real Nikon API"
    )


def pytest_collection_modifyitems(config, items):
    if not config.getoption("--live"):
        skip = pytest.mark.skip(reason="needs --live")
        for item in items:
            if "live" in item.keywords:
                item.add_marker(skip)


@pytest.fixture(scope="session")
def api():
    return yaml.safe_load(SPEC.read_text(encoding="utf-8"))


@pytest.fixture(scope="session")
def problems(api):
    """Return a function listing how a value differs from a named schema.

    Messages name the field but not its value: responses hold secret URLs.
    """

    def check(name, value):
        schema = {"$ref": f"#/components/schemas/{name}", **api}
        out = []
        for e in Draft202012Validator(schema).iter_errors(value):
            detail = (
                e.message
                if e.validator in ("required", "additionalProperties")
                else f"fails {e.validator}: {e.validator_value}"
            )
            out.append(f"{e.json_path}: {detail}")
        return out

    return check
