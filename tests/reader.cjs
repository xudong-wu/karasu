'use strict';
// Point only at a loopback service seeded by operations.py. Uses a fresh
// profile, never the user's extension state, Anki collection or model key.
const assert=require('node:assert/strict');
const {chromium}=require('playwright-core');
const path=require('node:path');

async function main(){
  const port=Number(process.argv[2]);
  assert(Number.isInteger(port)&&port>1024&&port<65536);
  const origin='http://127.0.0.1:'+port;
  const browser=await chromium.launch({
    headless:true,
    executablePath:process.env.CHROMIUM||undefined,
    args:['--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
  });
  try{
    const context=await browser.newContext({viewport:{width:1280,height:900}});
    const page=await context.newPage();
    page.setDefaultTimeout(12000);
    const errors=[], unbounded=[];
    page.on('pageerror',e=>errors.push(e.message));
    page.on('request',r=>{
      if(r.method()==='GET'&&['/api/library','/api/trash'].includes(new URL(r.url()).pathname))unbounded.push(r.url());
    });
    const shot=async(name)=>{
      if(process.env.KARASU_SCREENSHOTS)await page.screenshot({path:path.join(process.env.KARASU_SCREENSHOTS,name+'.png')});
    };
    const fit=async()=>assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
    await page.goto(origin+'/');
    const fixture=await page.evaluate(()=>api('/api/shelf?q=page-00'));
    assert.equal(fixture.total,1,'Expected the operations.py test project');
    assert.equal(fixture.lessons,65);
    const id=fixture.items[0].id;
    await page.goto(origin+'/settings#recognition');
    await page.waitForSelector('#recognitionForm');
    await page.waitForSelector('#speechModel option',{state:'attached'});
    assert.equal(await page.locator('#recognitionFields input').count(),await page.evaluate(async()=>(await api('/api/recognition/settings')).ranges.length));
    assert.equal(await page.locator('#speechLanguage').inputValue(),'ja');
    await shot('settings');
    await page.click('#recognitionAdvanced summary');
    for(const id of ['#screenGaps','#recoverGaps','#reuseRegions']){
      assert.ok(await page.isChecked(id));
      await page.uncheck(id);
    }
    await page.fill('#pref-fps','7');
    await page.selectOption('#sensitivity','fixed');
    await page.click('#saveRecognition');
    await page.waitForFunction(()=>document.getElementById('recognitionResult').textContent.includes('已保存'));
    await page.reload();
    await page.waitForFunction(()=>document.getElementById('pref-fps')?.value==='7');
    assert.equal(await page.locator('#sensitivity').inputValue(),'fixed');
    for(const id of ['#screenGaps','#recoverGaps','#reuseRegions'])assert.ok(!await page.isChecked(id));
    await page.setViewportSize({width:375,height:812});
    await fit();
    await shot('settings-mobile');
    await page.click('#resetRecognition');
    for(const id of ['#screenGaps','#recoverGaps','#reuseRegions'])assert.ok(await page.isChecked(id));
    await page.click('#saveRecognition');
    await page.waitForFunction(()=>document.getElementById('recognitionResult').textContent.includes('已保存'));
    await page.goto(origin+'/#'+id);
    await page.waitForFunction(()=>document.getElementById('title').textContent==='page-00');
    await page.click('#library');
    await page.waitForSelector('#shelfNext:enabled');
    await fit();
    await shot('shelf-mobile');
    await page.click('#shelfNext');
    await page.waitForFunction(()=>document.getElementById('shelfPage').textContent==='2 / 3');
    await page.click('#shelfNext');
    await page.waitForSelector('#shelf .current');
    assert.equal(await page.locator('#shelf .shelfItem').count(),5);
    await page.fill('#shelfSearch','page-04');
    await page.waitForFunction(()=>document.querySelectorAll('#shelf .shelfItem').length===1);
    assert.equal(await page.locator('#shelf .itemCopy strong').textContent(),'page-04');
    await page.setViewportSize({width:1280,height:900});
    await page.fill('#shelfSearch','');
    await page.waitForSelector('#shelfNext:enabled');
    await fit();
    await shot('shelf');
    await page.click('#libraryTabs [data-view=trash]');
    await page.waitForSelector('#trashInfo');
    await page.click('#libraryTabs [data-view=lessons]');
    await page.waitForSelector('#shelfNext:enabled');
    await page.keyboard.press('Escape');
    assert.equal(await page.locator('#title').textContent(),'page-00');
    assert.deepEqual(unbounded,[]);
    assert.deepEqual(errors,[]);
    console.log('PASS fresh Chromium, settings persistence + reset, mobile width, deep link, search, paging, tabs, no unbounded list requests');
    await context.close();
  }finally{await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1});
