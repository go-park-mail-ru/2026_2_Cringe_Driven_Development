"""Общие операции выбора выпуска и работы с файлами GitHub Release."""
import hashlib
import os
import re
import subprocess
from release import HistoricalRunMissing, REPOSITORY, ReleaseError, validate_sha


def tag_sha(tag):
    if not isinstance(tag, str) or not re.fullmatch(r'release-[0-9a-f]{40}', tag):
        raise ReleaseError('Expected release-<full lowercase 40-hex SHA>')
    return tag[8:]


def first_parent_main(directory='.'):
    """Возвращает SHA основной цепочки origin/main от новых к старым.

    directory — checkout, в котором CD перед выбором обновил refs/remotes/origin/main.
    """
    lines = subprocess.run(['git', 'rev-list', '--first-parent', 'refs/remotes/origin/main'], cwd=directory,
                           check=True, capture_output=True, text=True, timeout=60).stdout.split()
    return [validate_sha(sha) for sha in lines]


def select_release(api, requested, history=None):
    """Выбирает SHA выпуска для CD и признак автоматического выбора.

    requested — ввод release_tag: непустой (после обрезки пробелов) задаёт точный тег
    release-<SHA>; пустой выбирает первый commit основной цепочки main с опубликованным
    Release. Draft и prerelease не рассматриваются; порядок публикации и отметка Latest
    не влияют. Проверки самого Release выполняет resolve: повреждённый выбранный выпуск
    не подменяется более старым.
    """
    requested = (requested or '').strip()
    if requested:
        return tag_sha(requested), False
    tags = [row.get('tag_name') for row in api.pages('/releases?per_page=100')
            if row.get('draft') is False and row.get('prerelease') is False]
    for sha in (history or first_parent_main)():
        count = tags.count('release-' + sha)
        if count > 1:
            raise ReleaseError(f'Several Releases for {sha}; the latest release is ambiguous')
        if count:
            return sha, True
    raise ReleaseError('No published Release on the first-parent history of main')


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def gh(*args):
    return subprocess.run(['gh', *args, '--repo', REPOSITORY], check=True, capture_output=True, text=True).stdout


def lookup(api, tag):
    try:
        return api.get('/releases/tags/' + tag)
    except HistoricalRunMissing:
        drafts = [r for r in api.pages('/releases?per_page=100') if r.get('tag_name') == tag]
        if len(drafts) > 1:
            raise ReleaseError('Ambiguous release tag')
        return drafts[0] if drafts else None


def forward_guard(base, target, compare):
    if base and base != target and compare(base, target) != 'ahead':
        raise ReleaseError('CD target is older or divergent; use Rollback explicitly')


def producer_guard():
    if (os.environ.get('GITHUB_REPOSITORY') != REPOSITORY or os.environ.get('GITHUB_REF') != 'refs/heads/main'
            or os.environ.get('GITHUB_EVENT_NAME') != 'push'
            or os.environ.get('GITHUB_WORKFLOW_REF') != REPOSITORY + '/.github/workflows/ci.yml@refs/heads/main'):
        raise ReleaseError('Release publication requires trusted CI push on main')


def output(**values):
    with open(os.environ['GITHUB_OUTPUT'], 'a') as stream:
        for key, value in values.items():
            stream.write(f'{key}={value}\n')
