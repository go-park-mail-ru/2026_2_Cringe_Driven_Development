#!/usr/bin/env python3
"""Общие операции GitHub и CLI выкладки сервисов."""
import argparse
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request

REPOSITORY = 'Cringe-Driven-Development-Team/backend'
RUN_ROOT = f'https://github.com/{REPOSITORY}/actions/runs/'
if __name__ == '__main__':
    sys.modules['release'] = sys.modules[__name__]


SELECTION = {'automatic': 'автоматически, последний опубликованный Release основной цепочки main',
             'explicit': 'задан явно'}


class ReleaseError(Exception):
    """Safe diagnostic without credentials or upstream response bodies."""


class HistoricalRunMissing(ReleaseError):
    """A deleted historical run is unknown, rather than an outage of the API."""


def validate_sha(value):
    if not isinstance(value, str) or not re.fullmatch('[0-9a-fA-F]{40}', value):
        raise ReleaseError('Expected a full 40-hex target SHA')
    return value.lower()


def save(path, state):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(mode='w', dir=path.parent, delete=False) as f:
        json.dump(state, f)
        name = f.name
    os.replace(name, path)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        raise ReleaseError('GitHub redirect refused')


class GitHub:
    def __init__(self, token, opener=None):
        if not token:
            raise ReleaseError('Missing GitHub token')
        self.token = token
        self.opener = opener or urllib.request.build_opener(NoRedirect())
        self.prefix = f'/repos/{REPOSITORY}'

    def request(self, path, body=None, method=None):
        url = urllib.parse.urljoin('https://api.github.com', path)
        u = urllib.parse.urlsplit(url)
        if u.scheme != 'https' or u.netloc != 'api.github.com' or u.username or u.password:
            raise ReleaseError('Untrusted GitHub URL')
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(url, data=data, method=method, headers={
            'Authorization': f'Bearer {self.token}', 'Accept': 'application/vnd.github+json',
            'X-GitHub-Api-Version': '2022-11-28', 'Content-Type': 'application/json'})
        try:
            with self.opener.open(req, timeout=15) as response:
                result = json.load(response)
                link = response.headers.get('Link', '')
                match = re.search(r'<([^>]+)>;\s*rel="next"', link)
                return result, match[1] if match else None
        except urllib.error.HTTPError as error:
            if error.code == 404:
                raise HistoricalRunMissing('GitHub historical resource missing') from None
            raise ReleaseError(f'GitHub HTTP {error.code}') from None
        except (OSError, ValueError):
            raise ReleaseError('GitHub unavailable or invalid JSON') from None

    def get(self, path):
        return self.request(self.prefix + path)[0]

    def pages(self, path, field=None):
        url = self.prefix + path
        expected = urllib.parse.urlsplit(url).path
        seen, rows = set(), []
        while url:
            absolute = urllib.parse.urljoin('https://api.github.com', url)
            if absolute in seen or urllib.parse.urlsplit(absolute).path != expected:
                raise ReleaseError('Invalid GitHub pagination')
            seen.add(absolute)
            body, url = self.request(absolute)
            page = body[field] if field else body
            if not isinstance(page, list):
                raise ReleaseError('Invalid GitHub list')
            rows.extend(page)
        return rows

    def status(self, state, status):
        self.request(self.prefix + f'/deployments/{state["deployment_id"]}/statuses', {
            'state': status, 'environment': 'production', 'environment_url': 'https://cellestial.ru',
            'log_url': RUN_ROOT + str(state['run_id']) + f'/attempts/{state["run_attempt"]}',
            'auto_inactive': False, 'description': 'All mandatory checks passed' if status == 'success' else f'{state.get("error_stage") or status}: see run Summary'})


def md(value):
    return str(value).replace('&', '&amp;').replace('<', '&lt;').replace('>', '&gt;').replace('\n', ' ').replace('|', '\\|')


def source_guard(action):
    if (os.environ.get('GITHUB_REPOSITORY') != REPOSITORY or os.environ.get('GITHUB_REF') != 'refs/heads/main'
            or os.environ.get('PRODUCTION_ENABLED') != 'true'
            or os.environ.get('GITHUB_EVENT_NAME') != 'workflow_dispatch'):
        raise ReleaseError('Production requires the trusted repository, main and PRODUCTION_ENABLED=true')
    workflow = 'cd.yml' if action == 'deploy' else 'rollback.yml'
    if os.environ.get('GITHUB_WORKFLOW_REF') != REPOSITORY + '/.github/workflows/' + workflow + '@refs/heads/main':
        raise ReleaseError('Untrusted production workflow')


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('command', choices=('init', 'prepare', 'reconcile', 'begin', 'switch', 'health', 'observation', 'finalize', 'report'))
    args = parser.parse_args(argv)
    path = Path(os.environ['RELEASE_STATE_FILE'])
    from service_deploy import execute
    return execute(args.command, path)


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (ReleaseError, OSError, KeyError, ValueError):
        print('::error::Release state or operation identity invalid', file=sys.stderr)
        sys.exit(1)
