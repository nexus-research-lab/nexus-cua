import unittest
from unittest.mock import patch

import office_probe_report as probe


class OfficeSurveyTests(unittest.TestCase):
    def setUp(self):
        with patch.object(probe, "version", return_value="1.1"):
            self.data = probe.template()
        self.data["macos"] = "15.1"
        for app in self.data["apps"].values():
            for row in app["controls"].values():
                row.update(dict.fromkeys(probe.FLAGS, True), elements=25, elapsed_ms=30)

    def test_per_app_gates(self):
        apps = self.data["apps"]
        apps["Keynote"]["controls"]["chart_type"]["readback"] = False
        apps["Excel"]["controls"]["legend_position"].update(unique=False, action=False, readback=False)
        self.assertEqual(probe.report(self.data)["routes"], {
            "PowerPoint": "semantic", "Keynote": "guidance-only", "Excel": "refine-location",
        })
        apps["PowerPoint"]["controls"]["legend_position"]["readback"] = False
        self.assertTrue(probe.report(self.data)["reconsider_scenario"])

    def test_incomplete_contradictory_and_extra_fields(self):
        row = self.data["apps"]["Excel"]["controls"]["chart_type"]
        for change in ({"visible": False}, {"elapsed_ms": None}, {"text": "forbidden"}):
            before = row.copy()
            row.update(change)
            with self.assertRaises(ValueError):
                probe.report(self.data)
            row.clear()
            row.update(before)
