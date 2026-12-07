#!/usr/bin/env python3
"""Проверяет API на одноразовых данных и измеряет серию чтений."""

import argparse
import concurrent.futures
import http.cookiejar
import json
import pathlib
import secrets
import subprocess
import time
import urllib.error
import urllib.request


def request(client, method, url, status, data=None, token=None):
    """Проверяет HTTP-статус и возвращает JSON и заголовки ответа."""
    headers = {"Content-Type": "application/json"} if data is not None else {}
    if token:
        headers["Authorization"] = token
    body = json.dumps(data).encode() if data is not None else None
    start = time.perf_counter()
    req = urllib.request.Request(url, body, headers, method=method)
    try:
        response = client.open(req, timeout=5)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        payload = response.read()
        if response.status != status:
            raise RuntimeError(f"{method} {req.selector}: HTTP {response.status}, ожидался {status}")
        result = json.loads(payload) if payload else None
        return result, response.headers, (time.perf_counter() - start) * 1000


def check_input_and_ownership(client, base, notebook_url, token):
    """Проверяет границы HTTP-контракта и доступ к чужому блокноту."""
    request(client, "POST", base + "/auth/login", 400, {"login": "hw'quote", "password": "testvalue"})
    request(client, "POST", base + "/notebooks", 400, {"name": "a" * 129}, token)
    request(client, "GET", base + "/notebooks/0", 400, token=token)
    request(client, "POST", notebook_url + "/cells", 400, {"kind": "raw"}, token)
    print("Формат логина, длина имени, диапазон ID и вид ячейки проверены, HTTP 400.")

    guest = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
    )
    credentials = {"login": "hw" + secrets.token_hex(5), "password": secrets.token_hex(14)}
    _, headers, _ = request(guest, "POST", base + "/auth/register", 201, credentials)
    guest_token = headers["Authorization"]
    request(guest, "GET", notebook_url, 404, token=guest_token)
    request(guest, "POST", notebook_url + "/cells", 404, {"kind": "code"}, guest_token)
    request(guest, "POST", base + "/auth/logout", 204)
    print("Чтение чужого блокнота и добавление ячейки в него вернули HTTP 404.")


def check_lock(client, url, token):
    """Проверяет ответ API при блокировке и после её снятия."""
    stand = pathlib.Path(__file__).with_name("stand").resolve()
    holder = subprocess.Popen(
        [stand, "exec", "-T", "--user", "postgres", "db",
         "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "app_db"],
        text=True,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
    )
    try:
        holder.stdin.write(
            "BEGIN; SET LOCAL lock_timeout = '2s'; "
            "LOCK TABLE public.notebooks IN ACCESS EXCLUSIVE MODE;\n"
            "\\echo locked\n"
        )
        holder.stdin.flush()
        if holder.stdout.readline().strip() != "locked":
            raise RuntimeError("не удалось захватить тестовую блокировку")
        error, _, elapsed = request(client, "GET", url, 500, token=token)
        assert error["message"] == "internal server error"
    finally:
        holder.communicate(timeout=5)  # EOF откатывает транзакцию и снимает блокировку.
    if holder.returncode != 0:
        raise RuntimeError("сессия тестовой блокировки завершилась с ошибкой")
    request(client, "GET", url, 200, token=token)
    print(f"При блокировке API вернул HTTP 500 за {elapsed:.1f} мс, после снятия — HTTP 200.")


def main():
    """Выполняет пользовательский сценарий и при необходимости серию чтений."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="http://127.0.0.1:18083")
    parser.add_argument("--seconds", type=int, default=0, help="длительность чтений при 8 запросах/с")
    parser.add_argument("--check-lock", action="store_true", help="проверить обработку блокировки API")
    args = parser.parse_args()
    base = args.url.rstrip("/") + "/api/v1"
    client = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
    )
    credentials = {"login": "hw" + secrets.token_hex(5), "password": secrets.token_hex(14)}
    _, _, register_ms = request(client, "POST", base + "/auth/register", 201, credentials)
    _, headers, login_ms = request(client, "POST", base + "/auth/login", 200, credentials)
    token = headers["Authorization"]
    assert token and token.startswith("Bearer ")
    person, _, _ = request(client, "GET", base + "/users/me", 200, token=token)
    assert person["login"] == credentials["login"]

    names = (
        "Учебный блокнот",
        "O'Reilly",
        "SELECT current_user",
        "O'Reilly | SELECT | -- | учебная строка",
    )
    created = []
    for name in names:
        notebook, _, elapsed = request(client, "POST", base + "/notebooks", 201, {"name": name}, token)
        assert notebook["name"] == name
        created.append(notebook["id"])
        print(f"Имя {name!r} сохранено без изменений, HTTP 201, {elapsed:.1f} мс")
    request(client, "POST", base + "/notebooks", 400, {"name": 123}, token)
    listed, _, _ = request(client, "GET", base + "/notebooks", 200, token=token)
    assert {item["id"]: item["name"] for item in listed} == dict(zip(created, names))
    print("Все проверочные имена вернулись без изменений и в списке блокнотов.")

    notebook_url = f"{base}/notebooks/{created[0]}"
    initial, _, _ = request(client, "GET", notebook_url, 200, token=token)
    assert len(initial["cells"]) == 1
    check_input_and_ownership(client, base, notebook_url, token)
    added, _, _ = request(client, "POST", notebook_url + "/cells", 201, {"kind": "code"}, token)
    notebook, _, _ = request(client, "GET", notebook_url, 200, token=token)
    assert len(notebook["cells"]) == 2 and notebook["cells"][1]["id"] == added["id"]
    request(client, "DELETE", notebook_url + "/cells/1", 204, token=token)
    notebook, _, _ = request(client, "GET", notebook_url, 200, token=token)
    assert notebook["cells"] == initial["cells"]
    _, headers, _ = request(client, "POST", base + "/auth/refresh", 204)
    token = headers["Authorization"]
    assert token and token.startswith("Bearer ")
    print(f"Регистрация {register_ms:.1f} мс, вход {login_ms:.1f} мс. "
          "Профиль, список, ячейки и обновление сессии проверены.")

    def read(index):
        """Читает список или блокнот с загрузкой содержимого из S3."""
        reader = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        url = notebook_url if index % 2 else base + "/notebooks"
        return request(reader, "GET", url, 200, token=token)[2]

    if args.seconds > 0:
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
            start = time.monotonic()
            futures = []
            for index in range(args.seconds * 8):
                time.sleep(max(0, start + index / 8 - time.monotonic()))
                futures.append(executor.submit(read, index))
            samples = sorted(future.result() for future in futures)
            burst = list(executor.map(read, range(24)))
        p95 = samples[(len(samples) * 95 + 99) // 100 - 1]
        print(f"{len(samples)} чтений при 8 запросах/с, p95 {p95:.1f} мс. "
              f"Затем {len(burst)} чтения при параллелизме 8, все HTTP 200.")
    if args.check_lock:
        check_lock(client, base + "/notebooks", token)
    request(client, "POST", base + "/auth/logout", 204)
    request(client, "POST", base + "/auth/refresh", 401)
    print("Сессия закрыта, повторное обновление вернуло HTTP 401.")


if __name__ == "__main__":
    main()
