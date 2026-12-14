"""Exercise the BuildKit security check without contacting GitHub."""
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_buildkit  # noqa: E402


def release(tag, body='', prerelease=False):
    return {'tag_name': tag, 'html_url': f'https://github.com/moby/buildkit/releases/tag/{tag}', 'body': body, 'prerelease': prerelease, 'draft': False}


class BuildKitCheckTests(unittest.TestCase):
    def test_reads_the_version_pinned_in_the_build_plugin(self):
        self.assertRegex(check_buildkit.pinned_version(check_buildkit.PINNED_IN.read_text()), r'^[0-9]+\.[0-9]+\.[0-9]+$')
        with self.assertRaises(ValueError):
            check_buildkit.pinned_version('buildkitImage = "moby/buildkit:latest"')

    def test_a_current_version_needs_no_issue(self):
        releases = [release('v0.35.2', 'Fixes GHSA-aaaa-bbbb-cccc'), release('v0.36.0-rc1', 'CVE-2026-12345', prerelease=True)]
        self.assertIsNone(check_buildkit.report('0.35.2', [], releases, release('v0.35.2')))

    def test_a_newer_release_without_security_fixes_needs_no_issue(self):
        self.assertIsNone(check_buildkit.report('0.35.2', [], [release('v0.36.0', 'New features')], release('v0.36.0')))

    def test_an_advisory_on_the_pinned_version_asks_for_the_latest_release(self):
        advisory = {'ghsa_id': 'GHSA-4vrq-3vrq-g6gg', 'html_url': 'https://github.com/advisories/GHSA-4vrq-3vrq-g6gg', 'severity': 'high', 'summary': 'Escape from the build',
                    'vulnerabilities': [{'first_patched_version': '0.28.1'}]}
        title, body = check_buildkit.report('0.28.0', [advisory], [], release('v0.35.2'))
        self.assertEqual(title, 'BuildKit security update: v0.28.0 → v0.35.2')
        self.assertIn('GHSA-4vrq-3vrq-g6gg', body)
        self.assertIn('(high)', body)
        self.assertIn('moby/buildkit:v0.35.2-rootless', body)

    def test_newer_releases_that_name_security_fixes_are_listed_oldest_first(self):
        releases = [release('v0.36.1', 'Updates runc for CVE-2026-11111 and CVE-2026-11111'), release('v0.36.0', 'Go update: GHSA-abcd-efgh-ijkl'), release('v0.35.1', 'CVE-2026-00001')]
        title, body = check_buildkit.report('0.35.2', [], releases, release('v0.36.1'))
        self.assertTrue(title.endswith('v0.35.2 → v0.36.1'))
        self.assertLess(body.index('v0.36.0]'), body.index('v0.36.1]'))
        self.assertEqual(body.count('CVE-2026-11111'), 1)
        self.assertNotIn('CVE-2026-00001', body)


if __name__ == '__main__':
    unittest.main()
