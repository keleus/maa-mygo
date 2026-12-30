"""Fast, model-free checks of the assertions used by the offline replay."""
from contextlib import redirect_stdout
from io import StringIO
import json
import unittest

from fixtures import LABELS
from report import battle, describe, iou, ocr, pairs, proximity, skill_diff


class TestReplay(unittest.TestCase):
    def setUp(self):
        capture = redirect_stdout(StringIO())
        capture.__enter__()
        self.addCleanup(capture.__exit__, None, None, None)

    def test_labels(self):
        rows = json.loads(LABELS.read_text())
        self.assertEqual(len(rows), len({r["name"] for r in rows}))
        for row in rows:
            self.assertTrue(row["url"].startswith("https://"))
            self.assertRegex(row["sha256"], r"^[a-f0-9]{64}$")
            for key, radius in (("skill", 36), ("direction", 48)):
                for x, y, label in row.get(key, []):
                    self.assertTrue(radius <= x <= 1280-radius and radius <= y <= 720-radius)
                    if key == "skill":
                        self.assertTrue(label is None or isinstance(label, bool))
                    else:
                        self.assertIn(label, range(4))

    def test_matching_does_not_double_count(self):
        boxes = [[10, 10, 10, 10], [1, 10, 10, 10]]
        self.assertEqual(len(pairs(boxes, [[15, 15]], proximity, .001)), 1)
        # A greedy first match would keep the only choice of the second box.
        self.assertEqual(len(pairs(boxes, [[15, 15], [36, 15]], proximity, .001)), 2)
        self.assertEqual(iou(boxes[0], [10, 10, 10, 10, .7]), 1)
        self.assertEqual(iou(boxes[0], [20, 10, 10, 10]), 0)
        self.assertEqual(iou(boxes[0], [10, 10, 0, 2]), 0)

    def test_battle_gate_separates_cpu_and_labels(self):
        rows = [{"name": "a", "skill": [[0, 0, False]], "bars": [[20, 20]]}]
        cpu = {"skill": {"a@0,0": [0, 0, 1]}, "bars": {"a": [[10, 10, 20, 20]]}}
        self.assertTrue(battle(rows, cpu, cpu))  # baseline has a labelled error
        self.assertFalse(battle(rows, dict(cpu, bars={"a": []}), cpu))
        self.assertFalse(battle(rows, dict(cpu, skill={"a@0,0": [0, 1, 0]}), cpu))
        with self.assertRaises(ValueError):
            battle(rows, dict(cpu, skill={"a@0,0": [0, float("nan"), 0]}), cpu)

    def test_ocr_repeated_words_and_geometry(self):
        rows = [{"name": "staff", "ocr": ["心情", "心情"]}]
        word = {"text": "心 情", "score": .99, "rect": [0, 2, 4, 5]}
        other = dict(word, rect=[0, 7, 4, 5])
        cpu = {"ocr": {"staff": [word, other]}}
        self.assertTrue(ocr(rows, cpu, cpu))
        for observed in ([word], [word, word], [word, dict(other, score=.1)], [word, dict(other, text="状态")]):
            self.assertFalse(ocr(rows, {"ocr": {"staff": observed}}, cpu))

    def test_skill_stress_uses_each_decision_and_nearest_rank_p95(self):
        baseline = {"scores": [[0, .51, .49], [.2, .1, .7]], "ms": [12, 1], "reviews": {"skill": 0}}
        self.assertTrue(skill_diff(baseline, baseline))
        self.assertFalse(skill_diff(dict(baseline, scores=[[0, .49, .51], [.2, .1, .7]]), baseline))
        self.assertEqual(describe(range(1, 21)), "10.50/19.00")


if __name__ == "__main__":
    unittest.main()
