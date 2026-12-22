"""Compare specification/openapi.yaml with the real service.

Run with: uv run pytest --live
Read-only. Never prints tokens or image URLs.
"""

import re
import warnings

import httpx
import pytest

from nikon_downloader.auth import DEFAULT_USER_AGENT, AuthError
from nikon_downloader.config import load_settings
from nikon_downloader.sync import SyncEngine

pytestmark = pytest.mark.live

WEB_APP = "https://imagingcloud.nikon.com"


def test_web_app_sends_the_documented_fields(api):
    """Needs no login. Reads the field names from Nikon's own JavaScript."""
    headers = {"User-Agent": DEFAULT_USER_AGENT}
    with httpx.Client(headers=headers, follow_redirects=True, timeout=30) as http:
        page = http.get(f"{WEB_APP}/transfer/list/").raise_for_status().text
        for path in sorted(set(re.findall(r'/_next/static/[^"\\ ]+\.js', page))):
            script = http.get(WEB_APP + path).text
            found = re.search(
                r'JSON\.stringify\(\{([^{}]*)\}\)\}(?:(?!JSON\.stringify).){0,300}?'
                r'"bff/transfer/list"',
                script,
                re.S,
            )
            if found:
                break
        else:
            pytest.fail("List request not found in the web app; its code has changed")
    sent = set(re.findall(r"(?:^|,)(\w+):", found[1]))
    documented = set(api["components"]["schemas"]["ListRequest"]["properties"])
    assert sent == documented, (
        f"new: {sorted(sent - documented)}, gone: {sorted(documented - sent)}"
    )


@pytest.fixture(scope="module")
def live_session():
    import asyncio

    try:
        engine = SyncEngine(load_settings())
        return asyncio.run(engine.ensure_session(interactive=False))
    except AuthError:
        pytest.skip("Not logged in; run: nikon-downloader auth login")


@pytest.fixture(scope="module")
def live_response(api, live_session):
    response = httpx.post(
        live_session.list_url,
        json=api["components"]["schemas"]["ListRequest"]["example"],
        headers={
            "User-Agent": DEFAULT_USER_AGENT,
            "access_token": live_session.access_token,
        },
        timeout=30,
    )
    assert response.status_code == 200, f"HTTP {response.status_code}: {response.text[:300]}"
    return response.json()


def test_list_response_matches_the_spec(api, problems, live_response):
    assert problems("ListResponse", live_response) == []
    items = live_response["item_info"]["item_list"]
    if not items:
        pytest.skip("Request accepted, but no images are stored to check")
    known = set(api["components"]["schemas"]["Item"]["properties"])
    extra = {key for item in items for key in item} - known
    if extra:
        warnings.warn(f"Undocumented fields in list items: {sorted(extra)}")


def test_original_file_supports_head_and_range(live_response):
    items = live_response["item_info"]["item_list"]
    if not items:
        pytest.skip("No images are stored to check")
    url = items[0]["original_file_url"]
    headers = {"User-Agent": DEFAULT_USER_AGENT}
    head = httpx.head(url, headers=headers, timeout=30)
    part = httpx.get(url, headers={**headers, "Range": "bytes=100-199"}, timeout=30)
    # Compare plain values so that a failure cannot print the secret URL.
    assert (head.status_code, part.status_code) == (200, 206)
    assert int(head.headers["Content-Length"]) > 0
    assert len(part.content) == 100
