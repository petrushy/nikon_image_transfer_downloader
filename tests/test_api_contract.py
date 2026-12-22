"""The Python client must match specification/openapi.yaml. No network."""

import asyncio
import json

import httpx
import pytest

from nikon_downloader.api import NikonCloudClient
from nikon_downloader.auth import CapturedSession

# A login saved before upload_source_id_list became required.
OLD_BODY = {
    "country": "SE",
    "offset": 1,
    "limit": 20,
    "thirdpcs_list": [],
    "device_id_list": [],
    "file_format_id_list": [],
    "lifetime": 30,
    "sort_condition": "0",
    "sort_desc": "1",
}


def list_with(handler):
    async def run():
        transport = httpx.MockTransport(handler)
        async with httpx.AsyncClient(transport=transport) as http:
            session = CapturedSession(
                access_token="token",
                list_url="https://example.com/bff/transfer/list",
                list_body=OLD_BODY,
            )
            return await NikonCloudClient(session, http).list_images(1, 20)

    return asyncio.run(run())


@pytest.mark.parametrize("name", ["ListRequest", "ListResponse"])
def test_examples_match_their_schema(api, problems, name):
    example = api["components"]["schemas"][name]["example"]
    assert problems(name, example) == []


def test_old_request_is_rejected_by_the_schema(problems):
    assert any("upload_source_id_list" in p for p in problems("ListRequest", OLD_BODY))


def test_client_matches_the_spec(api, problems):
    response = api["components"]["schemas"]["ListResponse"]["example"]
    sent = []

    def handler(request):
        sent.append(request)
        return httpx.Response(200, json=response)

    [item] = list_with(handler)

    assert problems("ListRequest", json.loads(sent[0].content)) == []
    assert sent[0].headers["access_token"] == "token"
    assert item.name == "_NZF0001.NEF"
    assert item.original_file_url == "https://example.com/original"
    # Camera clock time is kept, whatever the local time zone.
    assert item.shooting_date.replace(tzinfo=None).isoformat() == "2026-12-22T11:05:14"


def test_error_code_is_shown():
    with pytest.raises(httpx.HTTPStatusError, match="E01_9001"):
        list_with(lambda _: httpx.Response(400, json={"error_code": "E01_9001"}))
