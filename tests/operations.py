"""Destructive restart tests for a NEW, empty Compose project and synthetic data only.
Use two workers, two waiting slots, the supplied clips, and run the three
phases as described in docs/development.md. No external requests.
"""
import argparse
import json
from pathlib import Path
import sys
import time
sys.path.insert(0, str(Path(__file__).resolve().parent))
from selfhost import Reader, SAMPLE

PREFS = '/api/recognition/settings'


def until(get, test, wait=30):
    stop = time.monotonic()+wait
    while time.monotonic()<stop:
        x = get()
        if test(x):
            return x
        time.sleep(.2)
    raise TimeoutError('Expected job state did not arrive')


def start(r, clips, state):
    if state.exists() or r.json('/api/shelf')['lessons']:
        raise RuntimeError('Start with a new test project and a new state file.')
    cfg = r.json(PREFS)
    assert cfg['limits']['workers']==2 and cfg['limits']['queue']==2
    assert cfg['current']==cfg['default']
    assert len(cfg['ranges'])>=10 and not any(k in cfg for k in ('key','credentials','path'))
    replacement = dict(cfg['current'], fps=6)
    change = dict(revision=cfg['revision'],current=replacement)
    for key,x in [('model','../model'),('fps',0),('regions',30),('provider','exec')]:
        r.request(PREFS,dict(change,current=dict(replacement,**{key:x})),400)
    r.request(PREFS,change,403,Origin='https://other.invalid')
    saved = r.json(PREFS,change)
    assert saved['current']==replacement
    r.request(PREFS,change,409)
    lessons = [r.upload('subtitles','sub',f'page-{i:02d}.srt',SAMPLE.read_bytes()) for i in range(61)]
    page = r.json('/api/shelf?limit=30&offset=30&active='+lessons[0].split('/')[-1])
    assert page['total']==61 and len(page['items'])==30 and page['active']['title']=='page-00'
    assert r.json('/api/shelf?q=pAgE-0&limit=1')['total']==10
    assert r.json('/api/shelf?limit=30&offset=1000')['offset']==60
    for q in ('view=invalid','limit=0','limit=101','offset=-1','active=unknown'):
        r.request('/api/shelf?'+q,code=400)
    video = (clips/'moving.mp4').read_bytes()
    paths = [r.upload('combined','file',f'job-{i}.mp4',video) for i in range(4)]
    q = r.json('/api/shelf')['queue']
    assert q['running']==2 and q['waiting']==2, q
    assert r.json('/api/import/settings')['queue']==q
    rejected = r.upload('auto','file','full.mp4',video,409)
    assert '队列' in rejected['error']
    def stop(i):
        path = paths[i]
        job = r.json(path+'/status')
        assert job['state']=='working' and not {'rows','peaks'} & set(job)
        token = dict(jobId=job['jobId'])
        r.request(path+'/cancel',dict(jobId='stale'),409)
        r.request(path+'/cancel',token)
        until(lambda:r.json(path+'/status'),lambda x:x['state']=='cancelled')
        return token
    old = stop(3)
    stop(0)
    r.request(paths[3]+'/process',{},202)
    r.request(paths[3]+'/cancel',old,409)
    r.request(PREFS,dict(current=cfg['default'],revision=saved['revision']))
    generations = [r.json(path+'/status').get('jobId') for path in paths]
    assert generations[0] is None and all(generations[1:])
    state.write_text(json.dumps(dict(paths=paths,generations=generations,revision=saved['revision'])))
    print('PASS settings, stale operations, paging, concurrency, queue capacity, cancellation, retry')


def resume(r, state):
    saved = json.loads(state.read_text())
    paths = saved['paths']
    prefs = r.json(PREFS)
    assert prefs['current']==prefs['default']
    assert r.json(paths[0]+'/status')['state']=='cancelled'
    for path,token in zip(paths[1:],saved['generations'][1:]):
        initial = r.json(path+'/status')
        if initial['state']=='working':
            assert initial['jobId']==token and initial.get('attempt',0)<=1
    assert r.json('/api/shelf')['lessons']==65
    for path in paths[1:]:
        status = until(lambda:r.json(path+'/status'),lambda x:x['state']!='working',480)
        assert status['state']=='ready' and status['count']==8, status['message']
        assert len(status['regions'])==2
    before = r.json(paths[1])
    r.request(paths[1]+'/process',dict(mode='speech'),202)
    running = r.json(paths[1]+'/status')
    r.request(paths[1]+'/cancel',dict(jobId=running['jobId']))
    until(lambda:r.json(paths[1]+'/status'),lambda x:x['state']=='cancelled')
    after = r.json(paths[1])
    assert before['tracks']==after['tracks'] and before['rows']==after['rows']
    assert before['playable'] and after['playable']
    assert r.request(paths[1]+'/clip?i=0&track='+after['track'])[0]['Content-Type']=='audio/mpeg'
    assert r.json('/api/shelf')['queue']['running']==0
    print('PASS restart, generation IDs, cancelled rescan preserves every track and MP3')


def isolation(r, other):
    assert r.port!=other.port
    a = r.json('/api/shelf')
    b = other.json('/api/shelf')
    assert a['lessons']>=65 and b['lessons']<65
    lesson = a['items'][0]['id']
    other.request('/api/'+lesson+'/status',code=404)
    other.request('/api/shelf',code=403,Cookie=r.cookie)
    assert r.json(PREFS)['limits']!=other.json(PREFS)['limits']
    print('PASS disjoint libraries, settings and session cookies')


if __name__=='__main__':
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--port',required=True,type=int)
    cli.add_argument('--other',type=int)
    cli.add_argument('--fixtures',type=Path)
    cli.add_argument('--state',required=True,type=Path)
    cli.add_argument('phase',choices=('start','resume','isolation'))
    args=cli.parse_args()
    if not __debug__:
        cli.error('Use without -O')
    r=Reader(args.port)
    if args.phase=='start':
        start(r,args.fixtures,args.state)
    elif args.phase=='resume':
        resume(r,args.state)
    else:
        isolation(r,Reader(args.other))
