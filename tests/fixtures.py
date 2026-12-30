"""Generate original, deterministic Japanese test clips in a scratch directory.
Requires FFmpeg, Open JTalk with NAIST dictionary and Nitech voice, Noto CJK,
Pillow and NumPy. No model, recording, font or rendered media ships in the ZIP.
"""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

import numpy as np
from PIL import Image, ImageDraw, ImageFont

TEXT = [
    '今日はいい天気ですね。',
    '駅まで歩いて行きましょう。',
    '電車は何時に出ますか。',
    '次の駅で降ります。',
    'お昼に何を食べますか。',
    '私は魚が大好きです。',
    'このお店はとても人気があります。',
    '明日また会いましょう。',
]
VOICE = '/usr/share/hts-voice/nitech-jp-atr503-m001/nitech_jp_atr503_m001.htsvoice'
FONT = '/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc'
SR, W, H, FPS = 16000, 960, 540, 10
FF = ['ffmpeg', '-nostdin', '-v', 'error', '-y']
SECONDS = 5


def voice(path, text, speed):
    subprocess.run(['open_jtalk','-x','/var/lib/mecab/dic/open-jtalk/naist-jdic',
                    '-m', VOICE,'-r',str(speed),'-ow',str(path)],
                   input=text.encode(),check=True)
    raw = subprocess.check_output(FF+['-i',str(path),'-ar',str(SR),'-f','s16le','-'])
    v = np.frombuffer(raw,'<i2').astype(np.float32)
    indices = np.flatnonzero(abs(v)>250)
    v = v[indices[0]:indices[-1]+1]
    assert len(v) < (SECONDS-.8)*SR, 'Test utterance too long'
    return v*(21000/max(abs(v)))


def card(name, n):
    image = Image.new('RGB', (W,H), (19,41,59))
    draw = ImageDraw.Draw(image)
    if name in ('moving','paired','gap','silent'):
        draw.text((18,454 if name=='silent' else 208),'日本語の時間',font=ImageFont.truetype(FONT,27),fill='#dddddd')
    if name in ('radio','noise','silent','embedded','pause'):
        return image.tobytes()
    text = TEXT[n] if name != 'sky' else '今日は良い天気です。'
    ys = [70 if name == 'moving' and n%2 else 454]
    lines = [text]
    if name == 'paired':
        ys = [390,454]
        lines = [text, TEXT[(n+1)%len(TEXT)]]
    for y,line in zip(ys,lines):
        draw.text((W//2,y),line,font=ImageFont.truetype(FONT,42),anchor='mm',
                  fill='white',stroke_width=2,stroke_fill='black')
    return image.tobytes()


def render(name, voices, tmp, dest):
    count = 1 if name == 'sky' else len(TEXT)
    pause = 70 if name == 'pause' else 0
    audio = np.zeros((SECONDS*count+pause)*SR, dtype=np.float32)
    truth = []
    for i,v in enumerate(voices[:count]):
        start = i*SECONDS+.5+(pause if i>=count//2 else 0)
        end = start+len(v)/SR
        a = int(start*SR)
        if name not in ('sky','silent','paired') and not (name=='gap' and i in (3,4)):
            audio[a:a+len(v)] = v
        truth.append(dict(text=TEXT[i],start=start,end=end))
    if name == 'noise':
        audio *= .045
        audio += np.random.default_rng(334).normal(0,14,len(audio))
    audio.astype('<i2').tofile(tmp/'voice.raw')
    output = dest/(name + ('.mkv' if name=='sky' else '.mp4'))
    cmd = FF+['-f','rawvideo','-pix_fmt','rgb24','-s',f'{W}x{H}','-r',str(FPS),'-i','-',
              '-f','s16le','-ar',str(SR),'-ac','1','-i',str(tmp/'voice.raw')]
    if name == 'embedded':
        srt = ''.join(f"{i+1}\n00:00:{i*SECONDS:02d},000 --> 00:00:{(i+1)*SECONDS:02d},000\n{line}\n\n"
                      for i,line in enumerate(TEXT))
        (tmp/'text.srt').write_text(srt,encoding='utf8')
        cmd += ['-i',str(tmp/'text.srt'),'-c:s','mov_text','-metadata:s:s:0','language=jpn']
    cmd += ['-c:v','libx264','-threads','4','-pix_fmt','yuv420p','-preset','ultrafast',
            '-crf','17','-c:a','aac','-b:a','64k',str(output)]
    with subprocess.Popen(cmd,stdin=subprocess.PIPE) as p:
        for n in range(count):
            frame = card(name,n)
            for _ in range(FPS*(SECONDS+(pause if n==count//2 else 0))):
                p.stdin.write(frame)
        p.stdin.close()
        if p.wait():
            raise RuntimeError(name)
    (dest/f'{name}.json').write_text(json.dumps(truth))
    print(name,output.stat().st_size,flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('out',type=Path)
    dest = parser.parse_args().out
    dest.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory() as temp:
        tmp = Path(temp)
        voices = [voice(tmp/'spoken.wav',s,1.05 if i%2 else .95) for i,s in enumerate(TEXT)]
        for name in ('sky','studio','moving','paired','gap','radio','noise','silent','embedded','pause'):
            render(name,voices,tmp,dest)


if __name__ == '__main__':
    main()
