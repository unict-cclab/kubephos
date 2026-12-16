"""A private source checkout must produce readable immutable runtime assets."""
from pathlib import Path
import re
import stat
import subprocess
import tempfile
import unittest


class RuntimePermissionsTests(unittest.TestCase):
    def test_restrictive_checkout_preserves_runtime_access_and_private_data(self):
        dockerfile = (Path(__file__).resolve().parents[1] / 'Dockerfile').read_text()
        command = re.search(r'^RUN find /opt/kubephos .*?(?=^USER )', dockerfile, re.M | re.S)
        self.assertIsNotNone(command)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            assets = {
                'catalog/applications/example/manifest.yaml': 0o644,
                'migrations/change.sql': 0o644,
                'web/index.html': 0o644,
                'plugins/example/plugin.yaml': 0o644,
                'plugins/example/example-plugin': 0o755,
                'managed-images/component.tar': 0o644,
                'node-bench/amd64': 0o755,
                'node-bench/arm64': 0o755,
            }
            for name in assets:
                file = root / 'opt/kubephos' / name
                file.parent.mkdir(parents=True, exist_ok=True)
                file.write_text('test fixture')
                file.chmod(0o600)
            license_file = root / 'usr/share/doc/kubephos/LICENSE'
            license_file.parent.mkdir(parents=True)
            license_file.write_text('license fixture')
            license_file.chmod(0o600)
            for folder in (root / 'opt/kubephos').rglob('*'):
                if folder.is_dir():
                    folder.chmod(0o700)
            secret = root / 'var/lib/kubephos/master.key'
            secret.parent.mkdir(parents=True)
            secret.write_text('private fixture')
            secret.chmod(0o600)
            shell = command.group()[4:].replace('\\\n', '')
            shell = shell.replace('/opt/kubephos', str(root / 'opt/kubephos'))
            shell = shell.replace('/usr/share/doc/kubephos', str(license_file.parent))
            subprocess.run(['sh', '-ec', shell], check=True, capture_output=True)
            for name, mode in assets.items():
                self.assertEqual(stat.S_IMODE((root / 'opt/kubephos' / name).stat().st_mode), mode, name)
            for folder in (root / 'opt/kubephos').rglob('*'):
                if folder.is_dir():
                    self.assertEqual(stat.S_IMODE(folder.stat().st_mode), 0o755)
            self.assertEqual(stat.S_IMODE(secret.stat().st_mode), 0o600)


if __name__ == '__main__':
    unittest.main()
