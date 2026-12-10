import base64
import io
import unittest

from nbformat import v4

from render import OutputTooLarge, notebook_html, write_pdf


class NotebookHTMLTest(unittest.TestCase):
    def test_static_markup_and_image_survive_without_external_sources(self):
        markdown = v4.new_markdown_cell(
            "# Проверка\n\n| Роль | Доступ |\n|---|---|\n| Читатель | PDF |\n\n"
            '<img src="https://example.invalid/a.png" onerror="alert(1)">'
        )
        code = v4.new_code_cell(
            "print(42)",
            execution_count=1,
            outputs=[
                v4.new_output("stream", name="stdout", text="42\n"),
                v4.new_output(
                    "display_data", data={"image/png": "cG5n", "text/plain": "figure"}
                ),
            ],
        )
        html = notebook_html(v4.new_notebook(cells=[markdown, code]))
        self.assertIn("<th>Роль</th>", html)
        self.assertRegex(html, r"<h1[^>]*>Проверка(?:<a[^>]*>¶</a>)?</h1>")
        self.assertNotIn("&lt;h1", html)
        self.assertIn("data:image/png;base64,cG5n", html)
        self.assertNotIn("example.invalid", html)
        self.assertNotIn('onerror="alert(1)"', html)

    def test_interactive_output_gets_static_representation_or_marker(self):
        code = v4.new_code_cell(
            "display(widget)",
            outputs=[
                v4.new_output(
                    "display_data",
                    data={"application/vnd.custom+json": {}, "text/plain": "Static view"},
                ),
                v4.new_output("display_data", data={"application/vnd.custom+json": {}}),
            ],
        )
        html = notebook_html(v4.new_notebook(cells=[code]))
        self.assertIn("Static view", html)
        self.assertIn("Вывод недоступен в PDF", html)
        self.assertNotIn("application/vnd.custom+json", html)

    def test_svg_graph_and_attachment_render_as_images(self):
        svg = '<svg xmlns="http://www.w3.org/2000/svg"><circle r="10"/></svg>'
        encoded = base64.b64encode(svg.encode()).decode()
        markdown = v4.new_markdown_cell(
            "![График](attachment:graph.svg)",
            attachments={"graph.svg": {"image/svg+xml": encoded}},
        )
        code = v4.new_code_cell(
            "display(graph)",
            outputs=[v4.new_output("display_data", data={"image/svg+xml": svg})],
        )
        html = notebook_html(v4.new_notebook(cells=[markdown, code]))
        self.assertEqual(html.count(f'data:image/svg+xml;base64,{encoded}"'), 2)

    def test_notebook_title_is_visible_and_escaped(self):
        html = notebook_html(v4.new_notebook(), title="Лабораторная <1>")
        self.assertIn("<title>Лабораторная &lt;1&gt;</title>", html)
        self.assertIn('class="notebook-pdf-title">Лабораторная &lt;1&gt;</h1>', html)


class OutputLimitTest(unittest.TestCase):
    def test_stops_before_writing_bytes_past_limit(self):
        output = io.BytesIO()
        with self.assertRaises(OutputTooLarge):
            write_pdf(output, iter([b"%PDF-", b"excess"]), max_bytes=8)
        self.assertEqual(output.getvalue(), b"%PDF-")
