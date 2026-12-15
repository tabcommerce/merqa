#!/usr/bin/env python3
"""Exercise a running Admin API against a disposable store instance.
CUSTOM_DATA_TEST_EMAIL/PASSWORD authenticate a test account. Pass the instance URL with --api.
Creates prefixed definitions/entries, including retained tombstones; never use production.
"""
import argparse
import json
import os
import http.cookiejar
import urllib.request
import urllib.error
import uuid

p = argparse.ArgumentParser(description=__doc__)
p.add_argument('--api', default='http://localhost:8080')
a = p.parse_args()
client = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
checks = 0
samples = []
def call(method, path, body=None, status=200):
    global checks
    headers = {'Content-Type': 'application/json'}
    req = urllib.request.Request(a.api + '/api/v1' + path, data=None if body is None else json.dumps(body).encode(), headers=headers, method=method)
    try: response = client.open(req)
    except urllib.error.HTTPError as error: response = error
    raw = response.read()
    try: result = json.loads(raw)
    except json.JSONDecodeError: result = {"message": raw.decode()}
    assert response.status == status, (method, path, response.status, result)
    if path.startswith(('/custom-data', '/metaobject', '/metafield')) and status == 200:
        assert response.headers['Cache-Control'] == 'no-store'
        samples.append({'method': method.lower(), 'path': '/api/v1' + path, 'response': result})
    checks += 1
    return result.get('data', result)

call('GET', '/custom-data/types', status=401)
call('POST', '/account/sign-in', {'email':os.environ['CUSTOM_DATA_TEST_EMAIL'], 'password':os.environ['CUSTOM_DATA_TEST_PASSWORD']})
call('GET', '/product-field-definitions', status=404)
types = call('GET', '/custom-data/types')
schema = types['schema_revision']
def write(method,path,body,status=200):
    global schema
    command={'idempotency_key': str(uuid.uuid4()), 'expected_schema_revision':schema, **body}
    result=call(method,path,command,status)
    if status==200: schema=result['schema_revision']
    return result,command
prefix='qa_'+uuid.uuid4().hex[:10]
definition,_=write('POST','/metaobject-definitions',{'name':'QA Definition','type':prefix})
id=definition['id']
for key,type_,extra in [('title','single_line_text_field',{}),('payload','json',{}),('number','number_decimal',{}),('related','metaobject_reference',{'target_definition_ids':[id]}),('enabled','boolean',{})]:
    write('POST','/metafield-definitions',{'owner_type':'metaobject','owner_definition_id':id,'key':key,'name':key,'value_type':type_,**extra})
fields=call('GET','/metafield-definitions?owner_type=metaobject&owner_definition_id='+id)['nodes']
write('PATCH','/metaobject-definitions/'+id,{'expected_revision':definition['revision'],'display_name_field_id':fields[0]['id']})
entry,command=write('POST','/metaobjects',{'definition_id':id,'handle':prefix,'operations':[
    {'op':'set','key':'title','value':'Ingredient'},
    {'op':'set','key':'payload','value':{'empty':{},'list':[],'null':None,'big':9007199254740993}},
    {'op':'set','key':'number','value':'99999999999999999999.123456789012'},
    {'op':'set','key':'enabled','value':False},
]})
assert call('POST','/metaobjects',command)==entry
assert entry['values']['payload']['big']==9007199254740993
assert entry['values']['payload']['empty']=={}
assert entry['values']['number']=='99999999999999999999.123456789012'
assert entry['display_name']=='Ingredient'
entry,_=write('PATCH','/metaobjects/'+entry['id'],{'expected_revision':entry['revision'],'status':'active','operations':[{'op':'set','key':'related','value':{'kind':'metaobject','id':entry['id']}}]})
read=call('GET','/metaobjects/'+entry['id']);assert read==entry
refs=call('GET','/custom-data/references?target_kind=metaobject&target_id='+entry['id']);assert len(refs['nodes'])==1
call('GET','/metaobjects?definition_id='+id+'&query=Ingr')
error,_=write('PATCH','/metaobjects/'+entry['id'],{'expected_revision':'0','operations':[]},409)
assert error['error']['code'].startswith('merqa_custom_data_')
# Native document first write, false/null/empty object fidelity, explicit unset and idempotency.
field,_=write('POST','/metafield-definitions',{'owner_type':'shop','namespace':prefix,'key':'content','name':'Shop content','value_type':'json'})
shop=call('GET','/metafields/shop/0')
shop,command=write('PATCH','/metafields/shop/0',{'expected_revision':shop['revision'],'operations':[{'op':'set','namespace':prefix,'key':'content','value':None}]})
assert shop['values'][prefix]['content'] is None
assert call('PATCH','/metafields/shop/0',command)==shop
write('DELETE','/metafield-definitions/'+field['id'],{'expected_revision':field['revision']},409)
shop,_=write('PATCH','/metafields/shop/0',{'expected_revision':shop['revision'],'operations':[{'op':'unset','namespace':prefix,'key':'content'}]})
assert prefix not in shop['values'] or 'content' not in shop['values'][prefix]
write('DELETE','/metafield-definitions/'+field['id'],{'expected_revision':field['revision']})
# Self references permit deletion, while foreign incoming references protect entries.
source,_=write('POST','/metaobjects',{'definition_id':id,'handle':prefix+'_source','operations':[{'op':'set','key':'related','value':{'kind':'metaobject','id':entry['id']}}]})
write('DELETE','/metaobjects/'+entry['id'],{'expected_revision':entry['revision']},409)
write('DELETE','/metaobjects/'+source['id'],{'expected_revision':source['revision']})
write('DELETE','/metaobjects/'+entry['id'],{'expected_revision':entry['revision']})
call('GET','/metaobjects/'+entry['id'],status=404)
if os.getenv('CUSTOM_DATA_ADMIN_SAMPLES'):
    with open(os.environ['CUSTOM_DATA_ADMIN_SAMPLES'],'w') as f:json.dump(samples,f)
print(f'Admin → signed Bridge: {checks} HTTP checks passed; JSON, revisions, nested references, deletion protection, idempotency and old-route removal.')
