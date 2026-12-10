import io
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

from worker import _render, copy_input, decode_title


class WorkerInputTest(unittest.TestCase):
    def test_reads_exactly_the_advertised_size(self):
        source = io.BytesIO(b"snapshotnext")
        dest = io.BytesIO()
        copy_input(source, dest, 8)
        self.assertEqual(dest.getvalue(), b"snapshot")
        self.assertEqual(source.read(), b"next")

    def test_rejects_truncated_input(self):
        with self.assertRaises(ValueError):
            copy_input(io.BytesIO(b"short"), io.BytesIO(), 10)

    def test_decodes_utf8_title(self):
        self.assertEqual(decode_title("0KLQtdGB0YI"), "Тест")
        with self.assertRaises(ValueError):
            decode_title("<invalid>")

    def test_disconnect_terminates_gracefully_and_keeps_artifacts_private(self):
        source = Path("/tmp/private/notebook.ipynb")
        with (
            patch("worker.subprocess.Popen") as popen,
            patch("worker.select.poll") as poll,
            patch("worker.os.killpg") as kill,
        ):
            process = popen.return_value.__enter__.return_value
            process.poll.return_value = None
            process.wait.side_effect = subprocess.TimeoutExpired("render", 1)
            poll.return_value.poll.return_value = [(1, 16)]
            self.assertEqual(_render(object(), source, source.with_suffix(".pdf"), "Тест", float("inf")), 504)
            self.assertEqual(popen.call_args.kwargs["env"]["TMPDIR"], str(source.parent))
            self.assertEqual([call.args[1].name for call in kill.call_args_list], ["SIGTERM", "SIGKILL"])
