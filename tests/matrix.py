"""Run opt-in synthetic acceptance checks against a disposable Compose project.
Considers both text and timing, and keeps failed cases visible in the report.
"""
import argparse
import difflib
import json
from pathlib import Path
import sys
import time
import unicodedata

sys.path.insert(0, str(Path(__file__).resolve().parent))
from selfhost import Reader

CASES = ('studio','moving','paired','gap','radio','noise','silent','embedded','pause')


def canonical(text):
    return ''.join(c for c in unicodedata.normalize('NFKC',text) if c.isalnum())


def metrics(rows, truth):
    text = ''.join(canonical(r['text']) for r in rows)
    target = ''.join(canonical(r['text']) for r in truth)
    hits = []
    for ref in truth:
        heard = ''.join(canonical(r['text']) for r in rows
                        if r['start'] < ref['end'] and r['end'] > ref['start'])
        phrase = canonical(ref['text'])
        common = sum(m.size for m in difflib.SequenceMatcher(None,phrase,heard,autojunk=False).get_matching_blocks())
        hits.append(common >= .68*len(phrase))
    similarity = difflib.SequenceMatcher(None, target, text, autojunk=False).ratio()
    return sum(hits), round(similarity,3)


def evaluate(name, item, clips, details):
    truth = json.loads((clips/(name+'.json')).read_text())
    if name == 'paired':
        # Both distinct lines on each card must be read in order.
        truth = [dict(text=v,start=i*5+k*2.5,end=i*5+(k+1)*2.5)
                 for i,ref in enumerate(truth) for k,v in enumerate(
                     (ref['text'],truth[(i+1)%len(truth)]['text']))]
    rows = item.get('rows') or []
    hits, similarity = metrics(rows, truth)
    seen = len({tuple(r['box']) for r in rows if 'box' in r})
    regions = len(item.get('regions',[]))
    frames = sum(1 for r in rows if 'frame' in r)
    ok = all(0 <= r['start'] < r['end'] <= item['duration']+.01 and not r['checked'] for r in rows)
    if name == 'silent':
        ok &= not rows
    else:
        ok &= item['state']=='ready' and hits == len(truth)
    if name in ('moving','studio','gap'):
        ok &= len(rows)==len(truth) and frames==len(truth)
    if name == 'moving':
        ok &= regions >= 2 and seen >= 2
    if name == 'gap':
        ok &= hits == len(truth) and frames > 0
    if name == 'paired':
        ok &= len(rows) == len(truth) and similarity>.96
    if name == 'embedded':
        ok &= item['source']=='内嵌字幕' and similarity==1 and not frames
    if name in ('radio','noise','pause'):
        ok &= not frames and similarity > .7
    if name == 'pause':
        ok &= not any(r['start']<89.95 and r['end']>20.1 for r in rows)
        ok &= not any(r.get('recovered') for r in rows)
        ok &= '没有识别到字幕' in item.get('message','')
    print('PASS' if ok else 'CHECK',name,'timed',hits,'/',len(truth),'similarity',similarity,
          'rows',len(rows),'regions',regions,'frames',frames,'source',item['source'],flush=True)
    if (details or not ok) and name in CASES:
        print('  ',[(r['start'],r['end'],r['text'],r.get('score')) for r in rows],
              item.get('message',''),flush=True)
    return ok


def matrix(reader, clips, names, details=False):
    start = time.monotonic()
    pending = {}
    for name in names:
        mode = 'ocr' if name == 'paired' else 'auto'
        pending[name] = reader.upload(mode,'file',name+'.mp4',(clips/(name+'.mp4')).read_bytes())
    passed = set()
    while pending:
        if time.monotonic()-start > 900:
            raise TimeoutError(list(pending))
        for name, path in list(pending.items()):
            if reader.json(path+'/status')['state']=='working':
                continue
            del pending[name]
            if evaluate(name, reader.json(path), clips, details):
                passed.add(name)
        if pending:
            time.sleep(.45)
    print(len(passed),'/',len(names),'passed in',round(time.monotonic()-start,1),'seconds')
    return len(passed)==len(names)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--port',required=True,type=int)
    parser.add_argument('--fixtures',required=True,type=Path)
    parser.add_argument('--details',action='store_true')
    parser.add_argument('--cases',choices=CASES,nargs='+',default=CASES)
    args = parser.parse_args()
    if not __debug__:
        parser.error('Use without -O')
    if not matrix(Reader(args.port),args.fixtures,args.cases,args.details):
        sys.exit(1)
