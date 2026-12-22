import unittest

from text_analysis import analyze


class DescriptionAnalysisTests(unittest.TestCase):
    def test_explicit_mixed_jobs(self):
        result = analyze("Заменить розетку и установить новый кран")
        self.assertTrue(result["ambiguous"])
        self.assertEqual(result["skill"], "")
        self.assertTrue(result["evidence"])

    def test_negation_and_fault(self):
        result = analyze("Уборка не нужна, не работает розетка в ванной")
        self.assertEqual(result["skill"], "electrical")
        self.assertEqual(result["competency"], "outlets")
        result = analyze("Не нужно менять розетки, протекает труба")
        self.assertEqual(result["competency"], "leaks")

    def test_context_does_not_override_fault(self):
        self.assertEqual(analyze("В кухне под раковиной капает труба")["competency"], "leaks")
        self.assertEqual(analyze("Нужно убрать засор в сливе")["competency"], "drain")

    def test_repeated_context_does_not_force_specialty(self):
        result = analyze("Труба трубу трубой труба")
        self.assertEqual(result["skill"], "plumbing")
        self.assertEqual(result["competency"], "")
        self.assertTrue(result["ambiguous"])
