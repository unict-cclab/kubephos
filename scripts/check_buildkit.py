"""Report when the BuildKit image KubePhos builds autoscalers with needs a security update.

The image is pinned in plugins/autoscaler-build/runtime/buildkit.go. The pinned version
needs an update when a reviewed GitHub advisory affects it, or when a newer release names
security fixes (GHSA or CVE identifiers) in its notes, as for the Go, runc or Alpine
updates the image ships. The report is written as the body of a GitHub issue; nothing is
written when the pinned version is current on security.

Usage: check_buildkit.py REPORT_FILE. The title of the issue goes to GITHUB_OUTPUT.
"""
import json
import os
from pathlib import Path
import re
import sys
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
PINNED_IN = ROOT / 'plugins/autoscaler-build/runtime/buildkit.go'
PACKAGE = 'github.com/moby/buildkit'
API = 'https://api.github.com'
TITLE = 'BuildKit security update'
SECURITY_MARKERS = re.compile(r'\b(GHSA-[0-9a-z]{4}-[0-9a-z]{4}-[0-9a-z]{4}|CVE-[0-9]{4}-[0-9]{4,})\b')


def pinned_version(source):
    found = re.search(r'"moby/buildkit:v([0-9]+\.[0-9]+\.[0-9]+)-rootless(?:@sha256:[0-9a-f]{64})?"', source)
    if not found:
        raise ValueError('the pinned moby/buildkit rootless image is not found')
    return found.group(1)


def version(text):
    found = re.fullmatch(r'v?([0-9]+)\.([0-9]+)\.([0-9]+)', text or '')
    return tuple(map(int, found.groups())) if found else None


def security_releases(releases, pinned):
    """Stable releases newer than pinned whose notes name security fixes, oldest first."""
    newer = []
    for release in releases:
        number = version(release.get('tag_name'))
        if release.get('draft') or release.get('prerelease') or not number or number <= version(pinned):
            continue
        identifiers = sorted(set(SECURITY_MARKERS.findall(release.get('body') or '')))
        if identifiers:
            newer.append((number, release, identifiers))
    return [(release, identifiers) for _, release, identifiers in sorted(newer, key=lambda item: item[0])]


def report(pinned, advisories, releases, latest):
    """The title and body of the issue, or None when no update is needed for security."""
    fixes = security_releases(releases, pinned)
    if not advisories and not fixes:
        return None
    target = latest.get('tag_name', '')
    lines = [f'KubePhos builds autoscaler images with `moby/buildkit:v{pinned}-rootless`; the latest stable release is **{target}**.', '']
    if advisories:
        lines += ['**Advisories that affect the pinned version**', '']
        for advisory in advisories:
            patched = ', '.join(sorted({item.get('first_patched_version') or 'none yet' for item in advisory.get('vulnerabilities', [])}))
            lines.append(f"- [{advisory['ghsa_id']}]({advisory['html_url']}) ({advisory.get('severity', 'unknown')}): {advisory.get('summary', '').strip()}. Fixed in {patched}.")
        lines.append('')
    if fixes:
        lines += ['**Newer releases with security fixes**', '']
        for release, identifiers in fixes:
            lines.append(f"- [{release['tag_name']}]({release['html_url']}): {', '.join(identifiers)}")
        lines.append('')
    lines += [
        '**To update**',
        '',
        f'1. Set `buildkitImage` in `plugins/autoscaler-build/runtime/buildkit.go` to `moby/buildkit:{target}-rootless@<digest>`, with the digest of that tag on Docker Hub.',
        '2. Read the release notes for changes to rootless mode, `buildctl-daemonless.sh` or `buildkitd.toml`.',
        '3. Run the checks and one autoscaler build on a test cluster.',
        '',
        'This issue closes itself once the pinned version needs no security update.',
    ]
    return f'{TITLE}: v{pinned} → {target}', '\n'.join(lines) + '\n'


def get(path):
    request = urllib.request.Request(API + path, headers={'Accept': 'application/vnd.github+json', 'X-GitHub-Api-Version': '2022-11-28'})
    if os.environ.get('GITHUB_TOKEN'):
        request.add_header('Authorization', 'Bearer ' + os.environ['GITHUB_TOKEN'])
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def main(report_file):
    pinned = pinned_version(PINNED_IN.read_text())
    advisories = get(f'/advisories?ecosystem=go&affects={PACKAGE}@{pinned}&per_page=100')
    releases = get('/repos/moby/buildkit/releases?per_page=50')
    latest = get('/repos/moby/buildkit/releases/latest')
    result = report(pinned, advisories, releases, latest)
    title = ''
    if result:
        title, body = result
        Path(report_file).write_text(body)
        print(f'::warning title={TITLE}::{title}')
    else:
        print(f'BuildKit v{pinned} needs no security update; the latest release is {latest.get("tag_name")}.')
    if os.environ.get('GITHUB_OUTPUT'):
        with open(os.environ['GITHUB_OUTPUT'], 'a') as output:
            output.write(f'title={title}\n')


if __name__ == '__main__':
    main(sys.argv[1])
