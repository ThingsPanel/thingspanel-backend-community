"""Create the WeCom group and one-device water-level alarm policy via APIs.

This file is prepared for the disposable tp-wecom-formal147 fixture. It is
not run by this script-writing task. It never registers a plugin or stores a
real webhook; the supplied instance must already be configured for mock mode.
"""
import json
import os
import re
import urllib.error
import urllib.parse
import urllib.request
import uuid

ORIGIN = 'http://127.0.0.1:16516'
PROJECT = 'tp-wecom-formal147'


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def stable(tenant, key):
    return str(uuid.uuid5(uuid.NAMESPACE_OID, PROJECT + '/' + tenant + '/' + key))


def api(path, token, tenant, body=None, idempotency_key=None):
    headers = {
        'Authorization': 'Bearer ' + token,
        'x-token': token,
        'Content-Type': 'application/json',
        'X-Notification-Binding-Version': '2',
    }
    if idempotency_key:
        headers['Idempotency-Key'] = idempotency_key
    data = None if body is None else json.dumps(body, ensure_ascii=False).encode('utf-8')
    req = urllib.request.Request(ORIGIN + path, headers=headers, data=data)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    try:
        with opener.open(req, timeout=35) as response:
            result = json.load(response)
    except urllib.error.HTTPError as error:
        raise SystemExit(f'{path}: HTTP {error.code}') from None
    code = result.get('code', 200) if isinstance(result, dict) else None
    require(code in (0, 200, 201), f'{path}: API returned an error')
    return result.get('data', result)


def publish_native_notification_group(token, tenant, group):
    return api('/api/v1/notification_group/native-publish', token, tenant, {
        'operation': 'publish',
        'nativeGroupId': group['id'],
        'groupRevision': group['revision'],
        'name': group['name'],
        'expectedRouteVersion': 0,
    }, stable(tenant, 'wecom-water-publish'))


def main():
    token = os.environ.get('TP_FIXTURE_TOKEN', '')
    tenant = os.environ.get('TP_FIXTURE_TENANT', '')
    instance = os.environ.get('TP_FIXTURE_INSTANCE', '')
    require(bool(token) and bool(tenant), 'TP_FIXTURE_TOKEN and TP_FIXTURE_TENANT are required')
    require(re.fullmatch(r'[a-zA-Z0-9_-]{1,64}', tenant) is not None, 'invalid fixture tenant')
    require(bool(instance) and len(instance) <= 256, 'TP_FIXTURE_INSTANCE is required')

    device_id = stable(tenant, 'a')
    group_key = stable(tenant, 'wecom-water-group')
    rule_key = stable(tenant, 'wecom-water-alarm-rule')

    instance_view = api('/api/v2/notification-instances/' + urllib.parse.quote(instance, safe=''),
                        token, tenant)
    require(instance_view.get('enabled') is True and instance_view.get('channel') == 'im' and
            instance_view.get('config') == {'mock_mode': True},
            'fixture instance must be enabled, im, and configured with mock_mode=true only')

    group = api('/api/v2/notification-groups', token, tenant, {
        'name': '一号站企业微信群告警',
        'enabled': True,
        'bindings': [{
            'bindingId': 'wecom-water-level',
            'instanceId': instance,
            'recipientSource': {
                'kind': 'literal',
                'recipient': {'kind': 'chat_id', 'address': 'default'},
            },
            'contentBinding': {
                'kind': 'text',
                'title': '水位状态通知',
                'text': '一号水文站水位告警状态变化，请核对触发或恢复记录。',
            },
        }],
    }, group_key)
    group_id = group.get('id')
    revision = group.get('revision')
    require(isinstance(group_id, str) and group_id, 'notification policy was not created')
    require(isinstance(revision, int) and revision > 0, 'notification policy revision is missing')

    published = publish_native_notification_group(token, tenant, {
        'id': group_id, 'revision': revision, 'name': '一号站企业微信群告警',
    })
    require(published.get('published') is True and published.get('nativeGroupId') == group_id,
            'notification policy publication was not confirmed')

    condition = {
        'source': 'self',
        'signal': 'telemetry',
        'key': 'level',
        'operator': '>',
        'value': '5',
        'unit': 'm',
    }
    recovery = {
        'groups': [{
            'conditions': [{
                'source': 'self',
                'signal': 'telemetry',
                'key': 'level',
                'operator': '<',
                'value': '4.5',
                'unit': 'm',
            }],
        }],
        'for': '0s',
    }
    rule = api('/automation-core/v1/rules', token, tenant, {
        'name': '一号站水位高于5米告警',
        'enabled': True,
        'request_id': rule_key,
        'definition': {
            'kind': 'alarm_policy',
            'mode': 'single',
            'scope': 'device',
            'trigger': {
                'groups': [{'conditions': [condition]}],
                'for': '0s',
            },
            'trigger_scope': {'device_ids': [device_id]},
            'recovery': recovery,
            'freshness': {'mode': 'periodic', 'max_age': '2m', 'max_gap': '2m'},
            'targets': {'device_ids': [device_id], 'max_targets': 1},
            'steps': [],
            'alarm': {
                'key': 'wecom-water-level-high',
                'sources': ['detector'],
                'notify_policy_id': group_id,
                'notify_revision': revision,
            },
        },
    })
    rule_id = rule.get('id')
    require(isinstance(rule_id, str) and rule_id, 'alarm rule was not created')
    print(json.dumps({'notification_policy_id': group_id, 'notification_revision': revision,
                      'rule_id': rule_id, 'device_id': device_id}, ensure_ascii=False))


if __name__ == '__main__':
    main()
