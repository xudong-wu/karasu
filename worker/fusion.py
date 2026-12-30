"""Conservative matching between complete speech cues and screen text."""
from bisect import bisect_left, bisect_right
from difflib import SequenceMatcher
import re

from captions import normalize


def _ordered(rows):
    if len(rows) > 1 and any(rows[i]['start'] > rows[i + 1]['start'] for i in range(len(rows) - 1)):
        return sorted(rows, key=lambda r: r['start'])
    return rows


def sparse(rows, duration):
    if not rows or duration < 60:
        return False
    covered, right = 0, 0
    for row in _ordered(rows):
        covered += max(0, row['end'] - max(row['start'], right))
        right = max(right, row['end'])
    return covered < duration*.12 or right < duration*.45


def longest_gap(rows, duration, seconds):
    """Flag long breaks for review. A gap alone says nothing about the audio."""
    def stamp(t):
        total = max(0, int(t))
        h, rem = divmod(total, 3600)
        m, s = divmod(rem, 60)
        return f'{h:02d}:{m:02d}:{s:02d}' if h else f'{m:02d}:{s:02d}'
    left, right, last = 0, 0, 0
    for row in _ordered(rows):
        if row['start']-last > right-left:
            left, right = last, row['start']
        last = max(last, row['end'])
    if duration-last > right-left:
        left, right = last, duration
    if right-left >= seconds:
        return f'{stamp(left)} 至 {stamp(right)} 没有识别到字幕。轻声和背景对话可能有遗漏。'
    return ''


_KANA = re.compile(r'[ぁ-んァ-ヶ]')


def match(rows, i, screens, j, settings, norm_rows=None, norm_screens=None, screen_kana=None):
    """Match up to five whole lines either way. Never replace part of a cue."""
    tolerance = settings['tolerance']
    start = rows[i]['start']
    if abs(start - screens[j]['start']) > tolerance:
        return None
    best = None
    heard = ''
    sim_floor = settings['similarity']
    conf_floor = settings['confidence']
    for ii in range(i, min(i + 5, len(rows))):
        end = rows[ii]['end']
        if end - start > 22 or (ii > i and rows[ii]['start'] - rows[ii - 1]['end'] > 1.45):
            break
        heard += norm_rows[ii] if norm_rows is not None else normalize(rows[ii]['text'])
        seen = ''
        has_kana = False
        for jj in range(j, min(j + 5, len(screens))):
            s = screens[jj]
            if (s.get('score', 0) < conf_floor or
                    (jj > j and s['start'] - screens[jj - 1]['end'] > 1.45)):
                break
            part = norm_screens[jj] if norm_screens is not None else normalize(s['text'])
            seen += part
            if screen_kana is not None:
                has_kana = has_kana or screen_kana[jj]
            elif not has_kana:
                has_kana = bool(_KANA.search(part))
            # Some editors hold a caption through the silence after a sentence.
            # Allow that tail only for one strong match, never over another voice.
            tail = s['end'] - end
            held = (tail > tolerance and tail <= min(5., 4 * tolerance)
                    and i == ii and j == jj and s.get('box') and s['score'] >= .93
                    and (ii + 1 == len(rows) or rows[ii + 1]['start'] >= s['end'] - .1))
            len_h, len_s = len(heard), len(seen)
            if ((abs(tail) > tolerance and not held) or len_s < 3 or max(len_h, len_s) > 200
                    or len_s < .74 * len_h or not has_kana):
                continue
            need = max(sim_floor, .84) if held else sim_floor
            # O(1) length-bound pre-check before constructing SequenceMatcher.
            if 2.0 * min(len_h, len_s) / (len_h + len_s) < need:
                continue
            # Penalize missing speech more than a few additional visible words.
            comparisons = SequenceMatcher(None, heard, seen, autojunk=False)
            if comparisons.quick_ratio() < need:
                continue
            score = comparisons.ratio()
            if score < need:
                continue
            if any(b - a > 4 for op, a, b, _, _ in comparisons.get_opcodes() if op != 'equal'):
                continue
            value = score - .12 * (abs(s['end'] - end) + abs(screens[j]['start'] - start))
            if best is None or value > best[0]:
                best = value, ii + 1, jj + 1
    return best


def combine(rows, screens, settings):
    """Keep all unpaired speech. Require time and text agreement for substitutions."""
    tolerance = settings['tolerance']
    starts = [s['start'] for s in screens]
    norm_rows = [normalize(r['text']) for r in rows]
    norm_screens = [normalize(s['text']) for s in screens]
    screen_kana = [bool(_KANA.search(t)) for t in norm_screens]
    result = []
    i = cursor = 0
    while i < len(rows):
        begin = rows[i]['start']
        left = max(cursor, bisect_left(starts, begin - tolerance))
        right = bisect_right(starts, begin + tolerance, left)
        best = None
        for j in range(left, right):
            choice = match(rows, i, screens, j, settings, norm_rows, norm_screens, screen_kana)
            if choice and (best is None or choice[0] > best[0]):
                best = *choice, j
        if not best:
            result.append(rows[i])
            i += 1
            continue
        _, stop, after, first = best
        picked = [dict(r) for r in screens[first:after]]
        if any(r.get('recovered') for r in rows[i:stop]):
            for item in picked:
                item['recovered'] = True
        # Keep the spoken outer edges and the actual proof frames.
        picked[0]['start'] = begin
        picked[-1]['end'] = rows[stop - 1]['end']
        if any(r['end'] - r['start'] < .12 for r in picked):
            result.append(rows[i])
            i += 1
            continue
        result.extend(picked)
        cursor, i = after, stop
    return fill_gaps(result, screens, settings, norm_screens, screen_kana)


def fill_gaps(rows, screens, settings, norm_screens=None, screen_kana=None):
    """Only recover short, high-confidence captions from a changing region.
    Require a neighbouring verified match or a sequence of three changes.
    No screen may replace competing speech, be duplicated or be marked checked.
    """
    if not rows or not screens:
        return rows
    if norm_screens is None:
        norm_screens = [normalize(s['text']) for s in screens]
    if screen_kana is None:
        screen_kana = [bool(_KANA.search(t)) for t in norm_screens]
    known_frames = {r['frame'] for r in rows if 'frame' in r}
    known_cues = {(r['frame'], normalize(r['text'])) for r in rows if 'frame' in r}
    starts = [r['start'] for r in rows]
    confidence = max(.93, settings['confidence'])
    evidence = {}
    for idx, screen in enumerate(screens):
        text = norm_screens[idx]
        qual = bool(screen.get('box') and 'frame' in screen and screen.get('score', 0) >= confidence and
                    .55 <= screen['end'] - screen['start'] <= 10 and 4 <= len(text) <= 65 and
                    screen_kana[idx])
        if qual or ('box' in screen and screen.get('frame') in known_frames):
            evidence.setdefault(tuple(screen['box']), []).append((screen, text, qual))
    recovered = []
    for group in evidence.values():
        for i, (s, s_norm, qual) in enumerate(group):
            if (s['frame'], s_norm) in known_cues or not qual:
                continue
            # Audio alignment can nudge a screen edge into the padding of
            # the adjacent clip. Trim that edge only, never the spoken cue.
            pos = bisect_left(starts, (s['start'] + s['end']) / 2)
            start = max(s['start'], rows[pos - 1]['end']) if pos else s['start']
            end = min(s['end'], rows[pos]['start']) if pos < len(rows) else s['end']
            if (end - start < .55 or max(start - s['start'], s['end'] - end) > min(.3, settings['tolerance'])):
                continue
            neighbors = [(r, rn) for r, rn, _ in group[max(0, i - 3):i + 4] if r['frame'] != s['frame'] and
                         r['start'] - s['end'] <= 6 and s['start'] - r['end'] <= 6]
            if (not any(r['frame'] in known_frames for r, _ in neighbors) and
                    (len({r['frame'] for r, _ in neighbors}) < 2 or
                     len({rn for _, rn in neighbors} | {s_norm}) < 3)):
                continue
            recovered.append(dict(s, start=start, end=end))
    if not recovered:
        return rows
    return sorted(rows + recovered, key=lambda r: r['start'])
