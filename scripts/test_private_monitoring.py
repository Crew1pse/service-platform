from pathlib import Path
import tempfile
import unittest

from configure_private_monitoring import configuration, prepare, verify
from private_preflight import DEFAULTS


class MonitoringConfigurationTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.directory = self.root / "private-secrets"
        self.directory.mkdir(mode=0o700)
        self.settings = {**DEFAULTS,
                         "PRIVATE_SMTP_ADDR": "smtp.example.test:587",
                         "PRIVATE_SMTP_FROM": "accounts@example.test",
                         "PRIVATE_SMTP_USERNAME": "accounts@example.test"}

    def test_local_only_and_idempotent_password(self):
        prepare(self.settings, self.root)
        first = (self.directory / "grafana_password").read_bytes()
        config = configuration(self.settings)
        self.assertEqual(config["route"]["receiver"], "local-only")
        self.assertNotIn("global", config)
        prepare(self.settings, self.root)
        self.assertEqual(first, (self.directory / "grafana_password").read_bytes())

    def test_email_config_file_secret_tls_and_recovery(self):
        prepare(self.settings, self.root)
        self.settings["PRIVATE_ALERT_EMAIL"] = "ops@example.test"
        with self.assertRaisesRegex(ValueError, "does not match"):
            verify(self.settings, self.root)
        prepare(self.settings, self.root)
        config = configuration(self.settings)
        self.assertTrue(config["global"]["smtp_require_tls"])
        self.assertEqual(config["global"]["smtp_auth_password_file"], "/run/secrets/smtp_password")
        self.assertTrue(config["receivers"][1]["email_configs"][0]["send_resolved"])
        verify(self.settings, self.root)

    def test_port_collision_and_invalid_address(self):
        self.settings["PRIVATE_GRAFANA_PORT"] = self.settings["PRIVATE_HTTPS_PORT"]
        with self.assertRaisesRegex(ValueError, "different"):
            prepare(self.settings, self.root)
        self.settings["PRIVATE_GRAFANA_PORT"] = "3000"
        self.settings["PRIVATE_ALERT_EMAIL"] = "not-an-email"
        with self.assertRaisesRegex(ValueError, "address"):
            prepare(self.settings, self.root)

    def test_symlink_refused(self):
        (self.directory / "grafana_password").symlink_to(self.root / "missing")
        with self.assertRaisesRegex(ValueError, "regular file"):
            prepare(self.settings, self.root)
        self.assertFalse((self.root / "missing").exists())

    def test_corrupted_config_refused(self):
        prepare(self.settings, self.root)
        config = self.directory / "alertmanager.yml"
        config.chmod(0o600)
        config.write_text("invalid")
        with self.assertRaisesRegex(ValueError, "Invalid Alertmanager"):
            verify(self.settings, self.root)
