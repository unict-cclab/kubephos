"""Exercise the security check of the build tools without contacting GitHub."""
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_build_tools  # noqa: E402

BUILDKIT, GVISOR = check_build_tools.TOOLS


def release(repository, tag, body='', prerelease=False):
    return {'tag_name': tag, 'html_url': f'https://github.com/{repository}/releases/tag/{tag}', 'body': body, 'prerelease': prerelease, 'draft': False}


class BuildToolsCheckTests(unittest.TestCase):
    def test_reads_the_versions_pinned_in_the_code(self):
        for tool, expected in ((BUILDKIT, r'^v[0-9]+\.[0-9]+\.[0-9]+$'), (GVISOR, r'^release-[0-9]{8}\.[0-9]+$')):
            self.assertRegex(tool.pinned((check_build_tools.ROOT / tool.pinned_in).read_text()), expected)
        with self.assertRaises(ValueError):
            BUILDKIT.pinned('buildkitImage = "moby/buildkit:latest"')

    def test_a_current_version_needs_no_issue(self):
        releases = [release('moby/buildkit', 'v0.35.2', 'Fixes GHSA-aaaa-bbbb-cccc'), release('moby/buildkit', 'v0.36.0-rc1', 'CVE-2026-12345', prerelease=True)]
        self.assertIsNone(check_build_tools.report(BUILDKIT, 'v0.35.2', [], releases, release('moby/buildkit', 'v0.35.2')))

    def test_a_newer_release_without_security_fixes_needs_no_issue(self):
        latest = release('gvisor/gvisor', 'release-20261214.0', 'Faster netstack')
        self.assertIsNone(check_build_tools.report(GVISOR, 'release-20261207.4', [], [latest], latest))

    def test_an_advisory_on_the_pinned_version_asks_for_the_latest_release(self):
        advisory = {'ghsa_id': 'GHSA-4vrq-3vrq-g6gg', 'html_url': 'https://github.com/advisories/GHSA-4vrq-3vrq-g6gg', 'severity': 'high', 'summary': 'Escape from the build',
                    'vulnerabilities': [{'first_patched_version': '0.28.1'}]}
        title, body = check_build_tools.report(BUILDKIT, 'v0.28.0', [advisory], [], release('moby/buildkit', 'v0.35.2'))
        self.assertEqual(title, 'BuildKit security update: v0.28.0 → v0.35.2')
        self.assertIn('GHSA-4vrq-3vrq-g6gg', body)
        self.assertIn('(high)', body)
        self.assertIn('moby/buildkit:v0.35.2-rootless@<digest>', body)

    def test_newer_gvisor_releases_with_security_fixes_are_listed_oldest_first(self):
        releases = [
            release('gvisor/gvisor', 'release-20261221.0', '### Security\nFix a netstack bug'),
            release('gvisor/gvisor', 'release-20261214.1', 'Fixes CVE-2026-11111 and CVE-2026-11111'),
            release('gvisor/gvisor', 'release-20261207.3', 'CVE-2026-00001'),
        ]
        title, body = check_build_tools.report(GVISOR, 'release-20261207.4', [], releases, releases[0])
        self.assertEqual(title, 'gVisor security update: release-20261207.4 → release-20261221.0')
        self.assertLess(body.index('release-20261214.1]'), body.index('release-20261221.0]'))
        self.assertEqual(body.count('CVE-2026-11111'), 1)
        self.assertIn('security section', body)
        self.assertNotIn('CVE-2026-00001', body)
        self.assertIn('gvisorSHA256', body)


if __name__ == '__main__':
    unittest.main()
