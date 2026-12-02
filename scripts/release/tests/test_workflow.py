"""Exercise actual workflow source gate and CLI refusal without network/VPS."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest
from unittest.mock import patch
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import release as r

ROOT = Path(__file__).resolve().parents[3]


def workflow_block(source, heading):
    """Выделяет job или step по отступу заголовка."""
    lines = source.splitlines()
    start = lines.index(heading) + 1
    indent = len(heading) - len(heading.lstrip())
    end = next(
        (index for index in range(start, len(lines))
         if lines[index].strip() and not lines[index].startswith(' ' * (indent + 1))),
        len(lines),
    )
    return textwrap.dedent('\n'.join(lines[start:end]))


class Workflow(unittest.TestCase):
    def test_course_sync_waits_for_service_images_under_required_job_name(self):
        ci = (ROOT / '.github/workflows/ci.yml').read_text()
        docker = workflow_block(ci, '  docker:')
        self.assertIn('name: docker', docker.splitlines())
        self.assertIn('needs: [contract, kernel-images, service-checks]', docker.splitlines())
        self.assertNotIn('build/main.Dockerfile', docker)
        self.assertNotIn('  dispatch-cd:', ci)
        course = workflow_block(ci, '  course-sync:')
        self.assertIn('needs: [lint, test, docker]', course.splitlines())

    def test_release_cli_initializes_service_cutover_without_mode_switch(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'state.json'
            env = {'RELEASE_STATE_FILE': str(path), 'RELEASE_ACTION': 'deploy',
                   'GITHUB_RUN_ID': '10', 'GITHUB_RUN_ATTEMPT': '1',
                   'RELEASE_SERVICES': 'all', 'RELEASE_FIRST_CUTOVER': 'true'}
            with patch.dict(os.environ, env, clear=True):
                self.assertEqual(r.main(['init']), 0)
                state = json.loads(path.read_text())
                self.assertTrue(state.get('first_cutover'))
                self.assertEqual(state['selected_services'], ['identity', 'workspace', 'environments', 'onlineconf'])
                os.environ['GITHUB_RUN_ATTEMPT'] = '2'
                with self.assertRaises(r.ReleaseError):
                    r.main(['health'])

    def test_actual_gate_rejects_branch_repository_and_disabled_flag(self):
        import textwrap
        source=(ROOT/'.github/workflows/cd.yml').read_text()
        command=textwrap.dedent(source.split('        run: |\n',1)[1].split('      - name:',1)[0])
        for change in [{},{'GITHUB_REF':'refs/heads/topic'},{'PRODUCTION_ENABLED':'false'},{'GITHUB_REPOSITORY':'other/backend'}]:
            with tempfile.TemporaryDirectory() as d:
                env=dict(os.environ,RELEASE_ACTION='deploy',GITHUB_REPOSITORY=r.REPOSITORY,GITHUB_REF='refs/heads/main',
                         PRODUCTION_ENABLED='true',GITHUB_EVENT_NAME='workflow_dispatch',SOURCE_WORKFLOW=r.REPOSITORY+'/.github/workflows/cd.yml@refs/heads/main',
                         GITHUB_RUN_ID='10',GITHUB_RUN_ATTEMPT='1',GITHUB_STEP_SUMMARY=d+'/summary',GITHUB_ENV=d+'/env',RUNNER_TEMP=d)
                env.update(change)
                result=subprocess.run(['bash','-e','-c',command],env=env,capture_output=True)
                self.assertEqual(result.returncode==0,not bool(change))
                self.assertIn('состояние VPS не проверено',Path(d+'/summary').read_text())
