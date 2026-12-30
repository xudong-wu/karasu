"""Probe, prepare and align a single lesson in the private worker directory."""
import json
from pathlib import Path
import subprocess
import threading

import av
import captions
import fusion
import speech
import worker

# FFmpeg exposes ISO-639-2 or BCP-47 language tags depending on the container.
ALIASES = {
    'ja': ('jp','jpn'), 'zh': ('chi','zho'), 'en': ('eng',), 'ko': ('kor',),
    'de': ('deu','ger'), 'fr': ('fra','fre'), 'es': ('spa',), 'it': ('ita',),
    'pt': ('por',), 'ru': ('rus',), 'vi': ('vie',), 'id': ('ind',), 'th': ('tha',),
}


def matches(tag, lang):
    code = tag.lower().replace('_','-').split('-')[0]
    return lang != 'auto' and (code == lang or code in ALIASES.get(lang, ()))


def probe(limit, language):
    with av.open("video", options={"protocol_whitelist": "file,pipe",
                                   "format_whitelist": worker.FORMATS}) as container:
        videos = [s for s in container.streams.video if not (int(s.disposition) & 0x400)]
        if not videos or not container.duration:
            raise ValueError('No playable video')
        duration = container.duration / av.time_base
        stream = videos[0]
        w, h = stream.width, stream.height
        if not .2 < duration <= limit * 60 or min(w, h) < 32 or max(w, h) > 8192:
            raise ValueError('Video dimensions or duration out of bounds')
        if worker.stream_rotation(stream) in (90, 270):
            w, h = h, w
        audio = container.streams.audio
        sound = audio[0].codec_context.name if audio else ''
        codec = stream.codec_context.name
        subs = [s.index for s in container.streams.subtitles
                if matches(s.metadata.get('language', ''), language)]
        return dict(duration=duration, size=[w, h], audio=bool(audio), video_index=stream.index), codec, sound, subs


def _decode_subtitle(data):
    if data.startswith((b'\xff\xfe', b'\xfe\xff')):
        return data.decode('utf-16', errors='replace')
    try:
        return data.decode('utf-8-sig')
    except UnicodeError:
        return data.decode('cp932', errors='replace')


def original_track(subtitles, duration):
    if Path('manual.srt').exists():
        text = _decode_subtitle(Path('manual.srt').read_bytes())
        try:
            rows = captions.timed_text(text, duration)
            if rows:
                return rows, '导入字幕'
        except ValueError:
            pass
    for idx in subtitles:
        try:
            subprocess.run(worker.FF + ['-i', 'video', '-map', f'0:{idx}',
                           '-fs', '8388608', '-f', 'srt', 'subtitle.srt'],
                           check=True, timeout=120)
            text = Path('subtitle.srt').read_text(encoding='utf-8', errors='replace')
            rows = captions.timed_text(text, duration)
            if rows:
                return rows, '内嵌字幕'
        except (OSError, ValueError, subprocess.SubprocessError):
            pass
    return [], ''

def run(args, report):
    worker.report = report
    report('正在读取视频信息')
    settings, limits = args['settings'], args['limits']
    lang = settings['language']
    cfg, codec, sound, subs = probe(limits['maxMinutes'], lang)
    cfg.update(settings=settings, threads=limits['threads'], timeoutMinutes=limits.get('timeoutMinutes', 240), externalOCR=limits.get('ocrDevice') == 'remote')
    stats = {}
    duration = cfg['duration']
    ext = args['ext'].lower()
    native = ((ext in ('.mp4', '.m4v') and codec == 'h264' and sound in ('', 'aac', 'mp3')) or
              (ext == '.webm' and codec in ('vp9', 'vp8', 'av1') and sound in ('', 'opus', 'vorbis')))
    cfg.update(convert=not native, box=args['box'], bright=args['bright'], cached=args.get('regions'))
    tokens = []
    if Path('timings.json3').is_file():
        try:
            tokens = list(captions.events(Path('timings.json3'), duration))
        except (OSError, ValueError, KeyError, TypeError, AttributeError):
            tokens = []
    rows, label = original_track(subs, duration)
    original = bool(rows)
    if not rows and tokens:
        rows, label = captions.from_json3(tokens), '自动字幕'
    tracks = []
    if rows and not args['hasTracks']:
        tracks.append(dict(rows=rows, name=label))
    outputs = ['result.json']
    mode = args['mode']
    notices, status, review = [], '', False
    automatic = mode == 'auto' and not original
    want_speech = mode in ('speech', 'combined') or (automatic and (not rows or fusion.sparse(rows, duration)))
    want_ocr = (automatic or mode in ('ocr', 'combined')) and args['ocr'] and (lang == 'ja' or mode in ('ocr', 'combined'))

    prep_thread = None
    prep_error = []
    prep_cancel = threading.Event()
    if not args['prepared']:
        if cfg['audio']:
            outputs.extend(['voice.mp3', 'peaks.json'])
        if cfg['convert']:
            outputs.append('play.mp4')
        if (want_speech and cfg['audio']) or want_ocr:
            # Overlap media preparation (play.mp4/voice.mp3/peaks.json) with
            # inference containers or remote APIs.
            cpu_local = limits.get('device', 'cpu') == 'cpu' and limits.get('ocrDevice', 'cpu') == 'cpu'
            prep_threads = max(1, cfg['threads'] // 2) if cpu_local else cfg['threads']
            def _run_prepare():
                try:
                    worker.prepare(cfg, threads=prep_threads, notify=False, cancel=prep_cancel)
                except BaseException as exc:
                    prep_error.append(exc)
            prep_thread = threading.Thread(target=_run_prepare, daemon=True)
            prep_thread.start()
        else:
            worker.prepare(cfg, cancel=prep_cancel)

    def join_prepare():
        nonlocal prep_thread
        if prep_thread is not None:
            prep_thread.join()
            prep_thread = None
        if prep_error:
            raise prep_error[0]

    baseline = rows if automatic else []
    try:
        if want_speech and cfg['audio']:
            try:
                spoken, words = speech.transcribe(duration, settings, limits, stats)
                status = 'ready' if spoken else 'empty'
            except Exception:
                # Keep decoder errors private and finish the independent OCR pass.
                status = 'failed'
                spoken = []
            if spoken:
                baseline, tokens = spoken, words
                tracks.append(dict(rows=spoken, name='语音识别'))
                if stats.get('partial'):
                    notices.append('语音识别中断，已保留完成的分段。请查看调试日志。')
                if stats.get('recovered'):
                    notices.append(f"语音复查补充了 {stats['recovered']} 行，请对照原声校对。")
                if stats.get('recoveryFailed'):
                    notices.append('部分空白复查未完成，已保留首次识别结果。')
            elif status == 'failed':
                notices.append('语音识别未完成，请查看调试日志。')
            else:
                notices.append('未检测到清晰的语音。')
        elif mode in ('speech', 'combined'):
            notices.append('视频没有音轨。')

        if mode == 'speech' and status != 'ready':
            review = True
        if automatic or mode in ('ocr', 'combined'):
            aligned = []
            if want_ocr:
                try:
                    groups = worker.recognize(cfg, baseline, auto=mode != 'ocr' or not args['prepared'])
                    if cfg.get('partialOCR'):
                        notices.append('画面识别中断，已保留识别到的文字。请查看调试日志。')
                    if groups is None:
                        groups = json.loads(Path('screens.json').read_text())
                    # A single static title or channel bug is not a transcript.
                    # Explicit OCR remains available for a still slide.
                    if (mode != 'ocr' and duration > 15 and len(groups) == 1 and
                            groups[0]['end'] - groups[0]['start'] >= .8 * duration):
                        groups = []
                        worker.save('screens.json', groups)
                    aligned = captions.align(groups, tokens, duration)
                    outputs.append('screens.json')
                except Exception:
                    # OCR is independent of the audio pass. Preserve a good transcript
                    # even if a detector or the optional frame decoder fails.
                    notices.append('画面识别未完成。')
                    aligned = []
                if aligned and tokens:
                    join_prepare()
                    peaks = cfg.get('_peaks')
                    if peaks is None:
                        peaks = json.loads(Path('peaks.json').read_text()) if Path('peaks.json').exists() else []
                    captions.refine_audio(aligned, tokens, duration, peaks)
            if baseline:
                combined = fusion.combine(baseline, aligned, settings)
                if any('frame' in r for r in combined):
                    name = '语音＋画面' if status == 'ready' else '自动字幕＋画面'
                    tracks.append(dict(rows=combined, name=name))
            elif aligned:
                tracks.append(dict(rows=aligned, name='画面识别'))
            else:
                review = True
                notices.append('未读到清晰字幕，请调整区域或导入字幕文件。')
        join_prepare()
    except BaseException:
        prep_cancel.set()
        if prep_thread is not None:
            prep_thread.join(timeout=5)
        raise
    sparse = bool(tracks and fusion.sparse(tracks[-1]['rows'], duration))
    gap = fusion.longest_gap(tracks[-1]['rows'], duration, settings['gapSeconds']) if status == 'ready' else ''
    if gap:
        notices.append(gap)
    elif sparse:
        notices.append('字幕覆盖时间较短，可能有遗漏。可在「···」中重新识别或导入字幕。')
    worker.save('result.json', dict(duration=duration, audio=cfg['audio'], convert=cfg['convert'],
                tracks=tracks, message=''.join(notices), needsReview=review,
                region=cfg.get('region'), regions=cfg.get('regions', []),
                adaptive=stats.get('adaptive', False), speech=status, sparse=bool(gap or sparse)))
    return outputs
