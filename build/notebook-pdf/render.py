"""Печать сохранённого IPYNB через nbconvert и Chromium."""

import argparse
import base64
from collections.abc import Iterable, Iterator
from html import escape
from pathlib import Path
from typing import BinaryIO

import bleach
from nbconvert.exporters import HTMLExporter
from nbformat import NotebookNode, read
from playwright.sync_api import CDPSession, sync_playwright


_TAGS = {
    "a", "blockquote", "br", "code", "dd", "div", "dl", "dt", "em",
    "h1", "h2", "h3", "h4", "h5", "h6", "hr", "img", "li", "ol",
    "p", "pre", "s", "span", "strong", "sub", "sup", "table", "tbody",
    "td", "th", "thead", "tr", "ul",
}
_IMAGE_PREFIXES = (
    "data:image/png;base64,",
    "data:image/jpeg;base64,",
    "data:image/gif;base64,",
    "data:image/webp;base64,",
    "data:image/svg+xml;base64,",
)
_STATIC_OUTPUTS = {"image/png", "image/jpeg", "text/html", "text/markdown", "text/plain"}
_HEAD = """<head>
<meta http-equiv="Content-Security-Policy"
      content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'">
<style>
@page { size: A4; }
@media print {
  body { background: white; }
  img { max-width: 100%; height: auto; }
  pre { white-space: pre-wrap; overflow-wrap: anywhere; }
}
</style>"""


class OutputTooLarge(Exception):
    """PDF превысил лимит записи."""


def _allowed_attribute(tag: str, name: str, value: str) -> bool:
    if name in {"id", "class"}:
        return True
    if tag == "img":
        return name == "alt" or (name == "src" and value.startswith(_IMAGE_PREFIXES))
    if tag == "a":
        return name == "href" and value.startswith("#")
    return tag in {"td", "th"} and name in {"colspan", "rowspan"}


def notebook_html(notebook: NotebookNode, title: str | None = None) -> str:
    """Формирует HTML с безопасной статической разметкой и встроенными изображениями."""
    title = title or notebook.metadata.get("title") or "Блокнот"
    if not isinstance(title, str):
        title = "Блокнот"
    notebook.metadata["title"] = title
    for cell in notebook.cells:
        for output in cell.get("outputs", []):
            if "data" in output:
                static = {
                    kind: value for kind, value in output.data.items()
                    if kind in _STATIC_OUTPUTS
                }
                svg = output.data.get("image/svg+xml")
                if isinstance(svg, str) and not static.keys() & {"text/html", "image/png", "image/jpeg"}:
                    encoded = base64.b64encode(svg.encode()).decode("ascii")
                    static["text/html"] = f'<img src="data:image/svg+xml;base64,{encoded}" alt="График">'
                output.data = static or {"text/plain": "Вывод недоступен в PDF"}
    cleaner = bleach.Cleaner(
        tags=_TAGS, attributes=_allowed_attribute, protocols={"data"}, strip=True,
    )
    exporter = HTMLExporter(
        template_name="webpdf",
        sanitize_html=True,
        embed_images=False,
        filters={"clean_html": cleaner.clean},
    )
    html, _ = exporter.from_notebook_node(notebook)
    if "<head>" not in html or "<main>" not in html:
        raise ValueError("Шаблон PDF не содержит head или main")
    heading = f'<main><h1 class="notebook-pdf-title">{escape(title)}</h1>'
    return html.replace("<head>", _HEAD, 1).replace("<main>", heading, 1)


def write_pdf(output: BinaryIO, chunks: Iterable[bytes], max_bytes: int) -> None:
    """Записывает PDF частями и прекращает запись до превышения предела."""
    remaining = max_bytes
    for chunk in chunks:
        if len(chunk) > remaining:
            raise OutputTooLarge
        output.write(chunk)
        remaining -= len(chunk)


def _read_stream(session: CDPSession, handle: str) -> Iterator[bytes]:
    while True:
        result = session.send("IO.read", {"handle": handle, "size": 512 * 1024})
        data = result["data"]
        if data:
            yield base64.b64decode(data) if result.get("base64Encoded") else data.encode()
        if result["eof"]:
            return


def render_pdf(
    input_path: Path, output_path: Path, max_output_bytes: int, title: str | None = None,
) -> None:
    """Печатает ноутбук без выполнения кода и обращения к внешним ресурсам."""
    html = notebook_html(read(input_path, as_version=4), title=title)
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(chromium_sandbox=True)
        context = browser.new_context(java_script_enabled=False, offline=True, service_workers="block")
        context.route("**/*", lambda route: route.abort())
        page = context.new_page()
        page.set_content(html, wait_until="load")
        session = context.new_cdp_session(page)
        handle = session.send("Page.printToPDF", {
            "transferMode": "ReturnAsStream",
            "preferCSSPageSize": True,
            "printBackground": True,
        })["stream"]
        try:
            with output_path.open("xb") as file:
                try:
                    write_pdf(file, _read_stream(session, handle), max_output_bytes)
                except Exception:
                    output_path.unlink()
                    raise
        finally:
            session.send("IO.close", {"handle": handle})
            browser.close()


def main() -> int:
    """Принимает пути снимка и результата, возвращает 2 при превышении лимита."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input_path", type=Path)
    parser.add_argument("output_path", type=Path)
    parser.add_argument("max_output_bytes", type=int)
    parser.add_argument("--title", help="Название блокнота в PDF")
    args = parser.parse_args()
    if args.max_output_bytes <= 0:
        parser.error("max_output_bytes must be positive")
    try:
        render_pdf(args.input_path, args.output_path, args.max_output_bytes, title=args.title)
    except OutputTooLarge:
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
