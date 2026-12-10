"""Принимает запросы Workspace на приватном Unix-сокете и запускает WebPDF."""

import argparse
import base64
import http.client
import os
from pathlib import Path
import select
import shutil
import signal
import socket
from socketserver import UnixStreamServer
import subprocess
import sys
import tempfile
import time
from http.server import BaseHTTPRequestHandler
from typing import BinaryIO


_INPUT_LIMIT = 16 << 20
_OUTPUT_LIMIT = 32 << 20
_DEADLINE = 20
_RENDERER = Path(__file__).with_name("render.py")


def decode_title(value: str) -> str:
    """Декодирует UTF-8 название, переданное Workspace в заголовке."""
    return base64.b64decode(value + "=" * (-len(value) % 4), altchars=b"-_", validate=True).decode()


def copy_input(source: BinaryIO, destination: BinaryIO, length: int) -> None:
    """Копирует ровно length байт из запроса, отклоняя неполный снимок."""
    while length:
        chunk = source.read(min(length, 64 << 10))
        if not chunk:
            raise ValueError("truncated notebook")
        destination.write(chunk)
        length -= len(chunk)


def _render(connection: socket.socket, source: Path, output: Path, title: str, deadline: float) -> int:
    """Ждёт конвертер, завершая его группу при отмене или таймауте."""
    with subprocess.Popen(
        [sys.executable, str(_RENDERER), str(source), str(output), str(_OUTPUT_LIMIT), f"--title={title}"],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
        env={**os.environ, "HOME": str(source.parent), "TMPDIR": str(source.parent)},
    ) as process:
        poll = select.poll()
        poll.register(connection, select.POLLRDHUP | select.POLLERR | select.POLLHUP)
        while process.poll() is None:
            if time.monotonic() >= deadline or poll.poll(100):
                try:
                    os.killpg(process.pid, signal.SIGTERM)
                    process.wait(timeout=1)
                except subprocess.TimeoutExpired:
                    try:
                        os.killpg(process.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                except ProcessLookupError:
                    pass
                return 504
        return {0: 200, 2: 413}.get(process.returncode, 500)


class Handler(BaseHTTPRequestHandler):
    """Обслуживает внутренний бинарный протокол Workspace."""

    timeout = _DEADLINE

    def log_message(self, _format, *_args):
        """Не записывает содержимое внутренних запросов."""

    def _respond(self, status: int, output: Path | None = None) -> None:
        self.send_response(status)
        self.send_header("Content-Length", str(output.stat().st_size if output else 0))
        if output:
            self.send_header("Content-Type", "application/pdf")
        self.end_headers()
        if output:
            with output.open("rb") as file:
                shutil.copyfileobj(file, self.wfile)

    def do_GET(self):
        """Отвечает на локальную проверку готовности."""
        self._respond(200 if self.path == "/readyz" else 404)

    def do_POST(self):
        """Принимает ограниченный снимок и возвращает готовый PDF."""
        if self.path != "/render":
            self._respond(404)
            return
        deadline = time.monotonic() + _DEADLINE
        try:
            lengths = self.headers.get_all("Content-Length") or []
            if len(lengths) != 1 or self.headers.get("Transfer-Encoding"):
                raise ValueError("invalid length")
            length = int(lengths[0])
            if length <= 0 or self.headers.get("Content-Type") != "application/x-ipynb+json":
                raise ValueError("invalid notebook")
            title = decode_title(self.headers.get("X-Notebook-Title", ""))
        except ValueError:
            self._respond(400)
            return
        if length > _INPUT_LIMIT:
            self._respond(413)
            return

        with tempfile.TemporaryDirectory(prefix="cellestial-pdf-") as directory:
            source = Path(directory) / "notebook.ipynb"
            output = source.with_suffix(".pdf")
            try:
                with source.open("wb") as file:
                    copy_input(self.rfile, file, length)
                status = _render(self.connection, source, output, title, deadline)
            except ValueError:
                status = 400
            except TimeoutError:
                status = 504
            except OSError:
                status = 500
            if status == 200 and not output.is_file():
                status = 500
            try:
                self._respond(status, output if status == 200 else None)
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                pass
        if status == 504:
            # Playwright может вынести Chromium в отдельную группу. Docker при
            # перезапуске контейнера завершит и процессы, оставшиеся в её cgroup.
            raise SystemExit(1)


def _ready(path: Path) -> int:
    with socket.socket(socket.AF_UNIX) as connection:
        connection.settimeout(3)
        connection.connect(str(path))
        connection.sendall(b"GET /readyz HTTP/1.0\r\n\r\n")
        response = http.client.HTTPResponse(connection)
        response.begin()
        return 0 if response.status == 200 else 1


def main() -> int:
    """Запускает сервер на Unix-сокете или проверяет его доступность."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("socket", type=Path)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    if args.check:
        return _ready(args.socket)

    os.umask(0o077)
    if args.socket.is_socket():
        args.socket.unlink()
    with UnixStreamServer(str(args.socket), Handler) as server:
        server.serve_forever()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
