"""Chunk audio, normalize volume and map inference timestamps to the video."""
from bisect import bisect_right
import math
from pathlib import Path
import re
import subprocess
import wave

import numpy as np

import captions
import inference
import worker


def sensitivity(levels, threshold):
    """Estimate noise floor and foreground from nonzero 20 ms RMS samples.
    Limit the correction so quiet noise alone cannot force aggressive VAD.
    """
    audible = levels[levels > -76.]
    if len(audible) < 25:
        return threshold, 1.
    floor, speech = np.percentile(audible, [15, 93])
    contrast = speech-floor
    if contrast < 9 or floor > -31:
        return min(.9, threshold+.08), 1.
    if speech < -36 and contrast > 12:
        return max(.1, threshold-.06), min(8., 10**((-26-speech)/20))
    if contrast < 14 and floor > -46:
        return min(.9, threshold+.04), 1.
    return threshold, 1.


_REPEAT_LOOP = re.compile(r'(.{2,40})\1{3,}')
_END_PUNCT = re.compile(r'[。？！!?]$')
_ANY_PUNCT = re.compile(r'[。、？！!?]')
_TRAIL_KANA = re.compile(r'、[ぁ-ん一-鿿]$')
_LOG10_REF = 20.0 * math.log10(32768.0)


def adapt(wav, threshold):
    # Work in small blocks, even when the operator selects a long window.
    levels, peak = [], 0
    with wave.open(str(wav)) as source:
        while buf := source.readframes(16000 * 10):
            raw = np.frombuffer(buf, '<i2')
            if not raw.size:
                continue
            peak = max(peak, int(raw.max()), -int(raw.min()))
            if raw.size >= 320:
                frames = raw[:raw.size // 320 * 320].reshape(-1, 320).astype(np.float32)
                mean_sq = np.mean(frames * frames, axis=1)
                levels.append(10.0 * np.log10(np.maximum(mean_sq, 1e-4)) - _LOG10_REF)
    if not levels:
        return threshold
    threshold, gain = sensitivity(np.concatenate(levels), threshold)
    gain = min(gain, 31500 / max(1, peak))
    if gain > 1.05:
        dest = wav.with_suffix('.adjusted.wav')
        with wave.open(str(wav)) as source, wave.open(str(dest), 'wb') as output:
            output.setparams(source.getparams())
            while buf := source.readframes(16000 * 10):
                v = np.frombuffer(buf, '<i2').astype(np.float32)
                v *= gain
                np.clip(v, -32768, 32767, out=v)
                output.writeframesraw(v.astype('<i2').tobytes())
        dest.replace(wav)
    return threshold


def _run(duration, start, stop, decoder, settings, stats, recovery=False):
    left = start if recovery else max(0, start - 4)
    right = stop if recovery else min(duration, stop + 4)
    seek = ['-ss', str(left)] if left else []
    limit = ['-t', str(right-left if right < duration else right-left+1)]
    wav = Path('speech.wav')
    subprocess.run([*worker.FF, '-threads', str(decoder.threads), *seek, '-i', 'video', *limit, '-map', '0:a:0',
                    '-vn', '-map_metadata', '-1', '-map_chapters', '-1', '-fflags', '+bitexact',
                    '-ar', '16000', '-ac', '1', '-c:a', 'pcm_s16le', str(wav)],
                   check=True, timeout=300)
    if wav.stat().st_size < 3200:
        return []
    threshold = settings['threshold']
    if settings['sensitivity'] == 'auto':
        adjusted = adapt(wav, threshold)
        if adjusted != threshold:
            stats['adaptive'] = True
        threshold = adjusted

    if not recovery:
        worker.report(f'正在识别语音 · {min(99, int(100*start/duration))}%')
    segments, windows = decoder.decode(wav, threshold)
    return timed_tokens(segments, windows, left, start, stop, settings['language'], recovery)


def credible(segments, recovery=False):
    """Reject decoding loops, leaving ordinary repeated words or responses intact."""
    words = [captions.normalize(s.get('text', '')) for s in segments]
    i = 0
    while i < len(segments):
        j = i+1
        while j < len(words) and words[j] == words[i]:
            j += 1
        if j-i < (4 if len(words[i]) >= 3 else 7):
            for k in range(i,j):
                s, text = segments[k], words[k]
                if len(text) >= 3 and words[max(0,k-6):k+7].count(text) >= 4:
                    continue
                if len(text) >= 12 and _REPEAT_LOOP.search(text):
                    continue
                times = s.get('offsets', {})
                # whisper.cpp returns wall time for segments but a compressed
                # speech clock for tokens. Exclude silence from the loop guard.
                length = times.get('to', 0) - times.get('from', 0)
                first_from = None
                last_to = 0
                prob_sum = 0.0
                prob_count = 0
                for t in s.get('tokens', ()):
                    if t['text'].startswith('[_') or not captions.normalize(t['text']):
                        continue
                    if 'offsets' in t:
                        if first_from is None:
                            first_from = t['offsets'].get('from', 0)
                        last_to = t['offsets'].get('to', 0)
                    if 'p' in t:
                        prob_sum += t['p']
                        prob_count += 1
                if first_from is not None:
                    length = min(length, last_to - first_from)
                if length > max(10000, len(text) * 1000):
                    continue
                if recovery and (len(text) < 3 or not prob_count):
                    continue
                if prob_count and prob_sum / prob_count < (.75 if recovery else .48):
                    continue
                yield s
        i = j


def crosses_join(items, idx, end):
    """Is there more of this same sentence immediately after the VAD join?"""
    for token in items[idx+1:idx+9]:
        word = token['text'].strip()
        if word.startswith('[_'):
            continue
        begin = token.get('offsets',{}).get('from',0)/1000
        if begin > end+1.:
            break
        if begin >= end and captions.normalize(word):
            return True
        if _END_PUNCT.search(word):
            break
    return False


def timed_tokens(segments, windows, offset, start, stop, language='ja', recovery=False):
    """Assign a word to one speech window, even if it straddles a VAD join."""
    if not segments:
        return []
    if not windows:
        # Fail safely if a CLI upgrade breaks the timing contract.
        raise ValueError('Missing speech clock')
    splits = [(a[3]+b[2])/2 for a,b in zip(windows, windows[1:])]
    tokens = []
    previous = 0.
    earliest = 0
    terminal = False
    for segment in credible(segments, recovery):
        if not segment.get('tokens') and segment.get('text', '').strip():
            raise ValueError('Missing word times')
        items = segment.get('tokens', ())
        for idx, token in enumerate(items):
            word = token['text'].strip()
            if not word or word.startswith('[_'):
                continue
            times = token.get('offsets', {})
            a = max(previous, times.get('from', previous*1000)/1000)
            b = max(a, times.get('to', a*1000)/1000)
            previous = a
            # A timestamp in the join before a new word belongs with the
            # next voice. Otherwise a filler like あ can land minutes early.
            pivot = (a+b)/2
            n = max(earliest, bisect_right(splits, pivot))
            has_word = bool(captions.normalize(word))
            is_end = bool(_END_PUNCT.search(word))
            if n+1 < len(windows) and pivot >= windows[n][3] and has_word:
                n += 1
            elif (terminal and n+1 < len(windows) and has_word
                  and windows[n][3]-pivot < .65 and windows[n+1][0]-windows[n][1] > .7
                  and not is_end and crosses_join(items, idx, windows[n][3])):
                # Whisper may spread the beginning of a new sentence over
                # the trailing padding of the previous voice. Assign this
                # fragment to its continuation, even after a very long pause.
                n += 1
            earliest = n
            terminal = is_end
            lo, hi, first, _ = windows[n]
            x = max(lo, min(hi, lo + a-first)) + offset
            y = max(lo, min(hi, lo + b-first)) + offset
            if not start <= (x+y)/2 < stop:
                continue
            if tokens and not has_word:
                opening = word[0] in '「『（(【[〈《“‘'
                pa, pb, text = tokens[-1]
                if not opening and x - pb <= 1.2:
                    tokens[-1] = pa, pb, text + word
                else:
                    tokens.append((max(start, x), min(stop, y), word))
            else:
                if language not in ('ja','zh') and token['text'].startswith(' '):
                    word = ' ' + word
                tokens.append((max(start, x), min(stop, y), word))
    return tokens


def join_edges(rows):
    """Repair tiny word fragments displaced across silence by token alignment."""
    result = []
    for row in rows:
        if result:
            prev = result[-1]
            gap = row['start']-prev['end']
            a, b = prev['text'], row['text']
            if (1 < gap < 6 and prev['end']-prev['start'] < .55 and
                    len(a) <= 2 and not _ANY_PUNCT.search(a)):
                row['text'] = result.pop()['text']+b
            elif gap < .75 and len(a) <= 3 and a.endswith('、'):
                row['start'] = result.pop()['start']
                row['text'] = a+b
            elif 1 < gap < 6 and _TRAIL_KANA.search(a) and b.startswith(('っ','ゃ','ゅ','ょ','ち')) and captions.normalize(a[:-1]):
                prev['text'], row['text'] = a[:-1], a[-1]+b
        result.append(row)
    return result


def sentences(tokens, duration):
    """Short study cues. Attach punctuation to speech and never stretch across silence."""
    result = []
    text = ''
    for i, (a,b,word) in enumerate(tokens):
        if not text:
            left = a
        text += word
        next_start, _, next_word = tokens[i+1] if i+1 < len(tokens) else (duration, duration, '')
        natural = text.endswith(('、','，',',','けど','ので','ね','から','って','ます','です','ました','ましたよ'))
        if next_word.startswith(('け','が','っ','ゃ','ゅ','ょ')):
            natural = False
        if (next_word and next_start-b < 1.35 and b-left < 9 and len(text) < 41
                and not _END_PUNCT.search(text)
                and not (natural and (len(text) >= 14 or b-left >= 4 or next_start-b > .55))):
            continue
        begin = max(0., left-.08, result[-1]['end'] if result else 0.)
        end = min(duration, max(begin+.12, min(next_start, b+.14)))
        if captions.normalize(text) and end-begin >= .08:
            result.append(captions.cue(begin, end, text))
        text = ''
    return join_edges(result)


def missing_windows(rows, duration, settings):
    """Partition uncovered intervals once, excluding the VAD padding at each edge."""
    last = 0.
    pad = inference.SPEECH_PAD_MS/1000
    for following in [*rows, {'start':duration, 'end':duration}]:
        right = following['start']
        if right-last >= settings['gapSeconds']:
            a, b = round(last+pad,3), round(right-pad,3)
            # Balance the pieces to avoid a tiny last chunk.
            count = max(1, math.ceil((b-a)/settings['chunkSeconds']))
            step = (b-a)/count
            for i in range(count):
                yield round(a+i*step,3), round(a+(i+1)*step,3)
        last = max(last,following['end'])


def recover(rows, tokens, duration, decoder, settings, stats):
    """Restart detection inside long gaps. A second pass can only add cues."""
    if not rows or not settings['recoverGaps']:
        return rows, tokens
    windows = list(missing_windows(rows,duration,settings))
    added, words = [], []
    for i,(a,b) in enumerate(windows):
        worker.report(f'正在复查语音空白 · {i+1}/{len(windows)}')
        try:
            heard = _run(duration,a,b,decoder,settings,stats,recovery=True)
            candidates = sentences(heard,b)
        except (OSError, RuntimeError, ValueError, KeyError, TypeError, subprocess.SubprocessError):
            # A failed optional pass must not discard a usable first pass.
            stats['recoveryFailed'] = True
            break
        valid = []
        for row in candidates:
            row['start'] = max(a,row['start'])
            if row['end']-row['start'] < .35 or len(captions.normalize(row['text'])) < 2:
                continue
            row['recovered'] = True
            valid.append(row)
        if valid:
            added.extend(valid)
            n = 0
            for token in heard:
                t = (token[0]+token[1])/2
                while n < len(valid) and valid[n]['end'] < t:
                    n += 1
                if n < len(valid) and valid[n]['start'] <= t:
                    words.append(token)
    stats['recovered'] = len(added)
    if not added:
        return rows,tokens
    return (sorted(rows+added, key=lambda r:r['start']),
            sorted(tokens+words, key=lambda r:r[0]))


def transcribe(duration, settings, limits, stats):
    worker.report('正在识别语音 · ' + settings['provider'])
    decoder = inference.Transcriber(limits)
    if settings['provider'] == 'external':
        # Include overlap while keeping the mono WAV under 20 MiB.
        # The compatible API has no portable word-confidence or VAD control.
        # A second pass would add cost without dependable evidence.
        settings = dict(settings, chunkSeconds=min(600, settings['chunkSeconds']), recoverGaps=False)
    chunk = settings['chunkSeconds']
    tokens = []
    try:
        for start in range(0, math.ceil(duration), chunk):
            try:
                tokens.extend(_run(duration, start, min(start+chunk, duration), decoder, settings, stats))
            except (inference.InferenceError, OSError, subprocess.SubprocessError):
                if not tokens:
                    raise
                stats['partial'] = True
                return sentences(tokens, duration), tokens
        return recover(sentences(tokens,duration),tokens,duration,decoder,settings,stats)
    finally:
        for name in ('speech.wav', 'speech.adjusted.wav'):
            Path(name).unlink(missing_ok=True)
