import copy
import json
import pathlib
import tempfile
import unittest
from unittest.mock import Mock, patch

import notification_cutover as upgrade
from deployment_guard import restore_services_on_failure


class CutoverTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        export = self.root / upgrade.EXPORT
        export.parent.mkdir(parents=True)
        export.write_text('fixture')
        self.services = {
            'notification-core': {'environment': {'NOTIFICATION_SOURCE_DEPLOYMENT_ID': 'site', upgrade.SMTP: 'existing',
                'NOTIFICATION_KEYRING_B64': 'keyring', 'NOTIFICATION_ACTIVE_KEY_REF': 'ref', 'PG': 'secret'}},
            'encore-api': {'environment': {'TP_SOURCE_DEPLOYMENT_ID': 'site', 'PG': 'other'}},
        }
        self.server = {'host': '127.0.0.1:5432', 'databases': {
            key: {'name': key, 'username': key, 'password': {'$env': 'PG'}}
            for key in ('automation', 'notification')}}
        self.manifest = {'sha256': {upgrade.EXPORT: 'sql', upgrade.BINARY: 'tool'}}
        self.sql = self.patched('query', return_value='1')
        self.backup = self.patched('backup', return_value='private')
        self.source = {'tenant': 't', 'deployment': 'site', 'default': 'group',
                       'routes': [{'alias': 'old', 'policy': 'group', 'revision': 7}]}
        self.core = copy.deepcopy(self.source)
        self.core['routes'][0]['purpose'] = 'alarm'
        self.rules = dict(checked=3, revisions=1, applied=False, reselect=['disabled'], result_hash='ok')
        self.history = {}
        self.writes = []
        self.applied = False

    def patched(self, name, **kwargs):
        obj = patch.object(upgrade, name, **kwargs)
        self.addCleanup(obj.stop)
        return obj.start()

    def command(self, stage, payload, apply=False):
        if apply:
            self.writes.append(stage)
        if stage == 'core':
            if apply:
                self.history['t'] = [['group', 1], ['group', 1, 7, True, 'alarm']]
                return dict(self.core, applied=True)
            return self.core
        result = dict(self.rules, revisions=0 if self.applied else 1, applied=apply)
        if apply:
            self.assertTrue(payload['applied'])
            self.applied = True
        return result

    def load(self, coordinated=True):
        c = upgrade.NotificationCutover(self.root, self.root, self.manifest, self.services, self.server,
                                        'community', coordinated)
        c.inventory = Mock(return_value={'t': self.source})
        c.publications = lambda: self.history
        c.command = self.command
        return c

    def test_fails_before_stopping_for_wrong_scope_or_artifact(self):
        with self.assertRaisesRegex(RuntimeError, 'joint'):
            self.load(False)
        c = self.load()
        self.assertEqual(c.env['notification']['PGPASSWORD'], 'secret')
        self.assertEqual(c.env['automation']['PGPASSWORD'], 'other')
        self.assertNotIn('NOTIFICATION_KEYRING_B64', c.env['automation'])
        self.services['encore-api']['environment']['TP_SOURCE_DEPLOYMENT_ID'] = 'other'
        with self.assertRaisesRegex(RuntimeError, 'Mismatched'):
            self.load()
        self.manifest['sha256'].pop(upgrade.BINARY)
        with self.assertRaisesRegex(RuntimeError, 'bundle'):
            self.load()

    def test_email_handoff_is_private_once_and_only_to_notification_core(self):
        env = self.services['notification-core']['environment']
        self.load().configure_email(self.services)
        self.assertEqual(env.pop(upgrade.SMTP), 'existing')
        account = dict(host='mail.invalid', port=465, from_email='test@example.invalid',
                       from_password='fixture-$VALUE', ssl=True, unrelated='unused')
        self.sql.side_effect = ['1', '2', '3', json.dumps([account])]
        c = self.load()
        c.configure_email(self.services)
        self.assertNotIn('$', env[upgrade.SMTP])
        account.pop('unrelated')
        self.assertEqual(json.loads(env.pop(upgrade.SMTP)), account)
        self.assertNotIn(upgrade.SMTP, self.services['encore-api']['environment'])
        c.record('completed')
        self.assertNotIn('fixture', c.path.read_text())
        self.sql.side_effect = ['1', '2', '3']
        self.load(False).configure_email(self.services)
        self.assertNotIn(upgrade.SMTP, env)

    def test_disabled_or_ambiguous_platform_email_never_selected(self):
        self.sql.return_value = '[]'
        self.assertIsNone(upgrade.platform_email('community'))
        for rows in ('[{},{}]', '[null]', '[{"host":"mail.invalid"}]'):
            self.sql.return_value = rows
            with self.assertRaises(RuntimeError):
                upgrade.platform_email('community')

    def test_global_queues_block_even_without_routes(self):
        c = self.load()
        for i in range(3):
            self.sql.side_effect = ['0'] * i + ['1']
            with self.assertRaisesRegex(RuntimeError, 'pending'):
                upgrade.NotificationCutover.inventory(c)

    def test_failed_preflight_restores_gin_without_applying_any_tenant(self):
        c = self.load()
        c.inventory.return_value['last'] = dict(self.source, tenant='last')
        c.command = Mock(side_effect=[self.core, self.rules, RuntimeError('bad tenant')])
        order = []
        with self.assertRaisesRegex(RuntimeError, 'bad tenant'):
            c.upgrade(lambda args: order.append(args[1]), lambda: order.append('native'),
                      lambda: order.append('schema'), lambda: order.append('backend'))
        self.assertEqual(order, ['native', 'stop', 'schema', 'restart'])
        self.assertFalse(c.path.exists())
        self.assertFalse(self.writes)

    def test_joint_upgrade_orders_writers_and_only_backs_up_once(self):
        order = []
        self.backup.side_effect = lambda *args: order.append('backup') or 'private'

        def switch():
            self.assertEqual(self.load().phase, 'applying')
            self.assertEqual(self.writes, [])
            order.append('new-backend')

        c = self.load()
        c.upgrade(lambda args: order.append(args[1]), lambda: order.append('stop-native'),
                  lambda: order.append('schema'), switch)
        self.assertEqual(order, ['stop-native', 'stop', 'backup', 'schema', 'new-backend'])
        self.assertEqual(c.phase, 'converted')
        self.assertEqual(self.writes, ['core', 'rules'])
        c = self.load()
        c.upgrade(None, Mock(), Mock(), Mock())
        c.inventory.assert_not_called()
        self.backup.assert_called_once()
        self.assertEqual(self.writes, ['core', 'rules'])

    def test_cannot_switch_without_persisting_the_plan(self):
        c = self.load()
        self.patched('private_json', side_effect=OSError('no space'))
        backend = Mock()
        calls = []
        with self.assertRaisesRegex(OSError, 'no space'):
            c.upgrade(calls.append, Mock(), Mock(), backend)
        self.assertEqual(c.phase, 'initial')
        self.assertEqual(calls[-1][-2:], ['restart', upgrade.APP])
        self.assertFalse(self.writes)
        backend.assert_not_called()

    def test_publications_without_receipt_block_reimport(self):
        c = self.load()
        self.history['unexpected'] = [['g', 1]]
        with self.assertRaisesRegex(RuntimeError, 'without an upgrade receipt'):
            c.prepare(c.inventory(), 'backup')

    def test_resume_unrestricted_publication_with_omitted_purpose(self):
        self.core['routes'][0].pop('purpose')
        c = self.load()
        c.prepare(c.inventory(), 'backup')
        self.history['t'] = [['group', 1], ['group', 1, 7, True, '']]
        self.load().apply()
        self.assertEqual(self.writes, ['rules'])

    def test_lost_commit_responses_and_normal_redeploy(self):
        c = self.load()
        c.prepare(c.inventory(), 'backup')
        for lost in ('core', 'rules'):
            c = self.load()

            def interrupted(stage, payload, apply=False):
                result = self.command(stage, payload, apply)
                if apply and stage == lost:
                    raise ConnectionError()
                return result

            c.command = interrupted
            with self.assertRaises(ConnectionError):
                c.apply()
        c = self.load()
        c.apply()
        self.assertEqual(self.writes, ['core', 'rules'])
        self.assertEqual(self.load().phase, 'converted')
        with self.assertRaisesRegex(RuntimeError, 'joint'):
            self.load(False)
        c.complete()
        c = self.load(False)
        self.assertEqual(c.phase, 'completed')
        c.upgrade(None, None, Mock(), Mock())
        c.inventory.assert_not_called()
        self.backup.assert_not_called()
        self.assertNotIn('secret', c.path.read_text())
        self.sql.return_value = '2'
        with self.assertRaisesRegex(RuntimeError, 'active databases'):
            self.load()

    def test_reject_drift_even_with_identical_counts(self):
        c = self.load()
        c.prepare(c.inventory(), 'backup')
        c = self.load()
        self.history['t'] = [['group', 1], ['group', 1, 8, True, 'alarm']]
        with self.assertRaisesRegex(RuntimeError, 'policies differ'):
            c.apply()
        self.history.clear()
        self.rules['result_hash'] = 'changed'
        with self.assertRaisesRegex(RuntimeError, 'revisions differ'):
            c.apply()
        self.source['default'] = ''
        with self.assertRaisesRegex(RuntimeError, 'sources changed'):
            c.apply()
        self.assertFalse(self.writes)

    def test_failure_after_activation_never_restarts_old_writer(self):
        path = self.root / 'compose'
        path.write_text('original')
        calls = []
        with self.assertRaisesRegex(RuntimeError, 'health'):
            with restore_services_on_failure(path, ['encore-api', 'notification-core'], calls.append,
                                             allow_restore=lambda: False):
                path.write_text('new')
                raise RuntimeError('health')
        self.assertEqual(path.read_text(), 'new')
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][-3:], ['stop', 'encore-api', 'notification-core'])
