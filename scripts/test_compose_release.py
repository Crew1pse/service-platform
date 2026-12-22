"""Tests for orchestration safety, independent of Docker or PostgreSQL."""
import ipaddress
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch, Mock
import subprocess

from compose_release import Deployment, demo_environment, reserved_ports, run_suite, replica_origins, check_dependency_recovery, check_worker_jobs


class EnvironmentTest(unittest.TestCase):
    def test_isolated_configuration(self):
        with patch.dict(os.environ, {"COMPOSE_PROJECT_NAME": "working",
                                    "COMPOSE_PROFILES": "storage",
                                    "MATCH_MODEL_PATH": "/private/model",
                                    "OSRM_URL": "http://remote/",
                                    "PYTHONOPTIMIZE": "1",
                                    "MAILBOX_CAPTURE_DIR": "/old/test"}):
            env = demo_environment(18180, 18225)
        self.assertEqual(env["PLATFORM_URL"], "http://127.0.0.1:18180")
        self.assertEqual(env["MAILPIT_URL"], "http://127.0.0.1:18225")
        self.assertNotIn("COMPOSE_PROJECT_NAME", env)
        self.assertNotIn("COMPOSE_PROFILES", env)
        self.assertNotIn("MAILBOX_CAPTURE_DIR", env)
        self.assertNotIn("PYTHONOPTIMIZE", env)
        self.assertEqual(env["OSRM_URL"], "")
        self.assertEqual(env["MATCH_MODEL_PATH"], "")
        net = ipaddress.ip_network(env["EDGE_SUBNET"])
        pool = ipaddress.ip_network(env["EDGE_IP_RANGE"])
        gateway = ipaddress.ip_address(env["EDGE_GATEWAY_IP"])
        self.assertTrue(pool.subnet_of(net))
        self.assertIn(gateway, net)
        self.assertNotIn(gateway, pool)
        self.assertNotEqual(env["DB_PASSWORD"], "localdev")

    def test_reserves_distinct_ports(self):
        with reserved_ports() as (http, mail):
            self.assertNotEqual(http, mail)
            self.assertTrue(http > 1024 and mail > 1024)


class SafetyTest(unittest.TestCase):
    def make_deployment(self, env):
        return Deployment("platform-check-test", env, Path("empty.env"))

    def test_explicit_project_and_environment_file(self):
        dep = self.make_deployment({})
        self.assertEqual(dep.command[-2:], ["-p", "platform-check-test"])
        self.assertIn("--env-file", dep.command)
        self.assertIn("-f", dep.command)

    def test_refuses_remote_docker(self):
        dep = self.make_deployment({"DOCKER_HOST": "ssh://example.invalid"})
        with patch.object(dep, "run") as run:
            with self.assertRaisesRegex(RuntimeError, "local Docker"):
                dep.verify_unused()
        run.assert_not_called()

    def test_refuses_existing_volume(self):
        dep = self.make_deployment({"DOCKER_HOST": "unix:///var/run/docker.sock"})
        with patch.object(dep, "run", side_effect=[Mock(stdout=""), Mock(stdout="existing\n")]):
            with self.assertRaisesRegex(RuntimeError, "existing volume"):
                dep.verify_unused()

    @patch("compose_release.Deployment")
    def test_preflight_failure_never_deletes_resources(self, factory):
        dep = factory.return_value
        dep.verify_unused.side_effect = RuntimeError("existing")
        with self.assertRaises(RuntimeError):
            run_suite("core-api", True, 180)
        dep.compose.assert_not_called()

    @patch("compose_release.Deployment")
    def test_failure_cleans_only_generated_project(self, factory):
        dep = factory.return_value
        dep.env = {"PLATFORM_URL": "http://127.0.0.1:18180"}
        dep.run.side_effect = subprocess.CalledProcessError(1, ["test"])
        with self.assertRaises(subprocess.CalledProcessError):
            run_suite("core-api", True, 180)
        self.assertRegex(factory.call_args.args[0], "^platform-check-[a-f0-9]{16}$")
        dep.compose.assert_any_call("down", "--volumes", "--remove-orphans", "--rmi", "local", timeout=120)
        dep.backup_roundtrip.assert_not_called()

    @patch("compose_release.Deployment")
    def test_success_calls_backup_before_cleanup(self, factory):
        dep = factory.return_value
        dep.env = {"PLATFORM_URL": "http://127.0.0.1:18180"}
        run_suite("core-api", True, 180)
        calls = [c[0] for c in dep.method_calls]
        self.assertLess(calls.index("backup_roundtrip"), len(calls) - 1)
        scripts = [Path(c.args[0][1]).name for c in dep.run.call_args_list]
        self.assertEqual(scripts, ["check_local_install.py", "verify_release.py"])
        self.assertEqual(dep.compose.call_args.args[0], "down")

    def test_backup_rejects_mismatched_fingerprint(self):
        dep = self.make_deployment({})
        before = {"orders": "1:hash", "postgis": "3.5"}
        after = {"orders": "1:changed", "postgis": "3.5"}
        with tempfile.TemporaryDirectory() as directory:
            (Path(directory) / "platform-test.dump").touch()
            with patch.object(dep, "compose"), patch.object(dep, "run") as run, patch.object(dep, "fingerprint", side_effect=[before, after]):
                with self.assertRaisesRegex(RuntimeError, "differs: orders"):
                    dep.backup_roundtrip(Path(directory))
                self.assertEqual(run.call_count, 3)

    def test_backup_accepts_matching_fingerprint(self):
        dep = self.make_deployment({})
        snapshot = {"orders": "1:hash", "postgis": "3.5"}
        with tempfile.TemporaryDirectory() as directory:
            (Path(directory) / "platform-test.dump").touch()
            with patch.object(dep, "compose") as command, patch.object(dep, "run") as run, patch.object(dep, "fingerprint", side_effect=[snapshot, snapshot]):
                dep.backup_roundtrip(Path(directory))
                command.assert_called_once_with("stop", "api")
                self.assertEqual(run.call_count, 3)

    @patch("compose_release.Deployment")
    def test_soak_uses_separate_seed_and_restarts_owned_project(self, factory):
        dep = factory.return_value
        run_suite("soak", False, 180)
        self.assertEqual(factory.call_args.args[1]["DB_NAME"], "platform_load")
        seed_call = next(c for c in dep.compose.call_args_list if c.args[:2] == ("exec", "-T"))
        self.assertIn("platform_load", seed_call.args)
        self.assertIn("current_database()<>'platform_load'", seed_call.kwargs["input_text"])
        dep.compose.assert_any_call("restart", "api", timeout=120)
        self.assertEqual(dep.compose.call_args.args[0], "down")

    def test_replica_ports_are_distinct_and_local(self):
        for endpoints, valid in (
            (["127.0.0.1:18001", "127.0.0.1:18002"], True),
            (["127.0.0.1:18001", "127.0.0.1:18001"], False),
            (["0.0.0.0:18001", "127.0.0.1:18002"], False),
            (["127.0.0.1:65536", "127.0.0.1:18002"], False),
        ):
            dep = Mock()
            dep.compose.side_effect = [Mock(stdout=value) for value in endpoints]
            with self.subTest(endpoints=endpoints):
                if valid:
                    self.assertEqual(replica_origins(dep), ["http://" + value for value in endpoints])
                else:
                    with self.assertRaises(RuntimeError):
                        replica_origins(dep)

    @patch("compose_release.check_replicas")
    @patch("compose_release.Deployment")
    def test_replicas_scale_in_disposable_project(self, factory, check):
        dep = factory.return_value
        dep.command = ["docker", "compose", "-p", "synthetic"]
        run_suite("replica-limits", False, 180)
        env = factory.call_args.args[1]
        self.assertEqual(env["DB_POOL_MAX_CONNS"], "8")
        self.assertEqual(env["API_READ_LIMIT"], "5")
        dep.compose.assert_any_call("up", "--build", "-d", "--wait", "--wait-timeout",
                                    "180", "--scale", "api=2", "--scale", "worker=2", timeout=1800)
        check.assert_called_once()
        self.assertEqual(dep.compose.call_args.args[0], "down")

    @patch("compose_release.Deployment")
    def test_market_uses_dedicated_database(self, factory):
        dep = factory.return_value
        run_suite("market-load", False, 180)
        env = factory.call_args.args[1]
        self.assertEqual(env["DB_NAME"], "platform_market_load")
        self.assertEqual(env["AUTO_MATCH_INTERVAL_SECONDS"], "1")
        seed_call = next(c for c in dep.compose.call_args_list if c.args[0] == "exec")
        self.assertIn("platform_market_load", seed_call.args)
        self.assertIn("market-worker-", seed_call.kwargs["input_text"])
        self.assertEqual(dep.compose.call_args.args[0], "down")

    def test_dependency_recovery_stops_only_own_services(self):
        dep = Mock()
        with tempfile.TemporaryDirectory() as directory:
            check_dependency_recovery(dep, Path(directory))
        self.assertEqual([c.args for c in dep.compose.call_args_list],
            [("stop", "redis"), ("start", "redis"), ("stop", "db"), ("start", "db")])
        self.assertEqual([c.args[0][-1] for c in dep.run.call_args_list],
            ["ready", "prepare", "redis-down", "ready", "db-down", "verify", "ready"])

    def test_worker_recovery_stops_only_owned_services(self):
        dep = Mock()
        with tempfile.TemporaryDirectory() as directory:
            check_worker_jobs(dep, Path(directory))
        self.assertEqual([c.args for c in dep.compose.call_args_list],
            [("exec", "-T", "optimizer", "python", "-", "--confirm-disposable"), ("stop", "worker"), ("stop", "optimizer"), ("restart", "redis"),
             ("up", "-d", "--wait", "--wait-timeout", "60", "optimizer", "worker")])
        self.assertEqual([c.args[0][-1] for c in dep.run.call_args_list], ["basic", "prepare", "verify"])

    @patch("compose_release.Deployment")
    def test_monitoring_uses_disposable_ports_and_profile(self, factory):
        dep = factory.return_value
        dep.command = ["docker", "compose", "-p", "synthetic"]
        run_suite("monitoring", False, 180)
        env = factory.call_args.args[1]
        self.assertIn("--profile", dep.command)
        self.assertNotEqual(env["PROMETHEUS_PORT"], env["GRAFANA_PORT"])
        self.assertNotEqual(env["GRAFANA_PORT"], env["HTTP_PORT"])
        self.assertEqual(len(env["GRAFANA_PASSWORD"]), 36)
        self.assertEqual(dep.compose.call_args.args[0], "down")

    def test_backup_requires_populated_source(self):
        dep = self.make_deployment({})
        with tempfile.TemporaryDirectory() as directory:
            with patch.object(dep, "compose"), patch.object(dep, "fingerprint", return_value={"orders": "0:hash"}) as fp:
                with self.assertRaisesRegex(RuntimeError, "created orders"):
                    dep.backup_roundtrip(Path(directory))
                fp.assert_called_once_with("platform")


if __name__ == "__main__":
    unittest.main()
