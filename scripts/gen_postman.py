#!/usr/bin/env python3
"""Generate scenario-wise Postman collections from docs/resolved_swagger.json.
Usage: python3 scripts/gen_postman.py   (writes docs/postman/*.postman_collection.json)"""
import json, re, os, collections, uuid
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SW = json.load(open(os.path.join(ROOT, 'docs/resolved_swagger.json')))
OUT = os.path.join(ROOT, 'docs/postman')
PFX = '/becrmpliportal/v1'
SCHEMAS = SW['components']['schemas']
SCHEMA_URL = 'https://schema.getpostman.com/json/collection/v2.1.0/collection.json'

SCENARIOS = {  # tag -> scenario name
 'NameChange': 'Name Change', 'AddressChange': 'Address Change', 'BankDetail': 'Bank Detail Change',
 'BillingChange': 'Billing Change', 'Assignment': 'Policy Assignment',
 'ManualEmailChange': 'Email Change', 'EmailChange': 'Email Change',
 'ManualMobileChange': 'Mobile Change', 'MobileChange': 'Mobile Change',
 'Form121': 'Form 121 UIN', 'CIDMerge': 'CID Merge and Unmerge', 'CIDUnmerge': 'CID Merge and Unmerge',
 'Payment': 'Payments PMTGW and eNACH', 'Enach': 'Payments PMTGW and eNACH',
 'CPC': 'CPC Applications', 'CPCApplications': 'CPC Applications',
 'CustomerLead': 'Customer Lead and Onboarding', 'CustomerOnboarding': 'Customer Lead and Onboarding',
 'PortalCID': 'Customer Portal Registration', 'PolicyVerifyProxy': 'Customer Portal Registration',
 'AadhaarOTP': 'Aadhaar OTP', 'MasterDataProxy': 'Master Data', 'PolicyIssueOffice': 'Master Data',
 'PolicyMapping': 'Policy Mapping', 'Document': 'Documents', 'Status': 'Status and Tracking',
 'PANChange': 'PAN Change', 'FinacleAccountInquiry': 'Core Banking',
 'CustomerDetailsUpdate': 'Customer Details Update', 'CustomerDOBGenderMatch': 'Customer Details Update',
}
ORDER = ['initiate','verify-otp','confirm','submit','data-entry','qc-review','approve','reject']

def resolve(s, depth=0):
    if not isinstance(s, dict): return {}
    if '$ref' in s: return resolve(SCHEMAS.get(s['$ref'].split('/')[-1], {}), depth)
    return s

def example(s, depth=0, name=''):
    s = resolve(s)
    if depth > 5: return None
    if 'example' in s and s['example'] is not None: return s['example']
    if 'enum' in s: return s['enum'][0]
    t = s.get('type')
    if t == 'object' or 'properties' in s:
        return {k: example(v, depth+1, k) for k, v in s.get('properties', {}).items()}
    if t == 'array': return [example(s.get('items', {}), depth+1, name)]
    if t == 'integer': return 1
    if t == 'number': return 1.0
    if t == 'boolean': return False
    fmt = s.get('format')
    if fmt == 'date-time': return '2026-01-01T00:00:00Z'
    if fmt == 'date': return '1990-05-14'
    if fmt == 'uuid': return '550e8400-e29b-41d4-a916-416005490000'
    return f'<{name or "string"}>'

VARMAP = {'customer_id': '{{customer_id}}', 'office_id': '{{office_id}}', 'reviewed_by': '{{qc_user}}',
          'approved_by': '{{approver}}', 'uploaded_by': '{{uploader}}', 'created_by': '{{uploader}}',
          'channel': 'Portal', 'auth_method': 'MANUAL', 'document_type': 'GAZETTE_NOTIFICATION', 'decision': 'FORWARD', 'mobile_number': '{{mobile_number}}', 'request_id': '{{request_id}}',
          'new_pan': 'ABCDE1234F'}
# Per-scenario overrides of VARMAP (e.g. the document type a journey accepts).
SCENARIO_VARMAP = {'PAN Change': {'document_type': 'PAN_CARD', 'channel': 'IMS'}}

RAW = '__RAW__'  # marks a {{variable}} that must be emitted unquoted (numeric JSON field)

def fill(o, vm=None):
    vm = VARMAP if vm is None else vm
    if isinstance(o, dict):
        out = {}
        for k, v in o.items():
            if k in vm and not isinstance(v, (dict, list)):
                val = vm[k]
                # Integer field filled with a {{variable}}: keep it a JSON number.
                if isinstance(v, int) and not isinstance(v, bool) and isinstance(val, str) and val.startswith('{{'):
                    val = RAW + val + RAW
                out[k] = val
            else:
                out[k] = fill(v, vm)
        return out
    if isinstance(o, list): return [fill(x, vm) for x in o]
    return o

def dump_body(o):
    return re.sub(r'"' + RAW + r'(\{\{\w+\}\})' + RAW + r'"', r'\1', json.dumps(o, indent=2))

def sort_key(item):
    m, path, op = item
    last = [x for x in path.split('/') if x and not x.startswith('{')][-1]
    i = ORDER.index(last) if last in ORDER else (len(ORDER) + (0 if m == 'GET' else 1))
    return (i, path)

def build(m, path, op, has_variant, scen=''):
    vm = {**VARMAP, **SCENARIO_VARMAP.get(scen, {})}
    if path.endswith('/approve'):
        vm['decision'] = 'APPROVE'  # approve endpoints take APPROVE / REJECT / SEND_BACK, not FORWARD
    seg = path.split('/')
    url_path = []
    for s in seg[1:]:
        url_path.append(re.sub(r'\{(\w+)\}', r'{{\1}}', s))
    first_is_nfs_like = has_variant
    parts = (['{{channel_prefix}}'] if False else [])
    raw_path = '/'.join(url_path)
    prefix = '{{channel_prefix}}' if has_variant else ''
    raw = '{{base_url}}' + prefix + '/' + raw_path
    params = op.get('parameters', [])
    has_file = any(p['name'] == 'file' for p in params if p.get('in') == 'query')
    headers, body, query = [], None, []
    if has_file:  # multipart: swagger lists the form fields as query params
        fields = []
        for p in params:
            if p['in'] != 'query': continue
            if p['name'] == 'file':
                fields.append({'key': 'file', 'type': 'file', 'src': []})
            else:
                v = vm.get(p['name'])
                if v is None:
                    v = str(example(p.get('schema', {}), 0, p['name']))
                fields.append({'key': p['name'], 'value': v, 'type': 'text',
                               'disabled': not p.get('required', False) and p['name'] not in vm})
        body = {'mode': 'formdata', 'formdata': fields}
    else:
        for p in params:
            if p['in'] == 'query':
                v = vm.get(p['name']) or str(example(p.get('schema', {}), 0, p['name']))
                query.append({'key': p['name'], 'value': v, 'disabled': not p.get('required', False)})
            elif p['in'] == 'header':
                headers.append({'key': p['name'], 'value': '', 'disabled': not p.get('required', False)})
        rb = op.get('requestBody')
        if rb:
            js = rb['content'].get('application/json', {}).get('schema', {})
            headers.append({'key': 'Content-Type', 'value': 'application/json'})
            body = {'mode': 'raw', 'raw': dump_body(fill(example(js), vm)),
                    'options': {'raw': {'language': 'json'}}}
    url = {'raw': raw + ('?' + '&'.join(f"{q['key']}={q['value']}" for q in query) if query else ''),
           'host': ['{{base_url}}'], 'path': ([prefix.strip('{}') and '{{channel_prefix}}'] if prefix else []) + url_path,
           'variable': [{'key': k, 'value': f'{{{{{k}}}}}'} for k in re.findall(r'\{(\w+)\}', path)]}
    if prefix:  # keep prefix as its own path segment-less token
        url['host'] = ['{{base_url}}{{channel_prefix}}']; url['path'] = url_path
    if query: url['query'] = query
    req = {'method': m, 'header': headers, 'url': url,
           'description': op.get('description') or op.get('summary', '')}
    if body: req['body'] = body
    item = {'name': f"{m} {op.get('summary') or path}", 'request': req, 'response': []}
    if path.endswith('/initiate') or path.endswith('/submit') and m == 'POST' and 'manual' in path:
        item['event'] = [{'listen': 'test', 'script': {'type': 'text/javascript', 'exec': [
            "const j = pm.response.json();",
            "if (j && j.data && j.data.request_id) pm.collectionVariables.set('request_id', j.data.request_id);",
            "if (j && j.data && j.data.ticket_number) pm.collectionVariables.set('ticket_number', j.data.ticket_number);"]}}]
    return item

ops = collections.defaultdict(list)
all_paths = set(SW['paths'])
for full, v in SW['paths'].items():
    rest = full[len(PFX):]
    if rest.split('/')[1] in ('ap', 'cg', 'cp'): continue
    has_variant = (PFX + '/cp' + rest) in all_paths
    for m, op in v.items():
        tag = op.get('tags', ['?'])[0]
        scen = 'Common NFS Request Actions' if rest.startswith('/nfs/requests') else SCENARIOS.get(tag, tag)
        ops[scen].append((m.upper(), rest, op, has_variant))

VARS = {'base_url': 'http://localhost:8080/v1', 'channel_prefix': '', 'token': '', 'customer_id': '100000001',
        'office_id': '17102077', 'qc_user': '900001', 'approver': '900002', 'uploader': '900001',
        'mobile_number': '9886557929', 'request_id': '', 'ticket_number': ''}
os.makedirs(OUT, exist_ok=True)
index = []
for scen, lst in sorted(ops.items()):
    lst.sort(key=lambda x: sort_key(x[:3]))
    items = [build(m, p, op, hv, scen) for m, p, op, hv in lst]
    col = {'info': {'name': f'CRM PLI Portal - {scen}', '_postman_id': str(uuid.uuid5(uuid.NAMESPACE_URL, scen)),
                    'description': f'Scenario: {scen}. Generated from docs/resolved_swagger.json by scripts/gen_postman.py. '
                                   'Run requests top to bottom; initiate calls store request_id / ticket_number automatically. '
                                   'Set channel_prefix to /cp (customer portal), /ap (agent portal) or /cg where applicable.',
                    'schema': SCHEMA_URL},
           'auth': {'type': 'bearer', 'bearer': [{'key': 'token', 'value': '{{token}}', 'type': 'string'}]},
           'item': items, 'variable': [{'key': k, 'value': v} for k, v in VARS.items()]}
    fn = re.sub(r'[^A-Za-z0-9]+', '_', scen).strip('_') + '.postman_collection.json'
    json.dump(col, open(os.path.join(OUT, fn), 'w'), indent=2)
    index.append((scen, fn, len(items)))
env = {'id': str(uuid.uuid5(uuid.NAMESPACE_URL, 'env-local')), 'name': 'CRM PLI Portal - Local',
       'values': [{'key': k, 'value': v, 'enabled': True} for k, v in VARS.items()],
       '_postman_variable_scope': 'environment'}
json.dump(env, open(os.path.join(OUT, 'CRM_PLI_Portal_Local.postman_environment.json'), 'w'), indent=2)
for i in index: print(i)
print(sum(i[2] for i in index), 'requests')
