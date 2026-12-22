import unittest
from unittest.mock import Mock, patch
from uuid import uuid4

import jobs


class BackgroundJobsTest(unittest.TestCase):
    def test_validate_matrix(self):
        jobs.validate_costs([[1, 2], [3, 4]])
        for matrix in ([], [[1], [2]], [[1, 2], [3]], [[-1]], [[True]], [[1.1]], [["1"]], [[1000001]]):
            with self.subTest(matrix=matrix), self.assertRaises(ValueError):
                jobs.validate_costs(matrix)

    def test_request_identity_is_stable_and_scoped(self):
        key = uuid4().hex
        identity = jobs.job_identity(1, key)
        self.assertTrue(jobs.valid_job_id(identity))
        self.assertEqual(identity, jobs.job_identity(1, key))
        self.assertNotEqual(identity, jobs.job_identity(2, key))
        self.assertNotEqual(identity, jobs.job_identity(1, uuid4().hex))
        for owner, request_key in ((0, key), (True, key), (1, "bad")):
            with self.assertRaises(ValueError):
                jobs.job_identity(owner, request_key)

    def test_reserve_conflict_capacity(self):
        mock = Mock()
        store = jobs.JobStore(mock)
        for code, error in ((0, jobs.QueueFull), (-1, jobs.RequestConflict)):
            mock.eval.return_value = code
            with self.assertRaises(error):
                store.reserve(1, uuid4().hex, [[1]])

    def test_publication_uncertainty_does_not_repeat_immediately(self):
        mock = Mock(time=Mock(return_value=(123, 0)), zrangebyscore=Mock(return_value=["id"]))
        mock.eval.return_value = 120
        store = jobs.JobStore(mock)
        task = Mock()
        task.apply_async.side_effect = TimeoutError()
        store.publish_due(task)
        task.apply_async.assert_called_once_with(args=["id"], queue=jobs.QUEUE, expires=120, retry=False)
        # Another publisher cannot claim the leased publication.
        mock.eval.return_value = 0
        store.publish_due(task)
        task.apply_async.assert_called_once()

    def test_status_unknown_and_terminal(self):
        job_id = jobs.job_identity(1, uuid4().hex)
        mock = Mock()
        store = jobs.JobStore(mock)
        self.assertIsNone(store.status(1, "invalid"))
        mock.eval.return_value = []
        self.assertIsNone(store.status(1, job_id))
        mock.eval.return_value = ["failed", ""]
        self.assertEqual(store.status(1, job_id), {"job_id": job_id, "status": "failed"})
        mock.eval.return_value = ["completed", '{"total_cost":3}']
        self.assertEqual(store.status(1, job_id)["result"], {"total_cost": 3})

    def test_only_lease_holder_executes(self):
        mock = Mock()
        store = jobs.JobStore(mock)
        job_id = jobs.job_identity(1, uuid4().hex)
        solve = Mock(return_value={"total_cost": 2})
        mock.eval.return_value = None
        self.assertFalse(store.execute(job_id, solve))
        solve.assert_not_called()
        mock.eval.side_effect = ["[[2]]", 1]
        self.assertTrue(store.execute(job_id, solve))
        solve.assert_called_once_with([[2]])
        mock.eval.side_effect = ["[[2]]", 0]
        self.assertFalse(store.execute(job_id, solve))

    def test_worker_configuration(self):
        self.assertTrue(jobs.celery.conf.task_acks_late)
        self.assertTrue(jobs.celery.conf.task_reject_on_worker_lost)
        self.assertTrue(jobs.celery.conf.worker_cancel_long_running_tasks_on_connection_loss)
        self.assertGreater(jobs.celery.conf.broker_transport_options["visibility_timeout"], jobs.celery.conf.task_time_limit)
        self.assertGreater(jobs.EXECUTION_LEASE, jobs.celery.conf.task_time_limit)
        self.assertEqual(jobs.celery.conf.worker_prefetch_multiplier, 1)
        self.assertEqual(jobs.celery.conf.accept_content, ["json"])
