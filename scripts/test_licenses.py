"""Every image carries the licenses of the code it ships."""
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[1]


class LicenseTests(unittest.TestCase):
    def test_components_copy_licenses_like_the_main_image(self):
        # Each component builds from its own directory, so each one needs its own copy.
        script = (ROOT / 'scripts/copy_go_licenses.sh').read_text()
        copies = sorted((ROOT / 'components').rglob('copy_go_licenses.sh'))
        self.assertEqual(len(copies), len(list((ROOT / 'components').rglob('go.mod'))))
        for copy in copies:
            self.assertEqual(copy.read_text(), script, copy)

    def test_every_image_ships_its_licenses(self):
        for dockerfile in [ROOT / 'Dockerfile', *(ROOT / 'components').glob('*/Dockerfile')]:
            if dockerfile.parent.name == 'simulator':
                continue  # Python packages bring their license files into the image
            text = dockerfile.read_text()
            self.assertIn('copy_go_licenses.sh', text, dockerfile)
            self.assertRegex(text, r'COPY --from=build \S*/licenses /usr/share/doc/', dockerfile)


if __name__ == '__main__':
    unittest.main()
