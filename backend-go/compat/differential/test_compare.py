import copy
from contextlib import closing
from pathlib import Path
import shutil
import sqlite3
import tempfile
import unittest

from compare import NOW, Replay, diff, digest


class DifferentialTest(unittest.TestCase):
    def test_independent_mutations(self):
        with tempfile.TemporaryDirectory() as d:
            a, b = Path(d) / "a.db", Path(d) / "b.db"
            with closing(sqlite3.connect(a)) as db:
                db.execute("CREATE TABLE tracker_channel_selections(target TEXT)")
                db.execute("INSERT INTO tracker_channel_selections VALUES('v1')")
                db.commit()
            shutil.copyfile(a, b)
            key = ("POST", "https://receiver.invalid/notify", digest(b"{}"))
            transport = Replay({key: [202, 202]})
            self.assertEqual(transport.request(*key[:2], b"{}"), 202)
            trace = {
                "clock": NOW.isoformat(),
                "responses": [
                    {
                        "status": 200,
                        "headers": [["date", "A"], ["X-Total-Count", "1"]],
                        "body": [{"version": "v1"}],
                    }
                ],
                "effects": transport.counts(),
            }
            other = copy.deepcopy(trace)
            other["responses"][0]["headers"][0] = ["Date", "B"]
            check = lambda: diff(a, b, trace, other)
            self.assertEqual(check(), [])
            other["responses"][0]["headers"][1][1] = "2"
            self.assertEqual(check(), ["http[0].headers"])
            other = copy.deepcopy(trace)
            transport.request(*key[:2], b"{}")
            other["effects"] = transport.counts()
            self.assertEqual(check(), ["outbound.counts"])
            with self.assertRaises(AssertionError):
                transport.request(*key[:2], b"{}")
            other = copy.deepcopy(trace)
            with closing(sqlite3.connect(b)) as db:
                db.execute("UPDATE tracker_channel_selections SET target='v2'")
                db.commit()
            self.assertEqual(check(), ["database.tracker_channel_selections"])
            other["clock"] = "ambient"
            with self.assertRaises(ValueError):
                check()


if __name__ == "__main__":
    unittest.main()
