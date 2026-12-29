"""Image retention exercises the complete updater with a fake Docker daemon."""
import os
import subprocess
import unittest
import test_update

class UpdateCleanupTests(unittest.TestCase):
    def setUp(self):
        fixture = test_update.UpdateTests()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        self.fixture = fixture
        binary = fixture.base / 'bin/docker'
        binary.write_text('''#!/usr/bin/env bash
set -eu
printf '%s\n' "$*" >> "$UPDATE_TEST_LOG"
case "$*" in
 *'psql '*) printf '0\n';;
 *'config --images'*) printf 'postgres:18\nghcr.io/unict-cclab/kubephos:%s\nghcr.io/unict-cclab/kubephos:v4-simulator\n' "${CONFIGURED:-v4}"
  printf 'liquibase/liquibase:4\n';;
 'image ls '*'component=simulator'*) printf 'sha256:sim-active\nsha256:sim-rollback\nsha256:sim-old\nsha256:sim-build-old\n';;
 'image ls '*'dangling=true'*'label=io.kubephos.component')
  printf '2026-11-12|sha256:build-running|<none>:<none>\n'
  printf '2026-11-08|sha256:untagged|ghcr.io/unict-cclab/kubephos:<none>\n'
  printf '%s|sha256:build-old|<none>:<none>\n' "${BUILD_DATE:-2026-11-07}"
  printf '2026-11-07|sha256:sim-build-old|<none>:<none>\n';;
 'image ls '*)
  printf '2026-11-12|sha256:sim-active|ghcr.io/unict-cclab/kubephos:v4-simulator\n'
  printf '2026-11-12|sha256:active|ghcr.io/unict-cclab/kubephos:v4\n'
  printf '2026-11-11|sha256:sim-rollback|ghcr.io/unict-cclab/kubephos:v3-simulator\n'
  printf '2026-11-11|sha256:rollback|ghcr.io/unict-cclab/kubephos:v3\n'
  printf '2026-11-10|sha256:sim-old|ghcr.io/unict-cclab/kubephos:v2-simulator\n'
  printf '2026-11-10|sha256:other-install|ghcr.io/unict-cclab/kubephos:v2\n'
  printf '2026-11-09|sha256:old|ghcr.io/unict-cclab/kubephos:v1\n'
  printf '2026-11-08|sha256:untagged|ghcr.io/unict-cclab/kubephos:<none>\n'
  printf '2026-11-08|sha256:foreign|unrelated/service:v1\n';;
 'ps -aq') printf 'container1\ncontainer2\n';;
 'inspect '*)
  [[ "${INSPECT_FAIL:-}" != yes ]] || exit 1
  printf 'sha256:active\nsha256:sim-active\nsha256:other-install\nsha256:build-running\n';;
esac
''')
        binary.chmod(0o755)

    def run_update(self, **extra):
        fixture = self.fixture
        result = subprocess.run([str(fixture.installation/'update.sh'),'--no-pull'],
            env={**fixture.env, **extra}, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        return fixture.log.read_text().splitlines()

    def test_removes_only_old_unreferenced_release_and_retains_rollback(self):
        calls = self.run_update()
        removed = [c for c in calls if c.startswith('image rm')]
        # Old releases go, tagged or left untagged by a newer pull or local build of the same tag.
        self.assertEqual(set(removed), {'image rm ghcr.io/unict-cclab/kubephos:v1', 'image rm sha256:untagged', 'image rm ghcr.io/unict-cclab/kubephos:v2-simulator',
                                        'image rm sha256:build-old', 'image rm sha256:sim-build-old'})
        self.assertFalse(any('prune' in c or 'volume rm' in c or '--force' in c for c in calls))

    def test_retains_the_latest_replaced_local_build_as_rollback(self):
        calls = self.run_update(BUILD_DATE='2026-11-13')
        self.assertNotIn('image rm sha256:build-old', calls)
        self.assertIn('image rm ghcr.io/unict-cclab/kubephos:v3', calls)

    def test_never_removes_the_configured_release_even_when_dated_before_others(self):
        calls = self.run_update(CONFIGURED='v1')
        self.assertNotIn('image rm ghcr.io/unict-cclab/kubephos:v1', calls)
        self.assertIn('image rm sha256:build-old', calls)

    def test_failed_reference_inventory_never_deletes_images(self):
        calls = self.run_update(INSPECT_FAIL='yes')
        self.assertFalse(any(c.startswith('image rm') for c in calls))
