"""Runs in a disposable directory on a media worker. No network calls."""
from bisect import bisect_left, bisect_right
from difflib import SequenceMatcher
import json
import math
from pathlib import Path
from queue import Queue
import re
import shutil
import subprocess
import threading
import time

import numpy as np

import captions
import inference

FORMATS = 'mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpeg,mpegts,ogg,flv'


def _ffmpeg_exe():
    exe = shutil.which('ffmpeg')
    if exe:
        return exe
    import imageio_ffmpeg
    return imageio_ffmpeg.get_ffmpeg_exe()


FF = [_ffmpeg_exe(), '-nostdin', '-hide_banner', '-loglevel', 'error', '-y',
      '-protocol_whitelist', 'file,pipe', '-format_whitelist', FORMATS]
JAPANESE = re.compile(r'[ぁ-ヿ一-鿿]')
KANA = re.compile(r'[ぁ-んァ-ヶ]')
_BAND_LUT = np.clip((231 - np.arange(256, dtype=np.int32)) * 2, 0, 255).astype(np.uint8)
_pil = None


def _get_pil():
    global _pil
    if _pil is None:
        from PIL import Image, ImageFilter
        _pil = (Image, ImageFilter)
    return _pil


def report(value):
    print(json.dumps(value), flush=True)


def save(name, obj):
    Path(name).write_text(json.dumps(obj, ensure_ascii=False, allow_nan=False), encoding='utf-8')


def ff(cfg):
    threads = str(cfg['threads'])
    return FF + ['-threads', threads, '-filter_threads', threads]


def _video_map(cfg):
    return f"0:{cfg['video_index']}" if 'video_index' in cfg else '0:v:0'


def _job_timeout(cfg, floor=300):
    return max(floor, int(cfg.get('timeoutMinutes', 240)) * 60)


def _run_cancellable(cmd, timeout, cancel=None):
    """Run an ffmpeg subprocess that terminates promptly on cancel or timeout."""
    proc = subprocess.Popen(cmd)
    deadline = time.monotonic() + timeout
    try:
        while proc.poll() is None:
            if cancel is not None and cancel.is_set():
                proc.kill()
                proc.wait()
                raise SystemExit(1)
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                proc.kill()
                proc.wait()
                raise subprocess.TimeoutExpired(cmd, timeout)
            try:
                proc.wait(timeout=min(0.25, remaining))
            except subprocess.TimeoutExpired:
                continue
        if proc.returncode:
            raise subprocess.CalledProcessError(proc.returncode, cmd)
    except BaseException:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        raise


def make_peaks(file):
    # A large lesson may have hundreds of millions of samples. Reduce bounded
    # blocks and only keep the waveform bins needed by the reader.
    count = file.stat().st_size // 2
    if not count:
        return []
    stride = max(40, math.ceil(count / 150000))
    chunks = []
    with file.open('rb') as src:
        while chunk := src.read(2048 * stride * 2):
            usable = len(chunk) - (len(chunk) % 2)
            if not usable:
                continue
            raw = np.frombuffer(chunk[:usable], dtype='<i2')
            rem = -len(raw) % stride
            if rem:
                raw = np.pad(raw, (0, rem))
            blocks = raw.reshape(-1, stride)
            chunks.append(np.maximum(blocks.max(1).astype(np.int32), -blocks.min(1).astype(np.int32)))
    if not chunks:
        return []
    peaks = np.concatenate(chunks).astype(np.float32)
    return np.clip(np.sqrt(peaks / max(1.0, float(np.percentile(peaks, 99)))) * 100, 1, 100).astype(int).tolist()


def prepare(cfg, threads=None, notify=True, cancel=None):
    timeout = _job_timeout(cfg)
    t = str(threads if threads is not None else cfg['threads'])
    base = FF + ['-threads', t, '-filter_threads', t]
    convert = bool(cfg.get('convert'))
    audio = bool(cfg['audio'])
    if not convert and not audio:
        return
    if convert and audio:
        if notify:
            report('正在准备视频和逐句音频')
        samples = Path('peaks.pcm')
        try:
            _run_cancellable(base + [
                '-i', 'video',
                '-map', _video_map(cfg), '-map', '0:a:0',
                '-vf', "scale='min(iw,1920)':-2:force_divisible_by=2", '-c:v', 'libx264',
                '-threads', t, '-preset', 'veryfast', '-crf', '19', '-pix_fmt', 'yuv420p',
                '-c:a', 'aac', '-movflags', '+faststart', 'play.mp4',
                '-map', '0:a:0', '-vn', '-ac', '1', '-ar', '24000', '-codec:a', 'libmp3lame',
                '-b:a', '96k', '-reservoir', '0', '-write_xing', '0', '-id3v2_version', '0',
                '-map_metadata', '-1', 'voice.mp3',
                '-map', '0:a:0', '-vn', '-ac', '1', '-ar', '2000', '-f', 's16le', str(samples),
            ], timeout=timeout, cancel=cancel)
            mp3_size = Path('voice.mp3').stat().st_size
            if mp3_size == 0 or mp3_size % 288:
                raise ValueError("Unexpected MP3 frame size")
            peaks = make_peaks(samples)
            cfg['_peaks'] = peaks
            save('peaks.json', peaks)
        finally:
            samples.unlink(missing_ok=True)
        return
    if convert:
        if notify:
            report('正在转换为浏览器可播放的 MP4')
        _run_cancellable(base + ['-i', 'video', '-map', _video_map(cfg), '-map', '0:a:0?',
                         '-vf', "scale='min(iw,1920)':-2:force_divisible_by=2", '-c:v', 'libx264',
                         '-threads', t, '-preset', 'veryfast', '-crf', '19', '-pix_fmt', 'yuv420p', '-c:a',
                         'aac', '-movflags', '+faststart', 'play.mp4'], timeout=timeout, cancel=cancel)
        return
    if notify:
        report('正在准备逐句音频')
    # 24 kHz MPEG-2 Layer III, 576 samples and 288 bytes/frame. Disable
    # the reservoir so a new clip can start at any frame without re-encoding.
    samples = Path('peaks.pcm')
    try:
        _run_cancellable(base + [
            '-i', 'video', '-vn', '-map', '0:a:0', '-ac', '1', '-ar', '24000', '-codec:a', 'libmp3lame',
            '-b:a', '96k', '-reservoir', '0', '-write_xing', '0', '-id3v2_version', '0',
            '-map_metadata', '-1', 'voice.mp3', '-vn', '-map', '0:a:0', '-ac', '1', '-ar', '2000',
            '-f', 's16le', str(samples)], timeout=timeout, cancel=cancel)
        mp3_size = Path('voice.mp3').stat().st_size
        if mp3_size == 0 or mp3_size % 288:
            raise ValueError("Unexpected MP3 frame size")
        peaks = make_peaks(samples)
        cfg['_peaks'] = peaks
        save('peaks.json', peaks)
    finally:
        samples.unlink(missing_ok=True)


def recurring_boxes(samples, settings):
    """Rank recurring baselines by independent frames and changing text.
    Merge adjacent lines only with evidence that they appear together.
    """
    needed = settings['minSamples']
    groups = []
    # Bound the detector work on slides with hundreds of lines of text.
    for sample in samples:
        _, _, _, top, _, bottom = sample
        cy, h = (top+bottom)/2, bottom-top
        nearest = min((g for g in groups if .55*g['h'] <= h <= 1.7*g['h']
                       and abs(g['y']-cy) < .46*max(g['h'], h)),
                      key=lambda g: abs(g['y']-cy), default=None)
        if nearest is None:
            nearest = dict(y=cy, h=h, samples=[])
            groups.append(nearest)
        nearest['samples'].append(sample)
        n = len(nearest['samples'])
        nearest['y'] += (cy-nearest['y'])/n
        nearest['h'] += (h-nearest['h'])/n
    candidates = []
    for g in groups:
        by_frame = {}
        for t, text, x, *_ in g['samples']:
            by_frame.setdefault(t, []).append((x, text))
        distinct = len({''.join(s for _, s in sorted(v)) for v in by_frame.values()})
        if min(len(by_frame), distinct) >= needed:
            g.update(rank=distinct+len(by_frame), times=set(by_frame))
            candidates.append(g)
    candidates.sort(key=lambda g: (g['rank'], g['y']), reverse=True)
    co_needed = max(2, needed - 1)
    max_block_height = .42

    def adjacent(a, b):
        gap = abs(b['y'] - a['y'])
        h_min, h_max = min(a['h'], b['h']), max(a['h'], b['h'])
        similar_height = h_min >= .6 * h_max
        if gap < .55 * h_min and similar_height:
            return True
        return (gap <= 1.65 * h_max and similar_height and
                len(a['times'] & b['times']) >= co_needed)

    def span(members):
        top = min(s[3] for m in members for s in m['samples'])
        bottom = max(s[5] for m in members for s in m['samples'])
        return top, bottom

    raw_blocks = []
    used = [False] * len(candidates)
    for idx, g in enumerate(candidates):
        if used[idx]:
            continue
        used[idx] = True
        members = [g]
        # Expand transitively so 3-5 line subtitle blocks stay in one region
        # instead of splitting into overlapping fragments.
        changed = True
        while changed:
            changed = False
            for j, other in enumerate(candidates):
                if used[j]:
                    continue
                if any(adjacent(m, other) for m in members):
                    top, bottom = span(members + [other])
                    if bottom - top <= max_block_height:
                        members.append(other)
                        used[j] = True
                        changed = True
        group = [s for m in members for s in m['samples']]
        h = sum(m['h'] for m in members) / len(members)
        pad = max(.012, .21 * h)
        top = max(0., min(s[3] for s in group) - pad)
        bottom = min(1., max(s[5] for s in group) + pad)
        if bottom - top < .041:
            continue
        left = min(.14, min(s[2] for s in group) - .07)
        right = max(.86, max(s[4] for s in group) + .07)
        times = set().union(*(m['times'] for m in members))
        raw_blocks.append([left, top, right, bottom, times])

    # Merge residual vertically overlapping blocks to a fixed point.
    merged = [list(b) for b in raw_blocks]
    merged_any = True
    while merged_any:
        merged_any = False
        next_merged = []
        for block in merged:
            l, t, r, b, times = block
            combined = False
            for existing in next_merged:
                el, et, er, eb, etimes = existing
                overlap = min(b, eb) - max(t, et)
                if (overlap > 0 and max(b, eb) - min(t, et) <= max_block_height and
                        len(times & etimes) >= co_needed):
                    existing[0] = min(el, l)
                    existing[1] = min(et, t)
                    existing[2] = max(er, r)
                    existing[3] = max(eb, b)
                    existing[4] = etimes | times
                    combined = True
                    merged_any = True
                    break
            if not combined:
                next_merged.append(block)
        merged = next_merged

    boxes = []
    for l, t, r, b, _ in merged[:settings['regions']]:
        boxes.append([round(float(max(0., min(1., v))), 5) for v in (l, t, r, b)])
    return boxes


def sample_times(duration, cues, settings):
    """Sample across scenes and speech with a fixed ceiling per lesson."""
    target = settings['minSamples'] * settings['regions']
    count = max(12, min(34, target*2, math.ceil(duration/6)+12))
    times = [(i+.5)*duration/count for i in range(count)]
    if cues:
        n = min(12, len(cues))
        for i in range(n):
            row = cues[int(i*len(cues)/n)]
            times.append((row['start']+row['end'])/2)
    # Credits and the introduction can have a different caption layout.
    edge = min(18, duration*.15)
    for f in (.06, .28, .65, 1.):
        times.extend([edge*f, duration-edge*f])
    seen = set()
    for t in sorted(times):
        key = round(t*3)
        if key not in seen and 0 <= t < duration:
            seen.add(key)
            yield t


def _rotate_image(img, rot):
    if rot == 90:
        return np.ascontiguousarray(np.rot90(img, -1))
    if rot == 180:
        return np.ascontiguousarray(np.rot90(img, 2))
    if rot == 270:
        return np.ascontiguousarray(np.rot90(img, 1))
    return img


def stream_rotation(stream):
    raw = stream.metadata.get('rotate')
    if raw:
        try:
            return round(float(raw)) % 360
        except ValueError:
            pass
    for side in getattr(stream, 'side_data', ()) or ():
        rot = getattr(side, 'rotation', None)
        if rot is not None:
            try:
                # DISPLAYMATRIX rotation sign is inverted relative to clockwise.
                return (-round(float(rot))) % 360
            except (TypeError, ValueError):
                pass
    return 0


def _resize_rgb(img, w, h):
    Image, _ = _get_pil()
    return np.asarray(Image.fromarray(img, mode='RGB').resize((w, h), Image.Resampling.BOX))


def _locate_ffmpeg_frame(cfg, t, w, h):
    try:
        raw = subprocess.check_output(ff(cfg) + ['-ss', str(t), '-i', 'video', '-map', _video_map(cfg), '-an',
            '-frames:v', '1', '-s', f'{w}x{h}', '-pix_fmt', 'rgb24', '-f', 'rawvideo', '-'],
            timeout=12)
    except subprocess.SubprocessError:
        return None
    if len(raw) != w * h * 3:
        return None
    return np.frombuffer(raw, np.uint8).reshape(h, w, 3)


def _locate_frames(cfg, times, w, h, stop=None):
    """Extract sampled frames through one PyAV handle, falling back to ffmpeg."""
    next_idx = 0
    try:
        import av
        with av.open('video', options={'protocol_whitelist': 'file,pipe',
                                       'format_whitelist': FORMATS}) as container:
            idx = cfg.get('video_index')
            stream = next((s for s in container.streams.video if s.index == idx), None) if idx is not None else None
            if stream is None:
                stream = next((s for s in container.streams.video if not (int(s.disposition) & 0x400)), None)
            if stream is None:
                return
            stream.thread_type = 'AUTO'
            rot = stream_rotation(stream)
            swapped = rot in (90, 270)
            dw, dh = (h, w) if swapped else (w, h)
            sw, sh = (108, 192) if swapped else (192, 108)
            start_tb = container.start_time or 0
            start_sec = start_tb / av.time_base
            frame_iter = None
            last_pts = None
            for i, t in enumerate(times):
                if stop is not None and stop.is_set():
                    return
                next_idx = i + 1
                try:
                    if frame_iter is None or last_pts is None or t < last_pts or t - last_pts > 2.5:
                        container.seek(max(0, start_tb + int(t * av.time_base)), backward=True)
                        frame_iter = container.decode(stream)
                    picked = None
                    steps = 0
                    for frame in frame_iter:
                        ft = frame.time
                        if ft is None:
                            continue
                        rel = ft - start_sec
                        last_pts = rel
                        picked = frame
                        steps += 1
                        if rel >= t - 0.05 or steps >= 240:
                            break
                    if picked is None:
                        continue
                    # Long GOP fallback so we never mislabel an early frame.
                    if steps >= 240 and last_pts is not None and last_pts < t - 0.5:
                        frame_iter = None
                        img = _locate_ffmpeg_frame(cfg, t, w, h)
                        if img is not None:
                            yield t, _resize_rgb(img, 192, 108), img
                        continue
                    small = _rotate_image(picked.to_ndarray(width=sw, height=sh, format='rgb24'), rot)
                    full = _rotate_image(picked.to_ndarray(width=dw, height=dh, format='rgb24'), rot)
                    yield t, small, full
                except av.AVError:
                    frame_iter = None
                    img = _locate_ffmpeg_frame(cfg, t, w, h)
                    if img is not None:
                        yield t, _resize_rgb(img, 192, 108), img
        return
    except Exception:
        pass
    for t in times[next_idx:]:
        if stop is not None and stop.is_set():
            return
        img = _locate_ffmpeg_frame(cfg, t, w, h)
        if img is not None:
            yield t, _resize_rgb(img, 192, 108), img


def locate(ocr, cfg, cues):
    duration = cfg['duration']
    if duration < 1:
        return []
    w, h = cfg['size']
    scale = min(1, 1280/w, 960/h)
    w, h = [max(2, int(v * scale) // 2 * 2) for v in (w, h)]
    samples, last = [], None
    times = list(sample_times(duration, cues, cfg['settings']))
    loc_stop = threading.Event()
    for t, small, image in _prefetch(_locate_frames(cfg, times, w, h, stop=loc_stop), maxsize=4, stop=loc_stop):
        if last is not None and np.count_nonzero(np.abs(last.astype(np.int16) - small) > 14) < 16:
            continue
        last = small
        try:
            items = ocr.locate(image)
        except inference.InferenceError:
            break
        for item in items:
            raw_text, score = item['text'], item['score']
            text = raw_text.strip()
            if score < .83 or not KANA.search(text) or len(text) < 3 or not item.get('box'):
                continue
            x, y, a, b = item['box']
            if .02 <= b-y <= .16 and a-x >= .07:
                samples.append((t, text, x, y, a, b))
    return recurring_boxes(samples, cfg['settings'])


def _downsample_half(gray):
    rows, cols = gray.shape
    h2, w2 = rows // 2, cols // 2
    if h2 >= 1 and w2 >= 1:
        g = gray[:h2 * 2, :w2 * 2].reshape(h2, 2, w2, 2)
        return ((g[:, 0, :, 0].astype(np.uint16) + g[:, 0, :, 1] +
                 g[:, 1, :, 0] + g[:, 1, :, 1] + 2) >> 2).astype(np.uint8)
    return gray


class CaptionRun:
    """One independent stability detector for each crop, sharing a decoder."""
    def __init__(self, cfg, box):
        self.box = box
        self.fps = cfg['settings']['fps']
        self.duration = cfg['duration']
        self.located = bool(cfg.get('regions'))
        self.bright = cfg['bright']
        self.reset(0)

    def reset(self, i):
        self.start = i
        self.last = self.frame = None
        self.best = 0
        self.stability = None

    def finish(self, end):
        start = self.start / self.fps
        end = min(self.duration, end)
        if self.frame is not None and end - start >= .14:
            return self.box, start, end, self.frame

    def push(self, i, gray):
        small = _downsample_half(gray)
        if self.located:
            Image, ImageFilter = _get_pil()
            blurred = np.asarray(Image.fromarray(small, mode='L').filter(ImageFilter.BoxBlur(5)))
            cur = np.abs(small.astype(np.int16) - blurred) > 46
        elif self.bright:
            cur = small > 178
        else:
            if small.shape[0] >= 3 and small.shape[1] >= 3:
                s = small.astype(np.int16)
                gx = np.abs(s[1:-1, 2:] - s[1:-1, :-2])
                gy = np.abs(s[2:, 1:-1] - s[:-2, 1:-1])
                cur = (gx + gy) > 90
            else:
                cur = np.zeros_like(small, dtype=bool)
        count = int(np.count_nonzero(cur))
        completed = None
        if self.last is not None:
            overlap = 0 if (self.last == 0 or count == 0) else int(np.count_nonzero(self.mask & cur))
            similarity = 2*overlap/max(1, self.last+count) if self.last or count else 1.
            # Letter strokes on the same background can overlap by over half
            # even after a complete text change. Estimate how similar successive
            # frames normally are in this run, with a floor for moving footage.
            floor = .48 if self.located else .67
            threshold = max(floor, (self.stability or 0)*.88)
            if similarity < threshold:
                if i-self.start >= max(1, round(self.fps*.36)):
                    completed = self.finish(i/self.fps)
                self.reset(i)
            else:
                self.stability = similarity if self.stability is None else .8*self.stability+.2*similarity
        if self.last is None:
            self.mask, self.last = cur, count
        if count >= max(16, cur.size*.00045) and (count > self.best*1.03 or i == self.start+2):
            self.frame, self.best = gray.copy(), count
        return completed


def screens(cfg):
    """Decode once. Crop and extract luma before scaling/stacking strips."""
    stop = cfg.get('_stop')
    boxes = cfg.get('regions') or [cfg['box']]
    fps = cfg['settings']['fps']
    width, height = cfg['size']
    scale = min(1, 1920/width, 1920/height)
    w, h = [max(2, int(x*scale)//2*2) for x in (width, height)]
    need_scale = (w != width or h != height)
    x = min(w - 2, max(0, int(min(b[0] for b in boxes) * w) // 2 * 2))
    right = min(w, max(x + 2, int(max(b[2] for b in boxes) * w) // 2 * 2))
    cols = min(w - x, max(2, right - x))
    sx = min(width - 2, max(0, int(min(b[0] for b in boxes) * width) // 2 * 2))
    sright = min(width, max(sx + 2, int(max(b[2] for b in boxes) * width) // 2 * 2))
    scols = min(width - sx, max(2, sright - sx))
    crops = []
    for box in boxes:
        top = min(h - 2, max(0, int(box[1] * h) // 2 * 2))
        bottom = min(h, max(top + 2, int(box[3] * h) // 2 * 2))
        rows = max(2, bottom - top)
        stop_y = min(height - 2, max(0, int(box[1] * height) // 2 * 2))
        sbottom = min(height, max(stop_y + 2, int(box[3] * height) // 2 * 2))
        srows = max(2, sbottom - stop_y)
        crops.append((top, rows, stop_y, srows, CaptionRun(cfg, box)))
    total = sum(rows for _, rows, _, _, _ in crops)
    n = len(crops)
    if n == 1:
        _, rows, stop_y, srows, _ = crops[0]
        if need_scale:
            vf = f'fps={fps},crop={scols}:{srows}:{sx}:{stop_y},format=gray,scale={cols}:{rows}'
        else:
            vf = f'fps={fps},crop={cols}:{rows}:{x}:{crops[0][0]},format=gray'
    else:
        vf = f'fps={fps},split={n}' + ''.join(f'[s{i}]' for i in range(n)) + ';'
        for i, (top, rows, stop_y, srows, _) in enumerate(crops):
            if need_scale:
                vf += f'[s{i}]crop={scols}:{srows}:{sx}:{stop_y},format=gray,scale={cols}:{rows}[c{i}];'
            else:
                vf += f'[s{i}]crop={cols}:{rows}:{x}:{top},format=gray[c{i}];'
        vf += ''.join(f'[c{i}]' for i in range(n)) + f'vstack=inputs={n}'
    cmd = ff(cfg) + ['-i', 'video', '-map', _video_map(cfg), '-an', '-vf', vf, '-threads', '1', '-f', 'rawvideo', '-']
    frame_bytes = total * cols
    p = subprocess.Popen(cmd, stdout=subprocess.PIPE, bufsize=max(1 << 20, frame_bytes * 4))
    buf = bytearray(frame_bytes)
    mv = memoryview(buf)
    frame = np.frombuffer(buf, np.uint8).reshape(total, cols)
    try:
        i = 0
        while True:
            if stop is not None and stop.is_set():
                return
            pos = 0
            while pos < frame_bytes:
                if stop is not None and stop.is_set():
                    return
                nread = p.stdout.readinto(mv[pos:])
                if not nread:
                    break
                pos += nread
            if pos < frame_bytes:
                break
            y = 0
            for _, rows, _, _, detector in crops:
                completed = detector.push(i, frame[y:y + rows])
                if completed is not None:
                    yield completed
                y += rows
            i += 1
            if i % (20 * fps) == 0 and (stop is None or not stop.is_set()):
                report(f'正在识别画面字幕 · {min(99, int(i / fps / cfg["duration"] * 100))}%')
        if stop is not None and stop.is_set():
            return
        if p.wait(timeout=_job_timeout(cfg)):
            raise RuntimeError('Video decoding failed')
        for _, _, _, _, detector in crops:
            if completed := detector.finish(cfg['duration']):
                yield completed
    finally:
        p.stdout.close()
        if p.poll() is None:
            p.kill()
            p.wait()


def bands(g):
    # Horizontal projection isolates bright, left-aligned lines even when
    # the entire caption block is too wide for an OCR text detector.
    mask = g > 180
    rows = mask.sum(axis=1)
    hits = np.flatnonzero(rows > max(2, rows.max() * .018))
    groups = np.split(hits, np.flatnonzero(np.diff(hits) > 5) + 1)
    for group in groups:
        if len(group) < 8:
            continue
        y0, y1 = group[0], group[-1] + 1
        h = int(y1-y0)
        if h > max(120, g.shape[0]*.75):
            continue
        cols = np.flatnonzero(mask[y0:y1].sum(0) > 1)
        if len(cols) < 5:
            continue
        pad = max(2, int(h * .135))
        line = g[max(0, y0-pad):y1+pad, max(0, cols[0]-pad):cols[-1]+1+pad]
        yield _BAND_LUT[line]


def read_screen(ocr, gray, bright, located=False):
    if bright:
        results = [ocr.read(b, line=True) for b in bands(gray)]
    else:
        # Very wide images otherwise bypass detection. 1-channel grayscale PNG
        # decodes bit-for-bit identically to GRAY2BGR under IMREAD_COLOR.
        margin = max(5, gray.shape[1] // 8 - gray.shape[0] // 2)
        img = np.pad(gray, ((margin, margin), (0, 0)),
                     mode='constant' if located else 'edge')
        results = [ocr.read(img)]
    lines, scores = [], []
    for result in results:
        for item in result:
            text, score = item["text"], item["score"]
            if score >= (.78 if located else .62) and JAPANESE.search(text):
                lines.append(text.strip())
                scores.append(float(score))
    return lines, scores


def select_groups(groups, cues, settings):
    """Arbitrate simultaneous overlays, preferring words heard at this time.
    A static title must never displace a sequence of changing subtitles.
    """
    starts = [r['start'] for r in cues]
    norm_cues = [captions.normalize(r['text'])[:200] for r in cues]
    tolerance = settings['tolerance']

    def best_ratio(text, cue_texts):
        best = 0.
        lt = len(text)
        if not lt:
            return 0.
        for s in cue_texts:
            if text == s:
                return 1.0
            ls = len(s)
            if not ls or 2.0 * min(lt, ls) / (lt + ls) <= best:
                continue
            sm = SequenceMatcher(None, text, s, autojunk=False)
            if sm.quick_ratio() > best:
                best = max(best, sm.ratio())
        return best

    ranked = []
    for g in groups:
        lines = g['lines']
        norm_lines = [captions.normalize(line)[:200] for line in lines]
        full_text = ''.join(norm_lines)[:300]
        left = max(0, bisect_right(starts, g['start'] - tolerance) - 1)
        right = bisect_left(starts, g['end'] + tolerance, left)
        overlapping = [norm_cues[idx] for idx in range(left, min(left + 24, right))
                       if cues[idx]['end'] > g['start'] - tolerance]
        score = 0.
        if overlapping:
            if len(overlapping) == 1 and len(norm_lines) == 1:
                score = best_ratio(full_text[:200], overlapping)
            else:
                span_text = ''.join(overlapping)[:300]
                if full_text == span_text:
                    score = 1.0
                elif full_text and span_text:
                    sm = SequenceMatcher(None, full_text, span_text, autojunk=False)
                    if sm.real_quick_ratio() > score and sm.quick_ratio() > score:
                        score = max(score, sm.ratio())
                # Weight single-cue matches by how much of the overlapping speech
                # the screen block actually covers so a 1-line fragment cannot beat
                # a complete multi-line page over the same interval.
                coverage = min(1.0, len(full_text) / max(1, len(span_text)))
                single_score = best_ratio(full_text[:200], overlapping) * coverage
                score = max(score, single_score)
                if len(norm_lines) > 1:
                    line_avg = sum(best_ratio(line, overlapping) for line in norm_lines if line) / len(norm_lines)
                    score = max(score, line_avg * coverage)
        # Multi-line pages legitimately stay visible longer than a 1-line title.
        max_dur = max(12.0, 6.0 * len(lines))
        quality = min(g['scores']) + score - .1 * max(0., g['end'] - g['start'] - max_dur)
        ranked.append((g, quality, score))
    result = []
    # Sort longer spans before shorter popups on identical start timestamps.
    for g, quality, spoken_score in sorted(ranked, key=lambda item: (item[0]['start'], -(item[0]['end'] - item[0]['start']))):
        if result and g['start'] < result[-1][0]['end']:
            prev_g, prev_q, prev_spoken = result[-1]
            prev_dur = prev_g['end'] - prev_g['start']
            cur_dur = g['end'] - g['start']
            # Symmetric transient-popup guard: never let a brief overlay displace
            # a long spoken subtitle page, regardless of arrival order.
            if cur_dur < 1.5 and prev_dur >= 4 * cur_dur and prev_spoken >= .5:
                continue
            if prev_dur < 1.5 and cur_dur >= 4 * prev_dur and spoken_score >= .5:
                result.pop()
                result.append((g, quality, spoken_score))
                continue
            if quality <= prev_q:
                continue
            result.pop()
        result.append((g, quality, spoken_score))
    return [g for g, _, _ in result]


def text_gate(ocr):
    """Cheap presence check for wide strips far from detected speech.

    The regular detector enlarges a short side to 736px. On a subtitle strip
    that can mean several thousand pixels of background per row. Check a
    smaller view first, then send positives through the unmodified reader.
    """
    def present(gray):
        margin = max(5, gray.shape[1]//16-gray.shape[0]//2)
        img = np.pad(gray, ((margin, margin), (0, 0)), mode='constant')
        return ocr.present(img)
    return present


def _prefetch(iterable, maxsize=16, stop=None):
    """Overlap video decoding with OCR calls via a bounded producer queue."""
    q = Queue(maxsize=maxsize)
    stop = stop if stop is not None else threading.Event()
    sentinel = object()

    def producer():
        try:
            for item in iterable:
                while not stop.is_set():
                    try:
                        q.put((True, item), timeout=0.1)
                        break
                    except Exception:
                        continue
                if stop.is_set():
                    break
        except BaseException as exc:
            while not stop.is_set():
                try:
                    q.put((False, exc), timeout=0.1)
                    break
                except Exception:
                    continue
        finally:
            try:
                q.put((True, sentinel), timeout=1.0)
            except Exception:
                pass

    t = threading.Thread(target=producer, daemon=True)
    t.start()
    try:
        while True:
            ok, payload = q.get()
            if not ok:
                raise payload
            if payload is sentinel:
                return
            yield payload
    finally:
        stop.set()
        while not q.empty():
            try:
                q.get_nowait()
            except Exception:
                break
        t.join(timeout=5.0)


def recognize(cfg, cues=(), auto=False):
    # Level-1 zlib compresses solid-black padding ~10x while staying <1 ms.
    ocr = inference.OCR(compress=1)
    if auto:
        boxes = cfg.get('cached')
        if boxes:
            report('正在使用这段视频已定位的字幕区域')
        else:
            report('正在定位反复出现的日语字幕')
            boxes = locate(ocr, cfg, cues)
        if boxes:
            cfg['regions'] = boxes
            cfg['region'] = cfg['box'] = boxes[0]
    located = bool(cfg.get('regions'))
    groups, previous = [], {}
    gate = None
    fast = cfg['settings']['screenGaps'] and not cfg.get('externalOCR')
    starts = [r['start'] for r in cues]
    tolerance = cfg['settings']['tolerance']
    stop = threading.Event()
    cfg['_stop'] = stop
    try:
        for box, start, end, g in _prefetch(screens(cfg), stop=stop):
            # Read speech gaps only in regions with independent evidence of
            # recurring, changing text. Never manufacture words from silence.
            if cues:
                n = bisect_left(starts, end+tolerance)
                if not n or cues[n-1]['end'] < start-tolerance:
                    if not located or end-start < .5:
                        continue
                    # Keep small text and every frame adjacent to speech on the
                    # full-resolution path. The optional gate fails open.
                    if fast and g.shape[0] >= max(48, .045*g.shape[1]):
                        try:
                            if gate is None:
                                gate = text_gate(ocr)
                            if not gate(g):
                                continue
                        except Exception:
                            fast = False
            try:
                lines, scores = read_screen(ocr, g, cfg['bright'] and not located, located)
            except inference.InferenceError:
                if not groups:
                    raise
                cfg['partialOCR'] = True
                break
            if not lines:
                continue
            if located and len(lines) > 1 and box[3]-box[1] < .115:
                lines, scores = [''.join(lines)[:4000]], [min(scores)]
            prev = previous.get(tuple(box))
            mid = min(cfg['duration'], max(0.0, (start + end) / 2))
            if prev and start-prev['end'] < .42:
                prev_s = ''.join(prev['lines'])
                cur_s = ''.join(lines)
                similar = prev_s == cur_s
                if not similar and prev_s and cur_s and 2.0 * min(len(prev_s), len(cur_s)) / (len(prev_s) + len(cur_s)) > .92:
                    sm = SequenceMatcher(None, prev_s, cur_s, autojunk=False)
                    similar = sm.quick_ratio() > .92 and sm.ratio() > .92
                if similar:
                    prev['end'] = min(cfg['duration'], end)
                    if min(scores) > min(prev['scores']):
                        prev.update(lines=lines, scores=scores, frame=mid)
                    continue
            group = dict(start=start, end=min(cfg['duration'], end), lines=lines, scores=scores, frame=mid)
            if located:
                group['box'] = box
            previous[tuple(box)] = group
            groups.append(group)
            if len(groups) > 50000:
                raise ValueError('Too many screen cues')
    finally:
        stop.set()
        cfg.pop('_stop', None)
    if len(cfg.get('regions', ())) > 1:
        groups = select_groups(groups, cues, cfg['settings'])
    save('screens.json', groups)
    return groups
