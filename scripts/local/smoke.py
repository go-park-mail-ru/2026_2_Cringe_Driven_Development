"""Проверяет вход, блокнот и вывод настоящего Python через локальный HTTPS API."""

import hashlib
import http.client
import json
import socket
import ssl
import subprocess
import time
from pathlib import Path
from uuid import uuid4


def request(service, method, path, status, token=None, body=None, etag=None):
    """Отправляет запрос c сертификатом BFF и возвращает JSON и ETag."""
    if isinstance(status, int):
        status = (status,)
    name = f"{service}.internal.cellestial.ru"
    default_port = {"identity": 8081, "workspace": 8082, "onlineconf": 8085}[service]
    port = int(CONFIG.get(f"{service.upper()}_HTTP_PORT", default_port))
    connection = http.client.HTTPSConnection(name, port, context=TLS, timeout=10)
    headers = {"X-BFF-Key": CONFIG["BFF_API_KEY"]}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if etag:
        headers["If-Match"] = etag
    if body is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(body)
    with (
        socket.create_connection(("127.0.0.1", port), timeout=10) as raw,
        TLS.wrap_socket(raw, server_hostname=name) as secure,
    ):
        connection.sock = secure
        connection.request(method, f"/api/v1{path}", body, headers)
        with connection.getresponse() as response:
            payload = response.read()
            if response.status not in status:
                raise RuntimeError(
                    f"{service} {method} {path}: HTTP {response.status}, expected {status}"
                )
            return (
                response.status,
                json.loads(payload) if payload else None,
                response.getheader("ETag"),
            )


def wait_state(path, token, want, pending, timeout):
    """Ожидает целевое состояние и прерывается при терминальной ошибке."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        _, record, _ = request("workspace", "GET", path, 200, token)
        if record["state"] == want:
            return record
        if record["state"] not in pending:
            raise RuntimeError(f"{path}: {record['state']}; {record.get('reason')}")
        time.sleep(1)
    raise RuntimeError(f"{path}: timeout waiting for {want}")


def main():
    """Создаёт одноразовый блокнот, запускает ячейку и останавливает сессию."""
    nonce = uuid4().hex
    credentials = {"login": f"smoke_{nonce[:16]}", "password": uuid4().hex}
    request("identity", "POST", "/auth/register", 201, body=credentials)
    _, login, _ = request("identity", "POST", "/auth/login", 200, body=credentials)
    token = login["tokens"]["access_token"]
    # Снимок OnlineConf прогревается фоновым воркером после готовности PostgreSQL и Redis.
    for _ in range(10):
        status, _, _ = request("onlineconf", "GET", "/onlineconf/me", (200, 503), token)
        if status == 200:
            break
        time.sleep(1)
    else:
        raise RuntimeError("OnlineConf snapshot is unavailable")
    _, notebook, _ = request(
        "workspace", "POST", "/notebooks", 201, token, {"name": "Local Python smoke"}
    )
    book = f"/notebooks/{notebook['id']}"
    request("workspace", "GET", book, 200, token)
    _, _, etag = request("workspace", "GET", f"{book}/content", 200, token)
    if not etag:
        raise RuntimeError("missing notebook content ETag")
    source = "print(6 * 7)"
    request(
        "workspace",
        "POST",
        f"{book}/content/cells",
        201,
        token,
        {"kind": "code", "source": source},
        etag,
    )
    _, content, _ = request("workspace", "GET", f"{book}/content", 200, token)
    cell = next(cell for cell in content["cells"] if cell["source"] == source)
    _, session, _ = request(
        "workspace",
        "POST",
        f"{book}/runtime-sessions",
        202,
        token,
        {"request_id": nonce, "language": "python"},
    )
    path = f"/runtime-sessions/{session['id']}"
    try:
        wait_state(
            path, token, "READY", {"PROVISIONING", "STARTING", "RECONNECTING"}, 180
        )
        request(
            "workspace",
            "POST",
            f"{path}/executions",
            202,
            token,
            {
                "execution_id": nonce,
                "cell_id": cell["id"],
                "source_hash": hashlib.sha256(source.encode()).hexdigest(),
                "timeout_seconds": 30,
            },
        )
        result = wait_state(
            f"{path}/executions/{nonce}", token, "SUCCEEDED", {"QUEUED", "RUNNING"}, 90
        )
        if not any(
            output.get("name") == "stdout" and output.get("text", "").strip() == "42"
            for output in result["outputs"]
        ):
            raise RuntimeError("Python stdout differs from 42")
        print("Python stdout: 42")
    except Exception:
        try:
            request("workspace", "POST", f"{path}/stop", 202, token)
        except (RuntimeError, OSError):
            pass
        raise
    request("workspace", "POST", f"{path}/stop", 202, token)
    wait_state(path, token, "STOPPED", {"STOPPING"}, 90)


if __name__ == "__main__":
    environment = subprocess.check_output(
        ["docker", "compose", "config", "--environment"], text=True
    )
    CONFIG = dict(
        line.split("=", 1) for line in environment.splitlines() if "=" in line
    )
    certificates = Path(".local/tls/bff")
    TLS = ssl.create_default_context(cafile=certificates / "ca.crt")
    TLS.load_cert_chain(certificates / "tls.crt", certificates / "tls.key")
    main()
