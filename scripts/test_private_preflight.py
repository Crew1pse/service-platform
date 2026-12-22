import os
from pathlib import Path
import shutil
import stat
import subprocess
import tempfile
import unittest

from init_private_secrets import initialize
from private_preflight import DEFAULTS, check_certificate, read_settings, validate


class PrivatePreflightTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.directory = self.root / "private-secrets"
        initialize(self.directory)
        self.settings = {
            **DEFAULTS,
            "PRIVATE_HOST": "stage.example.test",
            "PRIVATE_PUBLIC_ORIGIN": "https://stage.example.test",
            "PRIVATE_SMTP_ADDR": "smtp.example.test:587",
            "PRIVATE_SMTP_FROM": "accounts@example.test",
            "PRIVATE_SMTP_USERNAME": "accounts@example.test",
            "PRIVATE_ADMIN_EMAIL": "admin@example.test",
        }
        self.write("smtp_password", "test-smtp-secret")

    def write(self, name, value):
        path = self.directory / name
        if path.exists():
            path.chmod(0o600)
        path.write_text(value + "\n", encoding="utf-8")
        path.chmod(0o444)

    def cert(self, dns="stage.example.test", days=14):
        if not shutil.which("openssl"):
            self.skipTest("OpenSSL unavailable")
        cert = self.directory / "tls_certificate.pem"
        key = self.directory / "tls_private_key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048",
                        "-nodes", "-days", str(days), "-subj", "/CN=" + dns,
                        "-addext", "subjectAltName=DNS:" + dns,
                        "-keyout", str(key), "-out", str(cert)],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return cert, key

    def test_valid_preflight_and_bootstrap(self):
        self.cert()
        validate(self.settings, self.root, bootstrap=True)
        validate(self.settings, self.root)
        (self.directory / "bootstrap_admin_password").unlink()
        validate(self.settings, self.root)
        with self.assertRaisesRegex(ValueError, "Missing regular file"):
            validate(self.settings, self.root, bootstrap=True)

    def test_conflicting_environment_and_unsupported_syntax(self):
        p = self.root / ".env.private"
        p.write_text("\n".join(f"{key}={value}" for key, value in self.settings.items()))
        self.assertEqual(read_settings(p, {}), self.settings)
        with self.assertRaisesRegex(ValueError, "Shell overrides"):
            read_settings(p, {"PRIVATE_HOST": "foreign.example.test"})
        with p.open("a") as f:
            f.write("\nPRIVATE_HOST=again.example.test\n")
        with self.assertRaisesRegex(ValueError, "duplicate"):
            read_settings(p, {})

    def test_invalid_network_port_and_smtp(self):
        for name, value, message in (
            ("PRIVATE_BIND_IP", "0.0.0.0", "Non-loopback"),
            ("PRIVATE_PUBLIC_ORIGIN", "https://other.example.test", "same HTTPS"),
            ("PRIVATE_HTTPS_PORT", "8443", "same HTTPS"),
            ("PRIVATE_EDGE_GATEWAY_IP", "172.30.241.9", "Invalid private edge"),
            ("PRIVATE_SMTP_ADDR", "smtp.example.test:465", "STARTTLS"),
            ("DB_POOL_MAX_CONNS", "1", "between 2 and 128"),
        ):
            with self.subTest(name=name):
                with self.assertRaisesRegex(ValueError, message):
                    validate({**self.settings, name: value}, self.root)

    def test_duplicate_and_invalid_secrets(self):
        self.write("db_app_password", (self.directory / "db_admin_password").read_text().strip())
        with self.assertRaisesRegex(ValueError, "distinct"):
            validate(self.settings, self.root)

    def test_password_generation_never_overwrites(self):
        files = list(self.directory.glob("*password"))
        original = {p.name: p.read_bytes() for p in files}
        with self.assertRaisesRegex(ValueError, "already exist"):
            initialize(self.directory)
        self.assertEqual(original, {p.name: p.read_bytes() for p in files})
        if os.name == "posix":
            self.assertEqual(stat.S_IMODE(self.directory.stat().st_mode), 0o700)

    @unittest.skipUnless(os.name == "posix", "Unix mode check")
    def test_exposed_directory_refused(self):
        self.directory.chmod(0o755)
        with self.assertRaisesRegex(ValueError, "chmod 700"):
            validate(self.settings, self.root)

    def test_wrong_host_and_near_expiration(self):
        self.cert(dns="wrong.example.test")
        with self.assertRaisesRegex(ValueError, "DNS SAN"):
            validate(self.settings, self.root)
        self.cert(days=2)
        with self.assertRaisesRegex(ValueError, "expires within seven"):
            validate(self.settings, self.root)

    def test_mismatching_key(self):
        cert, key = self.cert()
        subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt",
                        "rsa_keygen_bits:2048", "-out", str(key)],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
        with self.assertRaisesRegex(ValueError, "do not match"):
            check_certificate(cert, key, self.settings["PRIVATE_HOST"])


if __name__ == "__main__":
    unittest.main()
