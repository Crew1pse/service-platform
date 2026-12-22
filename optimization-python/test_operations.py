import unittest
from unittest.mock import patch

from fastapi import HTTPException
from main import optimization_slot, optimization_capacity, read_optimizer_capacity


class OperationsTests(unittest.TestCase):
    def test_capacity_is_released_and_overload_rejected(self):
        slots=[]
        try:
            while True:
                slot=optimization_slot()
                try:
                    next(slot)
                except HTTPException as error:
                    self.assertEqual(error.status_code,503)
                    self.assertEqual(error.headers["Retry-After"],"1")
                    break
                slots.append(slot)
            self.assertGreaterEqual(len(slots),1)
            slots.pop().close()
            new=optimization_slot()
            next(new)
            new.close()
        finally:
            for slot in slots:
                slot.close()

    def test_invalid_capacity(self):
        with patch.dict("os.environ",{"OPTIMIZER_CONCURRENCY":"0"}):
            with self.assertRaises(ValueError):
                read_optimizer_capacity()
