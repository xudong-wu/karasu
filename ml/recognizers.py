"""Offline ASR adapters. The input is mono 16 kHz PCM. Each decoder returns
timestamped segments and a map from its own voice clock to the original WAV.
No provider may resolve model IDs over the network or run user commands.
"""
import io
import json
import os
from pathlib import Path
import re
import select
import shutil
import subprocess
import tempfile
import time
import wave

ROOT = Path('/opt/karasu/speech')
MODELS = Path('/models')
SPEECH_PAD_MS = 200
WINDOW = re.compile(rb'vad_segment_info: orig_start: ([\d.]+), orig_end: ([\d.]+), '
                    rb'vad_start: ([\d.]+), vad_end: ([\d.]+)')
PROGRESS = re.compile(rb'progress =\s*(\d{1,3})%')


def model_path(settings):
    name = settings['model']
    if name == 'builtin' and settings['provider'] == 'whisper-cpp':
        return ROOT/'whisper.bin'
    if not re.fullmatch(r'[A-Za-z0-9][a-zA-Z0-9_.-]{0,95}', name) or '..' in name:
        raise ValueError('Invalid model ID')
    path = MODELS/name
    if path.is_symlink() or not path.exists():
        raise ValueError('Unavailable model')
    if settings['provider'] == 'whisper-cpp':
        if not path.is_file() or not name.endswith('.bin'):
            raise ValueError('Expected GGML file')
    elif (not path.is_dir() or any(p.is_symlink() for p in path.iterdir()) or
          not all((path/f).is_file() for f in ('model.bin','config.json','tokenizer.json')) or
          not any((path/f).is_file() for f in ('vocabulary.json','vocabulary.txt'))):
        raise ValueError('Expected complete local model directory')
    return path


class Decoder:
    def __init__(self, settings, limits):
        self.model = model_path(settings)
        self.device = limits['device']
        self.threads = max(1, min(limits['threads'], os.cpu_count() or 2))
        self.lang = settings['language']
        self.beam = settings['beam']

    def decode(self, wav, threshold, progress):
        raise NotImplementedError


class WhisperCpp(Decoder):
    def decode(self, wav, threshold, progress):
        if self.device != 'cpu':
            raise ValueError('Unsupported device')
        output = wav.parent/'spoken.json'
        output.unlink(missing_ok=True)
        command = ['whisper-cli', '-t', str(self.threads), '-bs', str(self.beam),
                   '-l', self.lang, '-m', str(self.model), '--vad', '-vm', str(ROOT/'silero.bin'),
                   '-vt', f'{threshold:.3f}', '-vsd', '550', '-vp', str(SPEECH_PAD_MS), '-vo', '0',
                   '-pp', '-ojf', '-of', 'spoken', str(wav)]
        windows = []
        child = subprocess.Popen(command, cwd=wav.parent, stdout=subprocess.DEVNULL,
                                 stderr=subprocess.PIPE)
        try:
            pending = b''
            deadline = time.monotonic() + max(600, min(86400, int(os.getenv('KARASU_ML_TIMEOUT') or '1800')))

            def parse_line(line):
                if match := WINDOW.search(line):
                    windows.append(tuple(map(float, match.groups())))
                if match := PROGRESS.search(line):
                    progress(int(match[1]) / 100)

            while True:
                progress(None)
                if time.monotonic() > deadline:
                    raise TimeoutError('Speech recognizer timed out')
                if not select.select([child.stderr], [], [], .3)[0]:
                    continue
                block = os.read(child.stderr.fileno(), 32768)
                if not block:
                    break
                *lines, pending = (pending + block).split(b'\n')
                pending = pending[-16384:]
                for line in lines:
                    parse_line(line)
            if pending:
                parse_line(pending)
            while child.poll() is None:
                progress(None)
                if time.monotonic() > deadline:
                    raise TimeoutError('Speech recognizer timed out')
                time.sleep(0.05)
            if child.returncode:
                raise RuntimeError('Speech recognizer failed')
        finally:
            child.stderr.close()
            if child.poll() is None:
                child.kill()
                child.wait()
        if output.stat().st_size > 32 << 20:
            raise ValueError('Unexpected recognition output size')
        data = json.loads(output.read_text(encoding='utf-8', errors='replace'))
        return data['transcription'], windows


class FasterWhisper(Decoder):
    def __init__(self, settings, limits):
        super().__init__(settings, limits)
        from faster_whisper import WhisperModel
        self.engine = WhisperModel(str(self.model), device=self.device,
                                   compute_type=compute_type(self.device), device_index=0,
                                   cpu_threads=self.threads, local_files_only=True)

    def decode_pcm(self, audio, duration, threshold, progress):
        segments, _ = self.engine.transcribe(
            audio, language=None if self.lang == 'auto' else self.lang,
            beam_size=self.beam, word_timestamps=True, vad_filter=True,
            vad_parameters=dict(threshold=threshold, min_silence_duration_ms=550,
                                speech_pad_ms=SPEECH_PAD_MS), condition_on_previous_text=False)
        results = []
        def interval(t):
            return {'from': round(t.start*1000), 'to': round(t.end*1000)}
        for segment in segments:
            progress(min(1., segment.end/max(.01, duration)))
            if not segment.words:
                continue
            words = [{'text': w.word, 'p': float(w.probability), 'offsets': interval(w)}
                     for w in segment.words]
            results.append({'text': segment.text, 'tokens': words, 'offsets': interval(segment)})
        # This adapter already returns wall-clock word times.
        return results, [(0., duration, 0., duration)]


PROVIDERS = {'whisper-cpp': WhisperCpp, 'faster-whisper': FasterWhisper}



def compute_type(device):
    return os.getenv("KARASU_SPEECH_COMPUTE_TYPE") or ("float16" if device == "cuda" else "int8")


class Engine:
    """One warm recognizer per concurrent slot. Never reuse it across models."""
    def __init__(self, device, threads):
        self.limits = dict(device=device, threads=threads)
        self.provider = os.getenv("KARASU_SPEECH_PROVIDER") or (
            "faster-whisper" if device == "cuda" else "whisper-cpp")
        self.model = os.getenv("KARASU_SPEECH_MODEL") or "builtin"
        self.decoder = None
        self.loaded = None
        if self.provider == "faster-whisper":
            import ctranslate2
            if device == "cuda":
                import ctypes
                ctypes.CDLL("libcublas.so.12")
                ctypes.CDLL("libcudnn.so.9")
                if ctranslate2.get_cuda_device_count() < 1:
                    raise RuntimeError("CUDA unavailable")
            if compute_type(device) not in ctranslate2.get_supported_compute_types(device, 0):
                raise ValueError("Unsupported precision")
        elif (self.provider != "whisper-cpp" or device != "cpu"
              or not shutil.which("whisper-cli") or not (ROOT / "silero.bin").is_file()
              or (self.model == "builtin" and (not (ROOT / "whisper.bin").is_file() or (ROOT / "whisper.bin").is_symlink()))
              or os.getenv("KARASU_SPEECH_COMPUTE_TYPE")):
            raise ValueError("Unsupported engine configuration")
        self.select(self.model, "ja", 4)

    def select(self, model, lang, beam):
        if not isinstance(model, str) or not isinstance(lang, str) or not (1 <= beam <= 8 and re.fullmatch(r"(auto|[a-z]{2})", lang)):
            raise ValueError("Invalid options")
        if self.loaded != model or self.decoder is None:
            settings = dict(model=model, language=lang, beam=beam, provider=self.provider)
            # Validate model path before evicting an already warm decoder.
            model_path(settings)
            self.decoder = None
            self.decoder = PROVIDERS[self.provider](settings, self.limits)
            self.loaded = model
        self.decoder.lang = lang
        self.decoder.beam = beam
        return self.decoder

    def validate(self, headers):
        if headers.get("X-Karasu-Provider") != self.provider:
            raise ValueError("Mismatched provider")
        raw_model = headers.get("X-Karasu-Model")
        raw_lang = headers.get("X-Karasu-Language")
        raw_beam = headers.get("X-Karasu-Beam")
        raw_threshold = headers.get("X-Karasu-Threshold")
        if not raw_model or not raw_lang or not raw_beam or not raw_threshold:
            raise ValueError("Missing inference options")
        beam = int(raw_beam)
        threshold = float(raw_threshold)
        if not .1 <= threshold <= .9:
            raise ValueError("Invalid voice threshold")
        return raw_model, raw_lang, beam, threshold

    def infer(self, op, headers, source, size, progress):
        raw_model, raw_lang, beam, threshold = self.validate(headers)
        decoder = self.select(raw_model, raw_lang, beam)
        if isinstance(decoder, FasterWhisper):
            import numpy as np
            chunks = []
            remaining = size
            while remaining > 0:
                part = source.read(min(remaining, 1024 * 1024))
                if not part:
                    raise ValueError("Incomplete WAV")
                chunks.append(part)
                remaining -= len(part)
            buf = b"".join(chunks)
            del chunks
            with wave.open(io.BytesIO(buf)) as f:
                if (f.getnchannels(), f.getframerate(), f.getsampwidth()) != (1, 16000, 2):
                    raise ValueError("Expected mono 16kHz PCM")
                nframes = f.getnframes()
                if not 0 < nframes <= 1810 * 16000:
                    raise ValueError("Invalid duration")
                pcm = f.readframes(nframes)
            del buf
            if len(pcm) != nframes * 2:
                raise ValueError("Truncated WAV frames")
            audio = np.frombuffer(pcm, dtype='<i2').astype(np.float32)
            del pcm
            audio *= np.float32(1.0 / 32768.0)
            segments, windows = decoder.decode_pcm(audio, nframes / 16000.0, threshold, progress)
            return dict(segments=segments, windows=windows)
        with tempfile.TemporaryDirectory(prefix="audio-") as root:
            wav = Path(root)/"audio.wav"
            with wav.open("xb") as audio:
                rest = size
                while rest:
                    part = source.read(min(rest, 1024*1024))
                    if not part:
                        raise ValueError("Incomplete WAV")
                    audio.write(part)
                    rest -= len(part)
            with wave.open(str(wav)) as f:
                if (f.getnchannels(), f.getframerate(), f.getsampwidth()) != (1, 16000, 2):
                    raise ValueError("Expected mono 16kHz PCM")
                if not 0 < f.getnframes() <= 1810*16000:
                    raise ValueError("Invalid duration")
            segments, windows = decoder.decode(wav, threshold, progress)
            return dict(segments=segments, windows=windows)
