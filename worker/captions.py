"""Keep the screen wording separate from the timing reference."""
from difflib import SequenceMatcher
from bisect import bisect_left
from html import unescape
import json
import math
import re
import unicodedata


def cue(start, end, text, **extra):
    return {'start': round(float(start), 3), 'end': round(float(end), 3),
            'text': text.strip()[:4000], 'checked': False, 'star': False, **extra}


def normalize(text):
    return ''.join(c for c in unicodedata.normalize('NFKC', text).lower() if c.isalnum())


def seconds(t):
    parts = t.strip().replace(',', '.').split(':')
    return sum(float(n) * 60**i for i, n in enumerate(reversed(parts)))


def timed_text(raw, duration):
    """SRT, WebVTT (including YouTube roll-up) and extracted subtitles."""
    text = raw.replace('\r', '').lstrip('\ufeff')
    times = r'((?:\d+:)?\d+:\d+[.,]\d+)'
    if len(text) > 8 * 1024 * 1024:
        raise ValueError('Too many subtitles')
    matches = list(re.finditer('^' + times + r'\s*-->\s*' + times + r'[^\n]*\n', text, re.M))
    if len(matches) > 50000:
        raise ValueError('Too many subtitles')
    rows, previous = [], []
    for idx, m in enumerate(matches):
        a, b = max(0.0, seconds(m[1])), min(duration, seconds(m[2]))
        if round(a, 3) >= round(b, 3):
            continue
        limit = matches[idx + 1].start() if idx + 1 < len(matches) else len(text)
        chunk = text[m.end():limit]
        blank = re.search(r'\n[ \t]*\n', chunk)
        if blank:
            chunk = chunk[:blank.start()]
        elif idx + 1 < len(matches):
            trimmed = chunk.rstrip(' \t\n')
            if '\n' in trimmed and trimmed.rsplit('\n', 1)[1].strip().isdigit():
                chunk = trimmed.rsplit('\n', 1)[0]
        lines = [unescape(re.sub(r'<[^>]+>|\{\\[^}]*\}', '', x)).strip()
                 for x in chunk.splitlines()]
        lines = [x for x in lines if x]
        fresh = lines
        if rows and rows[-1]['start'] <= a <= rows[-1]['end'] + .04:
            for overlap in range(min(len(previous), len(lines)), 0, -1):
                if previous[-overlap:] == lines[:overlap]:
                    fresh = lines[overlap:]
                    if not fresh:
                        rows[-1]['end'] = round(max(rows[-1]['end'], b), 3)
                    break
        previous = lines
        if fresh:
            joined = '\n'.join(fresh)[:4000]
            rows.append(cue(a, b, joined))
    return rows


def _finite_number(val, default):
    if val is None or isinstance(val, bool) or not isinstance(val, (int, float)):
        return default
    out = float(val)
    return out if math.isfinite(out) else default


def events(path, duration):
    raw = json.loads(path.read_text(encoding='utf-8'))
    if not isinstance(raw, dict) or not isinstance(raw.get('events'), list):
        return
    chunks = []
    for event in raw['events']:
        if not isinstance(event, dict):
            continue
        offset = _finite_number(event.get('tStartMs'), 0.0) / 1000.0
        segs = event.get('segs')
        if not isinstance(segs, list):
            continue
        parts = []
        for x in segs:
            if not isinstance(x, dict):
                continue
            utf8 = x.get('utf8')
            if not isinstance(utf8, str) or not utf8.strip():
                continue
            seg_off = _finite_number(x.get('tOffsetMs'), 0.0) / 1000.0
            parts.append((max(0.0, offset + seg_off), utf8))
        if parts and offset < duration:
            parts.sort(key=lambda p: p[0])
            dur = _finite_number(event.get('dDurationMs'), 3000.0) / 1000.0
            chunks.append((parts, min(duration, max(0.0, offset + dur))))
    chunks.sort(key=lambda c: c[0][0][0])
    for i, (parts, stop) in enumerate(chunks):
        if i + 1 < len(chunks):
            stop = min(stop, chunks[i + 1][0][0][0])
        for j, (start, val) in enumerate(parts):
            end = parts[j + 1][0] if j + 1 < len(parts) else stop
            if start < duration:
                clamped_end = min(duration, max(start + .02, end))
                if round(start, 3) < round(clamped_end, 3):
                    yield start, clamped_end, val


_END_PUNCT = re.compile(r'[。？！!?]$')
_BRACKETED = re.compile(r'\[.*?\]')


def from_json3(tokens):
    rows, s = [], ''
    for i, (a, b, text) in enumerate(tokens):
        if not s:
            start = a
        s += text
        if (i + 1 == len(tokens) or tokens[i + 1][0] - b > .48 or _END_PUNCT.search(text)
                or len(s) >= 34 or (len(s) >= 18 and text.endswith('、')) or b - start >= 8):
            if s.strip() and round(start, 3) < round(b, 3):
                rows.append(cue(start, b, s[:4000]))
            s = ''
    return rows


def align(blocks, tokens, duration):
    # Character times from the audio captions help place breaks *inside* a
    # multi-line screen. They never replace recognized characters.
    ref = []
    for a, b, word in tokens:
        chars = normalize(word)
        n = len(chars)
        if n:
            step = (b - a) / n
            for i, char in enumerate(chars):
                ref.append((a + step * i, char))
    rows = []
    ticks = [t for t, _ in ref]
    ref_chars = ''.join(c for _, c in ref)
    for block in blocks:
        lines = block['lines']
        left, right = block['start'], min(duration, block['end'])
        if not lines or right-left < .14 * len(lines):
            continue
        frame = min(duration, max(0.0, float(block.get('frame', (left + right) / 2))))
        box_extra = {'box': block['box']} if 'box' in block else {}
        if len(lines) == 1:
            rows.append(cue(left, right, lines[0], score=round(block['scores'][0], 4),
                            frame=round(frame, 3), **box_extra))
            continue
        plain = list(map(normalize, lines))
        whole = ''.join(plain)
        anchors = {}
        if ref:
            lo_i = bisect_left(ticks, left-.8)
            hi_i = bisect_left(ticks, right+.8, lo_i)
            if hi_i > lo_i:
                matches = SequenceMatcher(None, whole, ref_chars[lo_i:hi_i], autojunk=False)
                anchors = {x+i: ticks[lo_i+y+i] for x, y, n in matches.get_matching_blocks() for i in range(n)}
        splits, index = [left], 0
        for k, part in enumerate(plain[:-1], 1):
            index += len(part)
            weight = index / max(1, len(whole))
            trial = left+(right-left)*weight
            # Prefer the first matching character of the next line. Fall back
            # to interpolation if the recognizers disagree around the break.
            if anchors and len(anchors) >= .28 * len(whole):
                before = max((x for x in anchors if x < index), default=-1)
                after = min((x for x in anchors if x >= index), default=len(whole))
                lo, hi = anchors.get(before, left), anchors.get(after, right)
                estimate = lo+(hi-lo)*(index-before)/max(1, after-before)
                if abs(estimate-trial) <= max(1.7, .35*(right-left)):
                    trial = estimate
            splits.append(max(splits[-1]+.14, min(right-.14*(len(plain)-k), trial)))
        splits.append(right)
        for k, line in enumerate(lines):
            rows.append(cue(splits[k], splits[k + 1], line, score=round(block['scores'][k], 4),
                            frame=round(frame, 3), **box_extra))
    return rows


_SPOKEN_TABLE = str.maketrans(
    'ぁぃぅぇぉァィゥェォ' + ''.join(chr(c) for c in range(0x30A1, 0x30F7)),
    'あいうえおあいうえお' + ''.join(chr(c - 0x60) for c in range(0x30A1, 0x30F7)),
)


def refine_audio(rows, tokens, duration, peaks):
    """Resolve speech that starts before a screen change. Never move the proof frame."""
    if len(rows) < 2:
        return rows

    def spoken(text):
        text = _BRACKETED.sub('', text)
        return normalize(text).replace('何', 'なに').replace('皆', 'みな').translate(_SPOKEN_TABLE)

    ref = []
    for a, b, word in tokens:
        chars = spoken(word)
        n = len(chars)
        if n:
            step = (b - a) / n
            ref.extend((a + step * i, char) for i, char in enumerate(chars))
    # Align across a page boundary using both sides, leaving the fallback
    # screen time intact if too few nearby characters match.
    ticks = [a for a, _ in ref]
    ref_chars = ''.join(c for _, c in ref)
    spoken_rows = [spoken(r['text']) for r in rows] if ref else None
    has_peaks = len(peaks) > duration * 10
    hz = len(peaks) / duration if has_peaks else 0.0
    for idx_r in range(len(rows) - 1):
        prev, curr = rows[idx_r], rows[idx_r + 1]
        if abs(curr['start'] - prev['end']) > .22:
            continue
        guess = curr['start']
        if ref and prev['frame'] != curr['frame']:
            lo_i = bisect_left(ticks, prev['start'] - 1.2)
            hi_i = bisect_left(ticks, curr['end'] + 1.2, lo_i)
            if hi_i > lo_i:
                left, right = spoken_rows[idx_r], spoken_rows[idx_r + 1]
                blocks = SequenceMatcher(None, left + right, ref_chars[lo_i:hi_i], autojunk=False)
                anchors = {x + i: ticks[lo_i + y + i] for x, y, n in blocks.get_matching_blocks() for i in range(n)}
                m = len(left)
                end = max((x for x in anchors if x < m), default=-20)
                start = min((x for x in anchors if x >= m), default=m + 20)
                if start - m <= 3 and (m - end <= 4 or start == m) and len(anchors) >= .35 * len(left + right):
                    target = anchors[start]
                    if start != m:
                        target = anchors[end] + (target - anchors[end]) * (m - end) / (start - end)
                    if abs(target - guess) <= 1.25:
                        guess = target
        # Prefer a short, quiet gap near the speech onset. Avoid large
        # adjustments when adjacent phonemes run together or music is loud.
        if has_peaks:
            idx = round(hz * guess)
            lo = max(2, idx - round(.23 * hz))
            hi = min(len(peaks) - 2, idx + round(.20 * hz))
            if lo < hi:
                best_x, best_s = lo, 1e9
                for x in range(lo, hi):
                    s = sum(min(60, p) for p in peaks[x - 2:x + 2]) / 4 + 95 * abs(x / hz - guess)
                    if s < best_s:
                        best_s, best_x = s, x
                if best_s < 36:
                    guess = best_x / hz
        if prev['start'] + .25 < guess < curr['end'] - .25:
            curr['start'] = prev['end'] = round(guess, 3)
    return rows
