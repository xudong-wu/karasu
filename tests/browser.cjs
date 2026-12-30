'use strict';
// Run inside tests/browser/Dockerfile. Processes and the browser profile are
// disposable. The simulated model listens only on a random loopback port.
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs/promises');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const {spawn} = require('node:child_process');
const {once} = require('node:events');
const {setTimeout: delay} = require('node:timers/promises');
const {chromium} = require('playwright-core');

async function listen(server) {
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return 'http://127.0.0.1:' + server.address().port;
}

async function startReader(binary, dir, extra={}) {
  const portHolder = http.createServer();
  const url = await listen(portHolder);
  const port = portHolder.address().port;
  await new Promise(resolve => portHolder.close(resolve));
  const env = {HOME: dir, PATH: process.env.PATH, LANG: 'C.UTF-8', ...extra};
  env.KARASU_INTEGRATED = '1';
  env.KARASU_INBOX = path.join(dir,'incoming');
  env.KARASU_PROCESSED = path.join(dir,'processed');
  const child = spawn(binary, ['-port', String(port), '-data', dir], {env, stdio: ['ignore', 'ignore', 'pipe']});
  let stderr = '';
  child.stderr.on('data', chunk => { if (stderr.length < 4096) stderr += chunk.toString(); });
  const closed = once(child, 'close');
  const stop = async () => {
    if (child.exitCode === null) child.kill('SIGTERM');
    await closed;
  };
  try {
    for (let n = 0; n < 80; n++) {
      if (child.exitCode !== null) throw Error('Server stopped during startup: ' + stderr.trim());
      const ready = await fetch(url+'/healthz', {signal: AbortSignal.timeout(500)}).catch(() => null);
      if (ready?.ok && (await ready.json()).ready) return {url, stop};
      await delay(50);
    }
    throw Error('Reader did not become ready');
  } catch (error) {
    await stop();
    throw error;
  }
}

async function checkBrowser(browser, url, modelURL, calls, secret, dir) {
  const ctx = await browser.newContext({viewport: {width: 1350, height: 890}});
  const failures = [];
  await ctx.route('**/*', route => {
    if (route.request().url().startsWith(url + '/')) return route.continue();
    failures.push('Browser attempted to load a non-local resource');
    return route.abort();
  });
  ctx.on('page', tab => tab.on('pageerror', err => failures.push(err.message)));
  ctx.setDefaultTimeout(6000);
  const page = await ctx.newPage();
  const visible = selector => page.locator(selector).waitFor();
  const click = selector => page.locator(selector).click();
  const prefs = () => page.evaluate(async () => (await fetch('/api/tutor/settings')).json());
  const section = async name => {
    await click('nav a[href="#' + name + '"]');
    await visible('[data-panel="' + name + '"]');
  };
  const answered = n => page.waitForFunction(count =>
    document.querySelectorAll('.answerActions').length === count && document.querySelector('#askStop').hidden, n);
  const saved = () => page.waitForSelector('#profilesDlg', {state: 'hidden'});
  const secure = async () => {
    const state = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, document.body.innerHTML]));
    assert(!state.includes(secret), 'key retained in DOM or browser storage');
    assert(await page.evaluate(() => !document.querySelector('#providerKey')?.value), 'key retained in closed editor');
    assert(!JSON.stringify(await prefs()).includes(secret), 'key returned by settings API');
  };
  async function checkWidth(label) {
    const bad = await page.evaluate(() => {
      const regions = [document.documentElement,
        ...document.querySelectorAll('nav, .nav, .paper, .paperHeader, .paperFoot, .setting, .group, dialog[open], #tutorScroll')];
      return regions.filter(node => node.clientWidth && node.scrollWidth > node.clientWidth + 2)
        .map(node => [node.id || node.className || node.nodeName, node.clientWidth, node.scrollWidth]);
    });
    assert.deepEqual(bad, [], label + ' overflow ' + JSON.stringify(bad));
  }
  async function savePreference(change) {
    const response = page.waitForResponse(r => r.url().endsWith('/api/tutor/settings') && r.request().method() === 'POST');
    await change();
    assert.equal((await response).status(), 200);
    await visible('#profileLang:enabled');
  }
  const add = async (label, name, key) => {
    await click('#addModel');
    await page.selectOption('#providerType', 'chat');
    await page.fill('#profileName', label);
    await page.fill('#providerBase', modelURL + '/v1');
    await page.fill('#providerId', name);
    if (key) await page.fill('#providerKey', key);
    await click('#saveProfile');
    await saved();
  };

  await page.goto(url);
  await visible('#empty');
  assert.equal(await page.locator('#providerKey, #modelForm, #readerModel').count(), 0);
  await click('#demo');
  await visible('#row-1 .jp');
  await click('#row-1 .stamp');
  await page.fill('#find', '休んで');
  await page.locator('#find').blur();
  await page.evaluate(() => {
    const text = document.querySelector('#row-1 .jp').firstChild;
    const index = text.data.indexOf('休んで');
    const range = document.createRange();
    range.setStart(text, index);
    range.setEnd(text, index + 3);
    getSelection().removeAllRanges();
    getSelection().addRange(range);
  });
  await page.keyboard.press('a');
  await visible('#tutorFix');
  assert.equal(await page.textContent('#sourceSentence mark'), '休んで');
  assert.equal(calls.length, 0);
  await click('#tutorFix');
  await visible('#profiles .modelEmpty');
  assert(page.url().endsWith('/settings#models'));
  await add('First', 'one', secret);
  await visible('.providerRow .current');
  await secure();
  await click('button[aria-label="测试连接 · First"]');
  await visible('#connectionStatus.ok');
  assert.equal(calls.length, 1);
  assert(!JSON.stringify(calls[0]).includes('休んで'));
  await add('Second', 'two');
  const first = await prefs();
  assert.equal(first.profiles.length, 2);
  const [main, second] = first.profiles;
  assert.equal(first.active, main.id);
  assert.equal(first.language, 'zh-CN');
  await section('tutor');
  await savePreference(() => page.selectOption('#comparisonProfile', second.id));
  await savePreference(() => page.selectOption('#profileLang', 'en'));
  await savePreference(() => click('#profileNearby'));
  await section('reader');
  await click('#typeChoice [data-choice=serif]');
  await click('#spacingChoice [data-choice=relaxed]');
  await page.locator('#size').press('ArrowRight');
  assert.equal(await page.textContent('#fontValue'), '20 px');
  await section('anki');
  await visible('#autoAudio');
  await click('#autoAudio');
  assert.equal(await page.isChecked('#autoAudio'), false);
  await click('#returnReader');
  await visible('#tutorFix');
  assert.equal(await page.textContent('#sourceSentence mark'), '休んで');
  assert.equal(await page.inputValue('#tutorLang'), 'en');
  assert.equal(await page.inputValue('#tutorModel'), main.id);
  assert.equal(await page.inputValue('#find'), '休んで');
  assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector('.jp')).fontSize), '20px');
  assert.equal(await page.evaluate(() => document.documentElement.dataset.font), 'serif');
  assert.equal(calls.length, 1, 'returning to the reader must not start a paid request');
  await click('#tutorFix');
  await answered(1);
  assert.equal(calls.length, 2);
  assert.match(calls[1].messages[1].content, /"selection":"休んで"/);
  assert.match(calls[1].messages[1].content, /よく歩いたね/);
  await page.fill('#tutorQuestion', 'Why this form?');
  await page.press('#tutorQuestion', 'Enter');
  await answered(2);
  assert.deepEqual(calls[2].messages.slice(0,2), calls[1].messages);
  assert.equal(calls[2].messages.at(-1).content, 'Why this form?');
  await click('#configureTutor');
  await visible('#profiles .current');
  await click('#returnReader');
  await answered(2);
  assert.equal(calls.length, 3, 'previous conversation was resent');
  await click('#askSecond');
  await answered(1);
  assert.equal(calls[3].model, 'two');
  assert.equal(calls[3].messages.length, 2);
  await click('#tutorDlg .close');
  await page.keyboard.press('Shift+?');
  await visible('[data-panel="guide"]');
  console.log('PASS  first model, restored phrase, preferences, follow-up, independent comparison and shortcut');

  // A second tab edits a stale form. Its key must never override the new preferences.
  const other = await ctx.newPage();
  await other.goto(url + '/settings#models');
  await other.locator('button[aria-label="编辑 · First"]').click();
  assert.equal(await other.inputValue('#providerKey'), '');
  await other.fill('#providerKey', 'discard-this-value');
  await section('tutor');
  await savePreference(() => page.selectOption('#profileLang', 'zh-CN'));
  await other.click('#saveProfile');
  await other.locator('#settingsError').waitFor();
  assert.match(await other.textContent('#settingsError'), /其他窗口/);
  assert.equal(await other.inputValue('#providerKey'), '');
  assert.equal((await prefs()).language, 'zh-CN');
  await other.close();
  await section('models');
  await click('button[aria-label="测试连接 · First"]');
  await visible('#connectionStatus.ok');
  await secure();
  await section('privacy');
  page.once('dialog', d => d.accept());
  await click('#clearHistory');
  assert(await page.isDisabled('#clearHistory'));
  await section('anki');
  assert.equal(await page.isChecked('#autoAudio'), false);
  console.log('PASS  stale settings conflict, credential isolation and local history removal');

  for (const width of [320, 390, 540, 768, 1024, 1280]) {
    await page.setViewportSize({width, height: 790});
    for (const name of ['reader', 'tutor', 'models', 'anki', 'privacy', 'guide']) {
      await section(name);
      await checkWidth(name + ' ' + width);
      if (name === 'models') {
        await click('button[aria-label="编辑 · Second"]');
        await checkWidth('edit ' + width);
        await click('#cancelModel');
      }
    }
  }
  await section('models');
  await click('button[aria-label="编辑 · Second"]');
  page.once('dialog', d => d.accept());
  await click('#deleteProfile');
  await saved();
  assert.equal((await prefs()).second, '');
  assert.equal((await prefs()).active, main.id);
  await click('#returnReader');
  await visible('#row-1.active');
  for (const width of [320, 390, 768, 1024, 1280]) {
    await page.setViewportSize({width, height: 790});
    await checkWidth('reader ' + width);
  }
  await secure();
  assert.deepEqual(failures, []);
  console.log('PASS  model removal and layout at six viewport widths');

  const inbox = path.join(dir, 'incoming');
  const processed = path.join(dir, 'processed');
  const lesson = new URL(page.url()).hash.slice(1);
  const item = '#shelf [data-id="'+lesson+'"]';
  const tab = name => click('#libraryTabs [data-view="'+name+'"]');
  const confirm = async () => {
    await click('#confirmChange');
    await page.locator('#manageDlg').waitFor({state: 'hidden'});
  };
  await fs.writeFile(path.join(inbox, 'incorrect.srt'), 'invalid');
  await fs.writeFile(path.join(inbox, '雨の日.srt'), await fs.readFile(path.join(__dirname,'..','web/static/sample.srt')));
  await click('#library');
  await visible(item);
  await click(item+' .renameLesson');
  await page.fill('#renameTitle', '  Episode 01 · 帰り道  ');
  await confirm();
  assert.equal(await page.textContent('#title'), 'Episode 01 · 帰り道');
  assert.equal(new URL(page.url()).hash, '#'+lesson);
  assert.equal(JSON.parse(await fs.readFile(path.join(processed,lesson,'meta.json'))).title, 'Episode 01 · 帰り道');
  const downloadEvent=page.waitForEvent('download');
  await click(item+' .original');
  const original=await downloadEvent;
  assert.equal(original.suggestedFilename(),'Episode 01 · 帰り道.srt');
  assert.deepEqual(await fs.readFile(await original.path()),await fs.readFile(path.join(__dirname,'..','web/static/sample.srt')));
  assert.match(await page.locator(item+' small').innerText(),/ [KM]?B$/);
  await tab('inbox');
  await visible('#folderPaths dd:first-of-type code');
  assert.equal(await page.locator('#folderPaths code').count(),2);
  assert((await page.textContent('#folderPaths')).includes('~/incoming'));
  await page.locator('#shelf small.error').waitFor({timeout:16000});
  assert.equal(await fs.readFile(path.join(inbox,'incorrect.srt'),'utf8'),'invalid');
  await click('#scanInbox');
  for(const width of [320,390,540,768,1024,1280]){
    await page.setViewportSize({width,height:790});
    for(const view of ['lessons','trash','inbox']){
      await tab(view);
      await checkWidth(view+' '+width);
    }
  }
  await tab('lessons');
  await page.fill('#shelfSearch','雨の日');
  await page.waitForFunction(()=>document.querySelectorAll('#shelf .shelfItem').length===1 && document.querySelector('#shelf .itemCopy strong').textContent==='雨の日');
  await page.fill('#shelfSearch','');
  await click(item+' .removeLesson');
  await click('#cancelChange');
  await visible(item);
  await click(item+' .removeLesson');
  await confirm();
  await page.locator(item).waitFor({state:'hidden'});
  assert.equal((await fs.stat(path.join(processed,'.trash',lesson))).isDirectory(),true);
  await tab('trash');
  await click(item+' .restoreLesson');
  await confirm();
  await page.locator(item).waitFor({state:'hidden'});
  await tab('lessons');
  await click(item+' .itemInfo');
  await visible('#row-1.active');
  assert.equal(new URL(page.url()).hash, '#'+lesson);
  await click('#library');
  await click(item+' .removeLesson');
  await confirm();
  await page.locator(item).waitFor({state:'hidden'});
  await tab('trash');
  await click(item+' .removeLesson');
  await confirm();
  await page.locator(item).waitFor({state:'hidden'});
  await assert.rejects(fs.stat(path.join(processed,'.trash',lesson)),{code:'ENOENT'});
  await click('#libraryDlg .close');
  await page.waitForFunction(()=>document.getElementById('title').textContent==='雨の日');
  await page.goto(url+'/#inbox');
  await visible('#libraryDlg[open] #inboxInfo');
  await visible('#folderPaths dd:first-of-type code');
  assert.deepEqual(failures, []);
  console.log('PASS  watched folders, failed input retention, responsive library, rename, trash, restore and purge');
}

async function checkRoutes(browser, binary, dir, endpoint, secret) {
  const work=path.join(dir,'routes');
  await fs.mkdir(work,{mode:0o700});
  const reader=await startReader(binary, work, {
    KARASU_SPEECH_URL:endpoint, KARASU_SPEECH_MODEL:'private-audio',
    KARASU_SPEECH_API_KEY:secret, KARASU_SPEECH_MAX_REQUESTS:'23',
    KARASU_OCR_URL:endpoint, KARASU_OCR_MODEL:'private-vision', KARASU_OCR_MAX_REQUESTS:'91'
  });
  const ctx=await browser.newContext({viewport:{width:375,height:820}});
  try {
    const page=await ctx.newPage();
    const errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    page.setDefaultTimeout(6000);
    await page.goto(reader.url+'/settings#recognition');
    await page.waitForSelector('#recognitionForm');
    assert.match(await page.textContent('#recognitionNote'),/音频片段.*23.*字幕截图.*91/);
    assert.match(await page.textContent('#ocrEngine'),/外部/);
    assert.ok(await page.isDisabled('#speechModel'));
    await page.click('#recognitionAdvanced summary');
    for(const id of ['#screenGaps','#recoverGaps','#pref-beam','#pref-threshold'])assert.ok(await page.isHidden(id));
    await page.selectOption('#speechLanguage','en');
    await page.click('#saveRecognition');
    await page.waitForFunction(()=>document.querySelector('#recognitionResult').textContent.includes('已保存'));
    assert.ok(await page.isDisabled('#speechModel'));
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
    for(const value of [secret,'private-audio','private-vision',endpoint])assert.ok(!(await page.content()).includes(value));
    await page.goto(reader.url+'/');
    await page.click('#bring');
    await page.waitForSelector('#importNote.external');
    for(const [mode,audio,frames] of [['auto',true,false],['speech',true,false],['ocr',false,true],['combined',true,true],['track',false,false]]){
      await page.selectOption('#modeBox select',mode);
      const note=await page.textContent('#importNote');
      assert.equal(note.includes('音频片段'),audio);
      assert.equal(note.includes('视频帧'),frames);
    }
    await page.click('#types [data-type="subtitles"]');
    assert.ok(!(await page.textContent('#importNote')).includes('外部'));
    assert.deepEqual(errors,[]);
    console.log('PASS  independent external settings, disabled controls, redaction, mobile layout and per-mode disclosures');
  } finally {
    await ctx.close();
    await reader.stop();
  }
}

async function main() {
  const binary = path.resolve(process.env.KARASU_BIN || './karasu');
  await fs.access(binary, require('node:fs').constants.X_OK);
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'karasu-browser-'));
  const key = crypto.randomBytes(24).toString('hex');
  const calls = [];
  const model = http.createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const data = JSON.parse(body);
    const authorized = data.model === 'one' ? req.headers.authorization === 'Bearer '+key : !req.headers.authorization;
    if (req.url !== '/v1/chat/completions' || !authorized || body.includes(key)) {
      res.writeHead(401); res.end(); return;
    }
    calls.push(data);
    res.writeHead(200, {'Content-Type': 'text/event-stream'});
    for (const content of ['Context', ' kept.']) {
      res.write('data: ' + JSON.stringify({choices: [{delta: {content}}]}) + '\n\n');
    }
    res.end('data: [DONE]\n\n');
  });
  let browser, reader;
  try {
    const modelURL = await listen(model);
    reader = await startReader(binary, dir);
    browser = await chromium.launch({
      executablePath: process.env.CHROMIUM || '/usr/bin/chromium', headless: true,
      args: ['--disable-background-networking', '--disable-sync', '--no-proxy-server',
        '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
    });
    await checkBrowser(browser, reader.url, modelURL, calls, key, dir);
    const before=calls.length;
    await checkRoutes(browser,binary,dir,modelURL,key);
    assert.equal(calls.length,before);
    assert.equal((await fs.stat(path.join(dir, 'tutor.json'))).mode & 0o777, 0o600);
  } finally {
    try { await browser?.close(); } catch {}
    try { await reader?.stop(); } catch {}
    try { model.close(); } catch {}
    await fs.rm(dir, {recursive: true, force: true});
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
