"""Recognition regressions. Run with the offline Docker worker dependencies."""
import json
from pathlib import Path
import sys
import tempfile
import unittest
from contextlib import chdir
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'worker'))
import captions
import fusion
import job
import speech
import worker
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'ml'))
import recognizers
import numpy as np


# Fixture matching the Go recognition API. Integration tests use the server's defaults.
SETTINGS = dict(provider='whisper-cpp', model='builtin', language='ja', sensitivity='auto',
                reuseRegions=True, recoverGaps=True, screenGaps=True, fallbackTop=71, fallbackBottom=98, threshold=.40, beam=4, chunkSeconds=900, fps=5, confidence=.88,
                similarity=.72, tolerance=1.05, gapSeconds=60, minSamples=3, regions=3)
LIMITS = dict(timeoutMinutes=240, maxMinutes=240, threads=4, device='cpu')


class Recognition(unittest.TestCase):
    def test_recovery_is_bounded_and_keeps_primary_lines(self):
        cfg = dict(SETTINGS,chunkSeconds=30,gapSeconds=50)
        base = [captions.cue(1,4,'始めよう。'),captions.cue(100,101,'次の話です。')]
        original = [(1,4,'始めよう。'),(100,101,'次の話です。')]
        visits = list(speech.missing_windows(base,120,cfg))
        self.assertEqual(4,len(visits))
        self.assertTrue(all(4<a<b<100 and b-a<=30.001 for a,b in visits))
        self.assertTrue(all(x[1]==y[0] for x,y in zip(visits,visits[1:])))
        stats = {}
        with patch.object(worker,'report'), patch.object(speech,'_run',side_effect=[
                [(5,7,'こんにちは。')],[],[(54,54.1,'あ')],[(78,79,'また明日。')]]) as run:
            rows,tokens = speech.recover(base,original,120,None,cfg,stats)
        self.assertEqual(2, stats['recovered'])
        self.assertEqual(len(visits), run.call_count)
        self.assertTrue(all(c.kwargs['recovery'] for c in run.call_args_list))
        self.assertEqual(base,[r for r in rows if not r.get('recovered')])
        self.assertTrue(all(a['end']<=b['start'] for a,b in zip(rows,rows[1:])))
        self.assertFalse(any(r['checked'] for r in rows))
        self.assertEqual([1,5,78,100],[w[0] for w in tokens])
        self.assertEqual(2,len(base))
        self.assertEqual(2,len(original))
        with patch.object(speech,'_run') as run:
            speech.recover(base,original,120,None,dict(cfg,recoverGaps=False),{})
            speech.recover([],[],120,None,cfg,{})
            speech.recover(base,original,120,None,dict(cfg,gapSeconds=100),{})
            run.assert_not_called()

    def test_recovery_demands_confidence_and_fails_open(self):
        def segment(p):
            return dict(text='深い海',tokens=[dict(text='深い海',p=p)])
        self.assertEqual([],list(speech.credible([segment(.61)],True)))
        self.assertEqual([segment(.82)],list(speech.credible([segment(.82)],True)))
        rows = [captions.cue(0,1,'海です。')]
        stats = {}
        with patch.object(worker,'report'), patch.object(speech,'_run',side_effect=RuntimeError):
            self.assertEqual((rows,[]),speech.recover(rows,[],130,None,SETTINGS,stats))
        self.assertTrue(stats['recoveryFailed'])

    def test_ocr_gate_only_screens_speech_gaps(self):
        box = [0,.1,1,.3]
        cfg = dict(duration=45, settings=SETTINGS, threads=1, box=box,
                   bright=True,cached=[box])
        voice = [captions.cue(1,3,'元気です。')]
        def scans(_):
            for start in (1,12):
                yield box,start,start+2,np.zeros((72,640),np.uint8)
        with tempfile.TemporaryDirectory() as tmp, chdir(tmp), patch.object(worker,'report'), \
                patch.object(worker,'screens',side_effect=scans), patch('inference.OCR'), \
                patch.object(worker,'read_screen',return_value=([],[])) as read, \
                patch.object(worker,'text_gate',return_value=lambda gray:False) as gate:
            worker.recognize(cfg,voice,True)
            self.assertEqual(1,read.call_count)
            self.assertEqual(1,gate.call_count)
            read.reset_mock()
            gate.side_effect=RuntimeError
            worker.recognize(cfg,voice,True)
            self.assertEqual(2,read.call_count)
            read.reset_mock()
            gate.reset_mock()
            cfg['settings']=dict(SETTINGS,screenGaps=False)
            worker.recognize(cfg,voice,True)
            self.assertEqual(2,read.call_count)
            gate.assert_not_called()

    def test_loop_and_low_confidence_guard(self):
        words = [dict(text='晴れました。')]*2
        noise = [dict(text='繰り返した言葉')]*10
        quiet = dict(text='不明', tokens=[{'text':'不明','p':.18}])
        self.assertEqual(words, list(speech.credible(words+noise+[quiet])))

    def test_only_numeric_clock_records(self):
        line = b"whisper_vad: vad_segment_info: orig_start: 12.30, orig_end: 14.50, vad_start: 0.00, vad_end: 2.20"
        self.assertEqual(tuple(map(float,recognizers.WINDOW.search(line).groups())), (12.3,14.5,0.,2.2))
        self.assertIsNone(recognizers.WINDOW.search(b"whisper_vad: private detail"))

    def test_voice_clock_preserves_silence_and_word_order(self):
        windows = [(1, 3, 0, 2), (304, 306, 2.1, 4.1)]
        seg = dict(text='今日は。次の話です。', tokens=[
            dict(text='[_BEG_]'), dict(text='今日は', offsets={'from': 0, 'to': 1950}),
            dict(text='。', offsets={'from': 1950, 'to': 2000}),
            dict(text='次の話', offsets={'from': 2050, 'to': 3520}),
            dict(text='です。', offsets={'from': 3520, 'to': 4100})])
        words = speech.timed_tokens([seg], windows, 0, 0, 306)
        rows = speech.sentences(words, 306)
        self.assertEqual(['今日は。', '次の話です。'], [r['text'] for r in rows])
        self.assertLess(rows[0]['end'], 3.2)
        self.assertGreater(rows[1]['start'], 303.8)
        self.assertEqual(306, rows[1]['end'])
        self.assertFalse(any(row['checked'] for row in rows))
        self.assertEqual([], speech.timed_tokens([], [], 0, 0, 1))
        with self.assertRaises(ValueError):
            speech.timed_tokens([seg], [], 0, 0, 306)
        # Adjacent chunks own disjoint portions of their shared context.
        left = speech.timed_tokens([seg], windows, 0, 0, 304)
        right = speech.timed_tokens([seg], windows, 0, 304, 306)
        self.assertEqual(words, left+right)

    def test_new_sentence_at_a_long_join(self):
        windows = [(1,3,0,2),(91,93,2.1,4.1)]
        parts = [('そうです。',0,1300), ('私',1490,1540), ('は',1540,1680), ('元気です。',2160,3630)]
        seg = dict(text='そうです。私は元気です。', offsets={'from':1000,'to':93000}, tokens=[
            dict(text=t,offsets={'from':a,'to':b}) for t,a,b in parts])
        rows = speech.sentences(speech.timed_tokens([seg],windows,0,0,94),94)
        self.assertEqual(['そうです。','私は元気です。'],[r['text'] for r in rows])
        self.assertGreater(rows[1]['start'],90)

    def test_repeated_position(self):
        signs = [(i, 'お店の名前', .05, .15, .3, .20) for i in range(7)]
        self.assertFalse(worker.recurring_boxes(signs, SETTINGS))
        subtitles = [(i, s, .23, .82, .67, .88) for i,s in enumerate(
                     ['行ってきます', 'いいですね', 'また明日'])]
        box = worker.recurring_boxes(signs + subtitles, SETTINGS)[0]
        self.assertTrue(.75 < box[1] < .82 and .88 < box[3] < .94)
        self.assertTrue(box[0] < .23 and box[2] > .67)

    def test_conservative_fusion(self):
        cue = captions.cue
        a = cue(0, 5, '今日は同郷に行きます。')
        b = cue(6, 8, 'お元気ですか？')
        c = cue(12, 14, 'お昼ですね。')
        screen = [cue(.1, 1, '今日は', frame=.5, score=.99),
                  cue(1, 5, '東京に行きます', frame=2., score=.99),
                  cue(6, 8, 'お店の看板です', frame=7., score=.99),
                  cue(12, 14, 'お昼です', score=.50, frame=13.)]
        combined = fusion.combine([a,b,c], screen, SETTINGS)
        self.assertEqual(['今日は', '東京に行きます', b['text'], c['text']],
                         [row['text'] for row in combined])
        self.assertEqual(combined[0]['start'], a['start'])
        self.assertEqual(combined[1]['frame'], 2.)
        self.assertEqual('今日は同郷に行きます。', a['text'])
        self.assertTrue(fusion.sparse([a,b,c], 620))
        self.assertFalse(fusion.sparse([a,b,c], 14))
        self.assertIn('00:14 至 10:20', fusion.longest_gap([a,b,c], 620, 60))
        self.assertEqual('', fusion.longest_gap([a,b,c], 14, 60))

    def test_moving_and_multiline(self):
        def at(h, n):
            return [(i, f'問題は何ですか{i}', .1, h, .85, h+.05) for i in range(n)]
        sample = at(.06,5)+at(.79,4)+at(.86,4)
        boxes = worker.recurring_boxes(sample, SETTINGS)
        self.assertEqual(2, len(boxes))
        self.assertLess(boxes[0][1], .06)
        self.assertLess(boxes[1][1], .79)
        self.assertGreater(boxes[1][3], .91)
        self.assertEqual(1, len(worker.recurring_boxes(sample, dict(SETTINGS,regions=1))))
        self.assertFalse(worker.recurring_boxes(sample, dict(SETTINGS,minSamples=6)))
        times = list(worker.sample_times(43000, [], SETTINGS))
        self.assertLessEqual(len(times),54)
        self.assertGreater(max(times),42000)
        row = captions.cue(2,4,'こんにちは')
        a = dict(start=2,end=4,lines=['私のお店です'],scores=[.999],box=boxes[1])
        b = dict(start=2,end=4,lines=['こんにちは'],scores=[.94],box=boxes[0])
        self.assertEqual([b],worker.select_groups([a,b],[row],SETTINGS))
        self.assertEqual(boxes[0],captions.align([b],[],5)[0]['box'])

    def test_four_line_paged_subtitles_merge_and_win(self):
        # 4 stacked subtitle lines (e.g. a Japanese podcast page) must merge
        # transitively into a single box without splitting the 4th line out,
        # while keeping an unrelated mid-screen heading separate.
        def line_samples(y, h, prefix):
            return [(i, f'{prefix}の日本語字幕{i}', .05, y, .92, y + h) for i in range(5)]
        four_lines = (
            line_samples(.73, .045, '一行目') +
            line_samples(.79, .045, '二行目') +
            line_samples(.85, .045, '三行目') +
            line_samples(.91, .045, '四行目')
        )
        mid_card = line_samples(.42, .05, '見出し')
        boxes = worker.recurring_boxes(four_lines + mid_card, SETTINGS)
        self.assertEqual(2, len(boxes))
        bottom_box = max(boxes, key=lambda b: b[3])
        self.assertLess(bottom_box[1], .73)
        self.assertGreater(bottom_box[3], .955)

        # In select_groups, a full 4-line spoken page must beat both a 1-line
        # stub over the same 16s window and a brief transient popup.
        cues = [
            captions.cue(0.0, 4.0, 'はい皆さんこんにちは。'),
            captions.cue(4.0, 8.0, '今日は日本語の勉強について話します。'),
            captions.cue(8.0, 12.0, '無理なく続けることが大切です。'),
            captions.cue(12.0, 16.0, '勉強を続けるためのアドバイスをします。'),
        ]
        full_page = dict(
            start=0.0, end=16.0,
            lines=['はい、皆さんこんにちは。', '今日は日本語の勉強について話します。',
                   '無理なく続けることが大切です。', '勉強を続けるためのアドバイスをします。'],
            scores=[.99, .98, .99, .99], box=bottom_box, frame=8.0,
        )
        stub = dict(
            start=0.0, end=16.0,
            lines=['勉強を続けるためのアドバイスをします。'],
            scores=[.9999], box=[0, .89, .97, .98], frame=8.0,
        )
        popup = dict(
            start=6.0, end=6.5,
            lines=['ポイント'],
            scores=[.9999], box=[.1, .4, .8, .5], frame=6.25,
        )
        picked = worker.select_groups([stub, full_page, popup], cues, SETTINGS)
        self.assertEqual([full_page], picked)

        # Align + combine replaces all 4 auto-caption cues with OCR wording.
        tokens = [(c['start'], c['end'], c['text']) for c in cues]
        aligned = captions.align(picked, tokens, 20.0)
        self.assertEqual(4, len(aligned))
        fused = fusion.combine(cues, aligned, SETTINGS)
        self.assertEqual(4, len(fused))
        self.assertTrue(all('frame' in r for r in fused))
        self.assertEqual('はい、皆さんこんにちは。', fused[0]['text'])

    def test_gap_evidence_and_thresholds(self):
        a = captions.cue(1, 2, 'おはようございます。')
        def row(i, text, score=.98):
            return captions.cue(i,i+1,text,frame=i+.5,score=score,box=[0,.2,.8,.4])
        screens = [row(1,'おはようございます'),row(3,'調子はどうですか'),
                   row(5,'低いスコアです',.8),row(40,'離れた看板です')]
        both = fusion.combine([a],screens,SETTINGS)
        self.assertEqual([screens[0],screens[1]], both)
        self.assertEqual([a],fusion.combine([a],screens,dict(SETTINGS,confidence=1)))
        self.assertEqual('',fusion.longest_gap([a],50,60))
        self.assertIn('00:02',fusion.longest_gap([a],50,10))
        self.assertEqual([a],fusion.combine([a], [row(1.3,'おはようございます')], dict(SETTINGS,tolerance=.2)))
        self.assertTrue(all(not r['checked'] for r in both))

    def test_recovered_caption_trims_only_padding(self):
        rows = [captions.cue(1,2,'おはようございます。'), captions.cue(4.9,6,'今日は晴れです。')]
        screens = [captions.cue(i,j,v,frame=(i+j)/2,score=.98,box=[.1,.2,.9,.4])
                   for i,j,v in [(1,2,'おはようございます'),(2,5,'調子はどうですか'),(5,6,'今日は晴れです')]]
        result = fusion.combine(rows,screens,SETTINGS)
        self.assertEqual([(1,2),(2,4.9),(4.9,6)],[(r['start'],r['end']) for r in result])
        screens[1]['end'] = 5.5
        self.assertEqual(2,len(fusion.combine(rows,screens,SETTINGS)))

    def test_held_caption(self):
        row = captions.cue(1, 2, 'おはようございます。')
        held = captions.cue(.8, 5, 'おはようございます', frame=3., score=.96, box=[0,.1,1,.3])
        result = fusion.combine([row], [held], SETTINGS)
        self.assertEqual((1,2,3.), (result[0]['start'],result[0]['end'],result[0]['frame']))
        later = captions.cue(3,4,'また明日。')
        self.assertEqual([row,later], fusion.combine([row,later],[held], SETTINGS))

    def test_adaptation_and_language(self):
        self.assertTrue(job.matches('jpn','ja') and job.matches('zh-Hant','zh'))
        self.assertFalse(job.matches('ja','auto') or job.matches('eng','ja'))
        self.assertEqual((.4,1.),speech.sensitivity(np.zeros(4),.4))
        self.assertGreater(speech.sensitivity(np.full(300,-28.),.4)[0],.4)
        threshold, gain = speech.sensitivity(np.array([-63.,-41.]*100),.4)
        self.assertLess(threshold,.4)
        self.assertGreater(gain,1)
        for fake in ('../model','/tmp/model','https://site.invalid/file','name with spaces'):
            with self.assertRaises(ValueError):
                recognizers.model_path(dict(SETTINGS,model=fake))

    def test_waveform_reduction(self):
        with tempfile.TemporaryDirectory() as temp:
            f = Path(temp)/'levels'
            for n in (0,5,41,100003):
                v = np.arange(n,dtype='<i2')
                f.write_bytes(v.tobytes())
                peaks = worker.make_peaks(f)
                self.assertEqual((n+39)//40,len(peaks))
                self.assertTrue(all(1 <= x <= 100 for x in peaks))

    def process(self, mode, audio=True, manual=False, fail=False, language='ja'):
        cfg = dict(duration=240., size=[640,360], audio=audio)
        spoken = [captions.cue(5, 7, 'お昼ですね。'), captions.cue(180, 182, '帰りましょう。')]
        def screen(*args, **kw):
            worker.save("screens.json", [dict(start=5.,end=7.,lines=['お昼ですね'],scores=[.99])])
        with tempfile.TemporaryDirectory() as tmp, chdir(tmp), \
             patch.object(job, 'probe', return_value=(cfg, 'h264', 'aac', [])), \
             patch.object(worker, 'recognize', side_effect=screen) as ocr, \
             patch.object(speech, 'transcribe', return_value=(spoken, []),
                          side_effect=OSError('sensitive') if fail else None) as asr:
            if manual:
                Path('manual.srt').write_text('1\n00:00:01,000 --> 00:00:02,000\n原稿です。\n')
            job.run(dict(mode=mode, settings=dict(SETTINGS, language=language), limits=LIMITS, ocr=True, prepared=True, hasTracks=False, ext='.mp4',
                         box=[0,.7,1,.98], bright=True), lambda _: None)
            return json.loads(Path('result.json').read_text()), asr.called, ocr.call_args

    def test_automatic_priority_and_explicit_modes(self):
        result, ran, scan = self.process('auto', manual=True)
        self.assertEqual(result['tracks'][0]['name'], '导入字幕')
        self.assertFalse(ran or scan)
        result, ran, scan = self.process('auto')
        self.assertTrue(ran and scan.kwargs['auto'])
        self.assertEqual(['语音识别','语音＋画面'], [t['name'] for t in result['tracks']])
        self.assertEqual('帰りましょう。', result['tracks'][-1]['rows'][-1]['text'])
        self.assertTrue(result['sparse'])
        result, ran, scan = self.process('combined', manual=True)
        self.assertTrue(ran and scan.kwargs['auto'])
        self.assertEqual(3, len(result['tracks']))
        result, ran, scan = self.process('speech', manual=True)
        self.assertTrue(ran)
        self.assertFalse(scan)
        self.assertEqual(['导入字幕', '语音识别'], [t['name'] for t in result['tracks']])
        result, ran, scan = self.process('speech', fail=True)
        self.assertFalse(scan)
        self.assertTrue(result['needsReview'])
        _, ran, scan = self.process('speech',language='en')
        self.assertTrue(ran)
        self.assertFalse(scan)
        _, ran, scan = self.process('track')
        self.assertFalse(ran or scan)
        _, ran, scan = self.process('ocr')
        self.assertFalse(ran or scan.kwargs['auto'])

    def test_fallback_preserves_ocr(self):
        result, ran, _ = self.process('auto', audio=False)
        self.assertFalse(ran)
        self.assertEqual(result['tracks'][0]['name'], '画面识别')
        result, ran, _ = self.process('auto', fail=True)
        self.assertEqual('failed', result['speech'])
        self.assertNotIn('sensitive', json.dumps(result))
        self.assertEqual(result['tracks'][0]['name'], '画面识别')

    def test_opening_quote_and_long_gap_formatting(self):
        windows = [(1, 3, 0, 2), (5, 7, 2.5, 4.5)]
        seg = dict(text='そうです。「始めよう」', tokens=[
            dict(text='そうです。', offsets={'from': 0, 'to': 1800}),
            dict(text='「', offsets={'from': 2500, 'to': 2600}),
            dict(text='始めよう」', offsets={'from': 2600, 'to': 4300}),
        ])
        rows = speech.sentences(speech.timed_tokens([seg], windows, 0, 0, 10), 10)
        self.assertEqual(['そうです。', '「始めよう」'], [r['text'] for r in rows])
        self.assertIn('01:05:00', fusion.longest_gap([captions.cue(0, 10, 'あ')], 3900, 60))
        srt = "1\n00:00:03,000 --> 00:00:05,000\nはい\n \n2\n00:00:01,000 --> 00:00:02,000\nはい\n"
        parsed = captions.timed_text(srt, 10)
        self.assertEqual(2, len(parsed))
        self.assertTrue(all(r['start'] < r['end'] for r in parsed))


if __name__ == '__main__':
    unittest.main()
