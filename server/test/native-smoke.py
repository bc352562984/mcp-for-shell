"""Native ARM smoke client. Run against a fresh loopback instance and disposable sshd."""
import concurrent.futures
import http.cookiejar
import json
import os
import secrets
import time
import urllib.error
import urllib.request

base = os.environ['BASE']
panel = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
def request(method, route, data=None, headers=None, client=panel):
    body = json.dumps(data).encode() if data is not None else None
    req = urllib.request.Request(base + route, data=body, method=method,
                                 headers=dict({'Content-Type': 'application/json'}, **(headers or {})))
    with client.open(req, timeout=35) as response:
        raw = response.read()
        if response.headers.get_content_type() == 'text/event-stream':
            events = [json.loads(line[5:].strip()) for line in raw.splitlines()
                      if line.startswith(b'data:') and line[5:].strip()]
            return next(event for event in reversed(events) if 'result' in event or 'error' in event), response.headers
        return (json.loads(raw) if raw else None), response.headers

def api(method, route, data=None):
    return request(method, '/api/' + route, data)[0]

def check(label, value):
    if not value:
        raise AssertionError(label)
    print('PASS ' + label, flush=True)

def rpc(method, params):
    data = {'jsonrpc':'2.0','id':secrets.randbelow(1<<30),'method':method,'params':params}
    response, h = request('POST', '/mcp', data, headers)
    if 'error' in response:
        raise ValueError(response['error'])
    return response['result'], h

def call(name, ok=True, **args):
    result, _ = rpc('tools/call', {'name':name, 'arguments':args})
    text = result['content'][0]['text']
    if bool(result.get('isError')) == ok:
        raise AssertionError(name + ': ' + text[:600])
    return text

api('POST','auth/login',{'username':'admin','password':os.environ['ADMIN_PASSWORD']})
with urllib.request.urlopen(base+'/servers') as page:
    check('Vue panel', b'id="app"' in page.read())
issued=api('POST','tokens',{'name':'native-smoke','toolScope':None})
headers={'Authorization':'Bearer '+issued['token'],'Accept':'application/json, text/event-stream'}
init,h=rpc('initialize',{'protocolVersion':'2025-11-25','clientInfo':{'name':'native-smoke','version':'1'},'capabilities':{}})
headers.update({'Mcp-Session-Id':h['Mcp-Session-Id'],'MCP-Protocol-Version':init['protocolVersion']})
request('POST','/mcp',{'jsonrpc':'2.0','method':'notifications/initialized'},headers)
check('stateful MCP initialization and tool discovery',len(rpc('tools/list',{})[0]['tools'])==15)
common={'host':'127.0.0.1','port':int(os.environ['SSH_PORT']),'username':os.environ['SSH_USER'],
        'authType':'password','secret':os.environ['SSH_PASS'],'tags':['native-smoke']}
for name in ('arm-a','arm-b'):
    srv=api('POST','servers',dict(common,name=name))
    route='servers/'+str(srv['id'])
    probe=api('POST',route+'/test')
    check(name+' untrusted fingerprint',not probe['ok'] and probe['fingerprint'].startswith('SHA256:'))
    api('POST',route+'/trust',{'fingerprint':probe['fingerprint']})
    verified=api('POST',route+'/test')
    if not verified['ok']:
        raise AssertionError(verified.get('error'))
    check(name+' pinned SSH password authentication',verified['matches'])
target={'server':'arm-a'}
if 'FIXTURE_KEY' in os.environ:
    with open(os.environ['FIXTURE_KEY'],encoding='utf-8') as key_file:
        key_server=api('POST','servers',dict(common,name='arm-key',authType='key',secret=key_file.read(),passphrase=os.environ['FIXTURE_KEY_PASSPHRASE'],tags=[]))
    key_route='servers/'+str(key_server['id'])
    key_fp=api('POST',key_route+'/test')['fingerprint']
    api('POST',key_route+'/trust',{'fingerprint':key_fp})
    check('encrypted SSH private key authentication',api('POST',key_route+'/test')['ok'])
check('registered names and tags',len(json.loads(call('list_servers', tag='native-smoke')))==2)
check('remote architecture',os.environ.get('EXPECTED_ARCH','aarch64') in call('exec_command',command='uname -m',**target))
check('exit code and separated stderr','exit_code: 3' in call('exec_command',ok=False,command='echo err >&2; exit 3',**target))
directory=os.environ['FIXTURE_HOME']+'/mcp-'+secrets.token_hex(6)
call('make_dir',path=directory,**target)
p=directory+'/a'
call('write_file',path=p,content='alpha\nbeta\n',mode='create',**target)
check('paged SFTP read',call('read_file',path=p,offset=2,limit=1,**target).endswith('beta'))
call('edit_file',path=p,old_text='beta',new_text='gamma',backup=True,**target)
check('edit and backup',call('read_file',path=p,**target).endswith('gamma\n') and 'beta' in call('read_file',path=p+'.bak',**target))
check('SFTP metadata',json.loads(call('stat_path',path=p,**target))['size']==12)
call('move_path',**dict(target,**{'from':p,'to':p+'.new'}))
check('SFTP listing and rename','a.new' in call('list_dir',path=directory,**target))
check('blocked path','禁止' in call('read_file',ok=False,path='/etc/shadow',**target))
with concurrent.futures.ThreadPoolExecutor() as executor:
    future=executor.submit(call,'exec_command',command='sudo id -u',**target)
    for _ in range(90):
        pending=api('GET','sudo')
        if pending or future.done(): break
        time.sleep(.1)
    if not pending and future.done(): future.result()
    check('single-host sudo panel prompt',len(pending)==1)
    api('POST','sudo/'+pending[0]['id'],{'password':os.environ['SSH_PASS']})
    check('single-host sudo executes after password','--- stdout ---\n0' in future.result())
servers=api('GET','servers')
first=next(s for s in servers if s['name']=='arm-a')
api('PUT','servers/'+str(first['id']),dict(first,sudoPassword=os.environ['SSH_PASS']))
call('write_file',path=directory+'/sudo-file',content='fixture',use_sudo=True,**target)
check('privileged SFTP',call('read_file',path=directory+'/sudo-file',use_sudo=True,**target).endswith('fixture'))
call('remove_path',path=directory+'/sudo-file',use_sudo=True,**target)
check('two registered targets, foreground batch','成功 2/2' in call('exec_batch',tag='native-smoke',command='uname -m'))
check('batch kernel no-new-privileges','NoNewPrivs:\t1' in call('exec_batch',tag='native-smoke',command='cat /proc/self/status'))
check('batch sudo blocked even with stored password','禁止' in call('exec_batch',ok=False,tag='native-smoke',command='sudo id -u'))
refused=json.loads(call('exec_batch',tag='native-smoke',background=True,command='sudo id -u'))['tasks']
check('background batch sudo blocked',all('error' in t for t in refused) and not api('GET','sudo'))
jobs=json.loads(call('exec_batch',tag='native-smoke',background=True,command='echo task-output'))['tasks']
for job in jobs:
    for _ in range(50):
        result=call('get_task_output',task_id=job['task_id'],wait_ms=300)
        if 'state: ok' in result:break
        time.sleep(.1)
    check('background batch output '+job['server'],'state: ok' in result and 'task-output' in result)
job=json.loads(call('start_task',command='sleep 20',**target))['task_id']
time.sleep(.3)
call('kill_task',task_id=job)
for _ in range(50):
    result=call('get_task_output',task_id=job,wait_ms=200)
    if 'state: killed' in result:break
    time.sleep(.1)
check('task cancellation','state: killed' in result)
call('remove_path',path=directory,recursive=True,**target)
audit=api('GET','audit?pageSize=100')
check('audit records and secret exclusion',audit['total']>=20 and os.environ['SSH_PASS'] not in json.dumps(audit))
check('statistics',api('GET','stats?days=1')['totals']['total']>=20)
api('DELETE','tokens/'+str(issued['record']['id']))
try: rpc('tools/list',{})
except urllib.error.HTTPError as err: check('revoked token',err.code==401)
else: raise AssertionError('revoked token accepted')
