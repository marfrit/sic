"""Unit tests for contrib/sicwrite and contrib/sicedit."""

import os
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

CONTRIB = Path(__file__).resolve().parent.parent / "contrib"


class TestSicwriteAndSicedit(unittest.TestCase):
    def test_sicwrite_argv_and_stdin_and_mode(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "target.txt"
            # argv form
            r = subprocess.run([str(CONTRIB / "sicwrite"), str(p), "hello\nworld"], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(p.read_text(encoding="utf-8"), "hello\nworld")

            # preserve existing mode on overwrite via stdin (>128 KiB to prove no MAX_ARG_STRLEN cap)
            os.chmod(p, 0o600)
            big = b"A" * 200_000
            r2 = subprocess.run([str(CONTRIB / "sicwrite"), str(p)], input=big, capture_output=True)
            self.assertEqual(r2.returncode, 0, r2.stderr)
            self.assertEqual(p.read_bytes(), big)
            self.assertEqual(stat.S_IMODE(os.stat(p).st_mode), 0o600)

    def test_sicedit_atomic_utf8_and_errors(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "note.txt"
            p.write_text("Grüße alpha beta alpha\n", encoding="utf-8")
            os.chmod(p, 0o640)

            # non-unique rejected without modifying file
            r_dup = subprocess.run([str(CONTRIB / "sicedit"), str(p), "alpha", "X"], capture_output=True, text=True)
            self.assertEqual(r_dup.returncode, 1)
            self.assertIn("not unique", r_dup.stderr)

            # missing rejected
            r_miss = subprocess.run([str(CONTRIB / "sicedit"), str(p), "gamma", "X"], capture_output=True, text=True)
            self.assertEqual(r_miss.returncode, 1)
            self.assertIn("not found", r_miss.stderr)

            # unique replacement preserves UTF-8 and file mode
            r_ok = subprocess.run([str(CONTRIB / "sicedit"), str(p), "beta", "βeta"], capture_output=True, text=True)
            self.assertEqual(r_ok.returncode, 0, r_ok.stderr)
            self.assertEqual(p.read_text(encoding="utf-8"), "Grüße alpha βeta alpha\n")
            self.assertEqual(stat.S_IMODE(os.stat(p).st_mode), 0o640)


if __name__ == "__main__":
    unittest.main(verbosity=2)
