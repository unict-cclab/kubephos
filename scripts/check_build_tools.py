"""Report when a tool KubePhos builds autoscaler images with needs a security update.

Two tools build the images of repositories, both pinned in the code:
- BuildKit, the image moby/buildkit in plugins/autoscaler-build/runtime/buildkit.go;
- gVisor, the release that isolates the build, in plugins/k3s/runtime/image_builds.go.

A pinned version needs an update when a GitHub advisory affects it, or when a newer
release names security fixes in its notes (GHSA or CVE identifiers, or a security
section), as for the Go, runc or Alpine updates BuildKit ships. Each tool that needs one
gets the body of a GitHub issue; nothing is written for a tool current on security.

Usage: check_build_tools.py REPORT_DIRECTORY. For each tool, <tool>.md is written in the
directory and <tool>_title goes to GITHUB_OUTPUT, empty when no update is needed.
"""
from dataclasses import dataclass
import json
import os
from pathlib import Path
import re
import sys
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
API = 'https://api.github.com'
SECURITY_IDENTIFIERS = re.compile(r'\b(GHSA-[0-9a-z]{4}-[0-9a-z]{4}-[0-9a-z]{4}|CVE-[0-9]{4}-[0-9]{4,})\b')
SECURITY_SECTION = re.compile(r'^#+\s*Security\b', re.IGNORECASE | re.MULTILINE)


@dataclass(frozen=True)
class Tool:
    key: str
    name: str
    repository: str            # owner/name on GitHub
    pinned_in: str             # file that pins the version, from the repository root
    pin: str                   # expression whose group 1 is the pinned tag
    tag: str                   # expression of a stable release tag, with numeric groups
    update: str                # how to update, with {target}

    @property
    def title(self):
        return f'{self.name} security update'

    def pinned(self, source):
        found = re.search(self.pin, source)
        if not found:
            raise ValueError(f'the pinned {self.name} version is not found in {self.pinned_in}')
        return found.group(1)

    def version(self, tag):
        found = re.fullmatch(self.tag, tag or '')
        return tuple(map(int, found.groups())) if found else None


TOOLS = [
    Tool('buildkit', 'BuildKit', 'moby/buildkit', 'plugins/autoscaler-build/runtime/buildkit.go',
         r'"moby/buildkit:(v[0-9]+\.[0-9]+\.[0-9]+)-rootless(?:@sha256:[0-9a-f]{64})?"', r'v([0-9]+)\.([0-9]+)\.([0-9]+)',
         'Set `buildkitImage` in `plugins/autoscaler-build/runtime/buildkit.go` to `moby/buildkit:{target}-rootless@<digest>`, '
         'with the digest of that tag on Docker Hub.'),
    Tool('gvisor', 'gVisor', 'gvisor/gvisor', 'plugins/k3s/runtime/image_builds.go',
         r'gvisorRelease\s*=\s*"(release-[0-9]{8}\.[0-9]+)"', r'release-([0-9]{8})\.([0-9]+)',
         'Set `gvisorRelease` in `plugins/k3s/runtime/image_builds.go` to `{target}` and `gvisorSHA256` to the SHA-256 of '
         '`gvisor-x86_64.tar.bz2` in the `SHA256SUMS` of that release. Clusters get it when they are created again.'),
]


def security_fixes(release):
    """The security fixes the notes of a release name: identifiers, or its security section."""
    body = release.get('body') or ''
    fixes = sorted(set(SECURITY_IDENTIFIERS.findall(body)))
    if not fixes and SECURITY_SECTION.search(body):
        fixes = ['security section']
    return fixes


def security_releases(tool, releases, pinned):
    """Stable releases newer than pinned that name security fixes, oldest first."""
    newer = []
    for release in releases:
        number = tool.version(release.get('tag_name'))
        if release.get('draft') or release.get('prerelease') or not number or number <= tool.version(pinned):
            continue
        fixes = security_fixes(release)
        if fixes:
            newer.append((number, release, fixes))
    return [(release, fixes) for _, release, fixes in sorted(newer, key=lambda item: item[0])]


def report(tool, pinned, advisories, releases, latest):
    """The title and body of the issue, or None when no update is needed for security."""
    fixes = security_releases(tool, releases, pinned)
    if not advisories and not fixes:
        return None
    target = latest.get('tag_name', '')
    lines = [f'KubePhos builds autoscaler images with {tool.name} `{pinned}`; the latest stable release is **{target}**.', '']
    if advisories:
        lines += ['**Advisories that affect the pinned version**', '']
        for advisory in advisories:
            patched = ', '.join(sorted({item.get('first_patched_version') or item.get('patched_versions') or 'see the advisory'
                                        for item in advisory.get('vulnerabilities') or [{}]}))
            lines.append(f"- [{advisory['ghsa_id']}]({advisory['html_url']}) ({advisory.get('severity', 'unknown')}): "
                         f"{advisory.get('summary', '').strip()}. Fixed in {patched}.")
        lines.append('')
    if fixes:
        lines += ['**Newer releases with security fixes**', '']
        for release, identifiers in fixes:
            lines.append(f"- [{release['tag_name']}]({release['html_url']}): {', '.join(identifiers)}")
        lines.append('')
    lines += [
        '**To update**', '',
        '1. ' + tool.update.format(target=target),
        '2. Read the release notes for changes that affect how KubePhos builds images.',
        '3. Run the checks and one autoscaler build on a test cluster.', '',
        'This issue closes itself once the pinned version needs no security update.',
    ]
    return f'{tool.title}: {pinned} → {target}', '\n'.join(lines) + '\n'


def get(path):
    request = urllib.request.Request(API + path, headers={'Accept': 'application/vnd.github+json', 'X-GitHub-Api-Version': '2022-11-28'})
    if os.environ.get('GITHUB_TOKEN'):
        request.add_header('Authorization', 'Bearer ' + os.environ['GITHUB_TOKEN'])
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def advisories_for(tool, pinned, releases):
    """Advisories that affect the pinned version. BuildKit is a Go module with versions, so
    GitHub matches them; gVisor has none, so its own advisories published after the pinned
    release count."""
    if tool.key == 'buildkit':
        return get(f'/advisories?ecosystem=go&affects=github.com/moby/buildkit@{pinned}&per_page=100')
    published = next((release.get('published_at') for release in releases if release.get('tag_name') == pinned), None)
    if not published:
        raise ValueError(f'the pinned {tool.name} release {pinned} is not among its latest releases')
    return [advisory for advisory in get(f'/repos/{tool.repository}/security-advisories?state=published&per_page=100')
            if (advisory.get('published_at') or '') > published]


def main(directory):
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=True)
    outputs = []
    for tool in TOOLS:
        pinned = tool.pinned((ROOT / tool.pinned_in).read_text())
        releases = get(f'/repos/{tool.repository}/releases?per_page=100')
        latest = get(f'/repos/{tool.repository}/releases/latest')
        result = report(tool, pinned, advisories_for(tool, pinned, releases), releases, latest)
        title = ''
        if result:
            title, body = result
            (directory / f'{tool.key}.md').write_text(body)
            print(f'::warning title={tool.title}::{title}')
        else:
            print(f'{tool.name} {pinned} needs no security update; the latest release is {latest.get("tag_name")}.')
        outputs.append(f'{tool.key}_title={title}')
    if os.environ.get('GITHUB_OUTPUT'):
        with open(os.environ['GITHUB_OUTPUT'], 'a') as output:
            output.write('\n'.join(outputs) + '\n')


if __name__ == '__main__':
    main(sys.argv[1])
