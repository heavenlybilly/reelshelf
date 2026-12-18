#!/usr/bin/env python3
"""Read and update the single-line systemd EnvironmentFile used by ReelShelf."""

import base64
import json
import os
import pathlib
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request


def read_config(path):
    values = {}
    if not path.exists():
        return values
    for line in path.read_text().splitlines():
        line = line.strip()
        if not line or line.startswith(("#", ";")):
            continue
        key, value = line.split("=", 1)
        value = value.strip()
        values[key.strip()] = decode(value)
    return values


def decode(value):
    quote = value[0] if value.startswith(("'", '"')) else None
    if quote:
        if len(value) < 2 or not value.endswith(quote):
            raise ValueError("Unsupported multiline EnvironmentFile value")
        value = value[1:-1]
    if quote == "'":
        return value
    result = []
    index = 0
    while index < len(value):
        char = value[index]
        if char == "\\":
            if index + 1 == len(value):
                raise ValueError("Unsupported multiline EnvironmentFile value")
            following = value[index + 1]
            if quote is None or following in '\\"$`':
                char = following
                index += 1
        result.append(char)
        index += 1
    return "".join(result)


def update_config(path, updates):
    lines = path.read_text().splitlines() if path.exists() else []
    pending = dict(updates)
    result = []
    for line in lines:
        key = line.split("=", 1)[0].strip()
        if key in updates:
            if key in pending:
                value = pending.pop(key)
                if value is not None:
                    result.append(encode(key, value))
        else:
            result.append(line)
    result.extend(encode(key, value) for key, value in pending.items() if value is not None)
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as handle:
        temporary = pathlib.Path(handle.name)
        handle.write("\n".join(result) + "\n")
    try:
        temporary.chmod(0o600)
        os.replace(temporary, path)
    finally:
        temporary.unlink(missing_ok=True)


def encode(key, value):
    if any(char in value for char in "\r\n\0"):
        raise ValueError(f"Invalid EnvironmentFile value for {key}")
    value = value.replace("\\", "\\\\").replace('"', '\\"')
    return f'{key}="{value}"'


def rpc_check(config):
    url = config.get("TRANSMISSION_URL", "")
    if not url:
        print("Transmission не настроен.")
        return
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ("http", "https") or not parsed.hostname or parsed.username is not None:
        raise ValueError("Invalid Transmission RPC URL")
    headers = {"Content-Type": "application/json"}
    user = config.get("TRANSMISSION_USERNAME", "")
    password = config.get("TRANSMISSION_PASSWORD", "")
    if user or password:
        token = base64.b64encode(f"{user}:{password}".encode()).decode()
        headers["Authorization"] = f"Basic {token}"
    modern = False
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args, **kwargs):
            return None

    opener = urllib.request.build_opener(NoRedirect())
    for _ in range(3):
        body = {"jsonrpc": "2.0", "method": "session_get", "params": {}, "id": 1} if modern else {"method": "session-get", "arguments": {}}
        try:
            request = urllib.request.Request(url, data=json.dumps(body).encode(), headers=headers)
            with opener.open(request, timeout=5) as response:
                payload = json.load(response)
                success = isinstance(payload.get("result"), dict) if modern else payload.get("result") == "success"
                if success:
                    print("Transmission RPC доступен.")
                    return
                if not modern:
                    modern = True
                    continue
                raise RuntimeError("Unexpected RPC response")
        except urllib.error.HTTPError as error:
            session = error.headers.get("X-Transmission-Session-Id")
            if error.code == 409 and session:
                headers["X-Transmission-Session-Id"] = session
                version = error.headers.get("X-Transmission-Rpc-Version", "").split(".")[0]
                modern = modern or (version.isdigit() and int(version) >= 6)
            elif error.code == 401:
                raise RuntimeError("RPC отклонил учётные данные (401)") from None
            else:
                raise RuntimeError(f"RPC вернул HTTP {error.code}") from None
    raise RuntimeError("RPC не подтвердил запрос session-get")


def main():
    command, path, *args = sys.argv[1:]
    path = pathlib.Path(path)
    if command == "get":
        print(read_config(path).get(args[0], args[1] if len(args) > 1 else ""))
    elif command == "set":
        fields = sys.stdin.buffer.read().decode().split("\0")
        fields.pop()
        if len(fields) % 2:
            raise ValueError("Expected key/value pairs")
        update_config(path, dict(zip(fields[::2], fields[1::2])))
    elif command == "unset":
        update_config(path, dict.fromkeys(args))
    elif command == "rpc":
        rpc_check(read_config(path))
    else:
        raise ValueError("Unknown configuration command")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError) as error:
        # Avoid dumping a URL, password, token or full configuration on failure.
        if isinstance(error, RuntimeError):
            print(str(error), file=sys.stderr)
        else:
            print("Не удалось прочитать конфигурацию или подключиться к RPC.", file=sys.stderr)
        sys.exit(1)
