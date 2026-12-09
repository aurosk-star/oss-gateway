#!/usr/bin/env python3
"""Exercise the published Web and S3 listeners of a disposable release stack."""

import hashlib
import http.cookiejar
import json
import os
import pathlib
import re
import secrets
import subprocess
import tempfile
import urllib.error
import urllib.request


def smoke(workdir):
    web_url = os.environ["APP_URL"].rstrip("/")
    endpoint = os.environ["S3_ENDPOINT"]
    admin_password = os.environ["DEFAULT_ADMIN_PASSWORD"]
    admin = urllib.request.build_opener(
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )

    def call(path, payload=None, method=None, status=200, raw=False):
        request = urllib.request.Request(
            web_url + path,
            headers={"Content-Type": "application/json"} if payload is not None else {},
            data=json.dumps(payload).encode() if payload is not None else None,
            method=method,
        )
        try:
            response = admin.open(request, timeout=20)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            if response.status != status:
                raise RuntimeError(f"{method or 'request'} {path.split('?')[0]}: expected {status}, got {response.status}")
            body = response.read()
            if raw:
                return body
            return json.loads(body)["data"]

    call("/api/login", {"username": "admin", "password": admin_password})
    assert call("/api/s3/config")["enabled"], "S3 listener is disabled"
    call("/api/settings/update", {"changes": {"file_upload_allowed_types": "*", "file_upload_max_size": 64 << 20}})
    bucket_name = "release-smoke-" + secrets.token_hex(6)
    bucket = call("/api/s3/buckets", {"name": bucket_name})
    key_result = call("/api/s3/credentials", {
        "bucket_id": bucket["id"],
        "label": "release smoke",
        "read": True,
        "write": True,
        "delete": True,
    })
    assert all("secret_key" not in key for key in call("/api/s3/credentials"))

    aws_config = workdir / "aws-config"
    aws_config.write_text(
        "[default]\nregion = us-east-1\ns3 =\n"
        "    addressing_style = path\n"
        "    multipart_threshold = 8MB\n"
        "    multipart_chunksize = 8MB\n"
    )
    aws_env = dict(
        os.environ,
        AWS_ACCESS_KEY_ID=key_result["access_key"],
        AWS_SECRET_ACCESS_KEY=key_result["secret_key"],
        AWS_CONFIG_FILE=str(aws_config),
        AWS_EC2_METADATA_DISABLED="true",
        AWS_DEFAULT_REGION="us-east-1",
        AWS_PAGER="",
    )

    def s3(*args, success=True):
        result = subprocess.run(
            ["aws", "--endpoint-url", endpoint, *args],
            env=aws_env,
            capture_output=True,
            text=True,
            timeout=120,
        )
        if (result.returncode == 0) != success:
            error = re.search(r"An error occurred \(([A-Za-z0-9]+)\)", result.stderr)
            code = f" ({error[1]})" if error else ""
            raise RuntimeError(f"AWS CLI operation {args[:2]} returned {result.returncode}{code}")
        return result.stdout

    fixture = workdir / "object.bin"
    with fixture.open("wb") as file:
        file.truncate(32 << 20)
    key = "中文目录/文件 + %.bin"
    address = f"s3://{bucket_name}/{key}"

    assert bucket_name in [item["Name"] for item in json.loads(s3("s3api", "list-buckets"))["Buckets"]]
    s3("s3", "cp", str(fixture), address, "--no-progress")
    head = json.loads(s3("s3api", "head-object", "--bucket", bucket_name, "--key", key))
    assert head["ContentLength"] == fixture.stat().st_size
    assert head["ETag"].endswith('-4"'), "The release smoke must exercise multipart upload"
    listed = json.loads(s3("s3api", "list-objects-v2", "--bucket", bucket_name, "--prefix", "中文目录/"))
    assert [item["Key"] for item in listed["Contents"]] == [key]

    output = workdir / "retrieved.bin"
    s3("s3api", "get-object", "--bucket", bucket_name, "--key", key, str(output))
    assert hashlib.sha256(output.read_bytes()).digest() == hashlib.sha256(fixture.read_bytes()).digest()
    range_output = workdir / "range.bin"
    s3("s3api", "get-object", "--bucket", bucket_name, "--key", key, "--range", "bytes=0-7", str(range_output))
    assert range_output.read_bytes() == fixture.read_bytes()[:8]

    copy_key = "copied/" + key
    copy_source = f"{bucket_name}/{key}"
    s3("s3api", "copy-object", "--copy-source", copy_source, "--bucket", bucket_name, "--key", copy_key)
    signed_url = s3("s3", "presign", f"s3://{bucket_name}/{copy_key}", "--expires-in", "60").strip()
    request = urllib.request.Request(signed_url, headers={"Range": "bytes=65530-65550"})
    with urllib.request.urlopen(request, timeout=15) as response:
        assert response.status == 206
        assert response.read() == fixture.read_bytes()[65530:65551]
    s3("s3api", "delete-object", "--bucket", bucket_name, "--key", copy_key)

    def matches_object(row):
        return row.get("s3_bucket") == bucket_name and row.get("s3_key") == key

    current = next(row for row in call("/api/files")["files"] if matches_object(row))
    share = call(f"/api/files/{current['id']}/shares", {"expires_in": 3600}, status=201)
    assert hashlib.sha256(call(share["url"], raw=True)).digest() == hashlib.sha256(fixture.read_bytes()).digest()
    fixture.write_bytes(b"replacement\n")
    s3("s3api", "put-object", "--bucket", bucket_name, "--key", key, "--body", str(fixture))
    call(share["url"], status=404, raw=True)
    current = next(row for row in call("/api/files")["files"] if matches_object(row))
    assert call(f"/api/files/{current['id']}/download", raw=True) == fixture.read_bytes()
    call(f"/api/files/{current['id']}", method="DELETE")
    assert not any(matches_object(row) for row in call("/api/files")["files"])
    s3("s3api", "head-object", "--bucket", bucket_name, "--key", key, success=False)

    call(f"/api/s3/credentials/{key_result['id']}", method="DELETE")
    s3("s3api", "list-buckets", success=False)
    print("Release S3 multipart, copy, presign, Range, file library, shares, overwrite, deletion and revocation passed.")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="release-s3-smoke-") as directory:
        smoke(pathlib.Path(directory))
