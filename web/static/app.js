'use strict';
const video=$('video'), list=$('lines'), clip=$('preview');
const nowEl=$('now'), posEl=$('position'), waveEl=$('wave'), waveCtx=waveEl.getContext('2d');
const findEl=$('find'), countEl=$('count'), clipbarEl=$('clipbar');
let book=null, rowEls=[], current=-1, filter='all', mode='all', loop=false, follow=true, loadSeq=0, pollTimer, toastTimer;
let pre,post;
let notes=[], ankiMode='attach', editing=-1, box=[], rectStart=null, freeze=false, dialogTarget=null;
let importSeq=0, importAbort=null, auditionRaf=0;
let proofreadProfiles=[], proofreadAbort=null, proofreadOpenSeq=0, pendingReload=null;
let lastMarkSaved=0, pendingMarkId=null, pendingMarkVal=null;
let lastNowText='', lastPosPct='', visibleCount=0, findTimer=0;
let waveW=0, waveH=0, waveDpr=1, waveKey='', waveBars=null, wavePlayedIdx=-2;
let cropCache=null, cropRaf=0;
const row=()=>book?.rows[current];
const lessonPath=()=>'/api/'+book.id;
const isBusy=()=>book?.state==='working';
const bound=(x,a,b)=>Math.min(b,Math.max(a,x));
const num=n=>String(n).padStart(2,'0');
function time(t,ms=false){
  t=Math.max(0,Number(t)||0); const units=Math.floor(t*100+.0001);
  return (t>=3600?num(Math.floor(t/3600))+':':'')+num(Math.floor(t/60)%60)+':'+num(Math.floor(t)%60)+(ms?'.'+num(units%100):'');
}
function toast(msg){
  const open=[...document.querySelectorAll('dialog[open]')];
  const dlg=open.at(-1);
  if(dlg&&dlg.id!=='tutorDlg'&&dlg.id!=='libraryDlg'){
    dlg.querySelector('.dialogMsg')?.remove();
    const el=make('div','dialogMsg',msg);
    el.setAttribute('role','alert');
    dlg.append(el);return;
  }
  $('toast').textContent=msg;$('toast').hidden=false;
  clearTimeout(toastTimer);
  toastTimer=setTimeout(()=>$('toast').hidden=true,3300);
}
function on(id,callback,ev='click'){
  $(id).addEventListener(ev,e=>Promise.resolve().then(()=>callback(e)).catch(e=>toast(e.message)));
}
function openDlg(id){
  pause();$('toast').hidden=true;
  const dlg=$(id);
  dlg.querySelector('.dialogMsg')?.remove();
  dlg.showModal();
}
for(const d of document.querySelectorAll('dialog')){
  const btn=make('button','close');btn.title='关闭';btn.setAttribute('aria-label','关闭');setIcon(btn,'close');
  d.querySelector('.head').append(btn);
  btn.onclick=()=>d.close();
  d.querySelectorAll('[data-close]').forEach(b=>b.onclick=()=>d.close());
  let downOnBackdrop=false;
  d.addEventListener('pointerdown',e=>{
    if(e.target!==d){downOnBackdrop=false;return}
    const r=d.getBoundingClientRect();
    downOnBackdrop=e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom;
  });
  d.addEventListener('click',e=>{
    const hit=downOnBackdrop&&e.target===d;
    downOnBackdrop=false;
    if(!hit)return;
    const r=d.getBoundingClientRect();
    if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)d.close();
  });
  d.addEventListener('close',()=>{
    clip.pause();pause();
    if(pendingReload&&!openDialog()){
      const reloadId=pendingReload;pendingReload=null;
      if(book?.id===reloadId)load(reloadId,book.playable?video.currentTime:row()?.start??null).catch(e=>toast(e.message));
    }
  });
}
function pick(group,button){
  $(group).querySelectorAll('button').forEach(el=>{
    const selected=el===button;
    el.classList.toggle('selected',selected);
    el.setAttribute('aria-pressed',String(selected));
  });
}
const prefs=readerOptions();
let desktop=false;
applyType(prefs);
follow=prefs.follow;
$('sync').setAttribute('aria-pressed',String(follow));
pre=prefs.pre;post=prefs.post;

function flushMark(){
  if(pendingMarkId!==null&&pendingMarkVal!==null){
    writeStore('kotobaMark-'+pendingMarkId,pendingMarkVal);
    pendingMarkId=null;pendingMarkVal=null;lastMarkSaved=performance.now();
  }
}
function saveMark(id,val,immediate=false){
  pendingMarkId=id;pendingMarkVal=val;
  if(immediate||performance.now()-lastMarkSaved>=4000)flushMark();
}
function visitSettings(section='',discussion=null){
  pause();flushMark();
  if(book){
    const saved={id:book.id,track:book.track,current,at:Date.now(),time:video.currentTime,
      scroll:list.scrollTop,windowY:window.scrollY,filter,query:findEl.value,discussion};
    writeSession(returnKey,JSON.stringify(saved));
  }else removeSession(returnKey);
  location.assign('/settings'+(section?'#'+section:''));
}
$('preferences').addEventListener('click',e=>{
  if(e.button!==0||e.ctrlKey||e.metaKey||e.altKey||e.shiftKey)return;
  e.preventDefault();visitSettings();
});
window.addEventListener('pageshow',e=>{if(e.persisted)location.reload()});
function fileParams(){
  return {i:current,track:book.track,pre,post};
}
function clipURL(){
  return lessonPath()+'/clip?'+new URLSearchParams(fileParams());
}
function bounds(){
  return [Math.max(0,row().start-pre),Math.min(row().end+post,book.duration)];
}
function lineIndex(t){
  const rows=book.rows, n=rows.length;
  if(!n)return -1;
  if(current>=0&&current<n){
    if(rows[current].start<=t&&(current+1===n||rows[current+1].start>t))return current;
    if(current+1<n&&rows[current+1].start<=t&&(current+2===n||rows[current+2].start>t))return current+1;
  }
  let lo=0,hi=n;
  while(lo<hi){const m=(lo+hi)>>1;if(rows[m].start<=t)lo=m+1;else hi=m}
  return lo-1;
}
function centerLine(always=false){
  const el=rowEls[current];
  if(!el||el.hidden)return;
  const pos=el.getBoundingClientRect().top-list.getBoundingClientRect().top;
  if(always||pos<0||pos+el.offsetHeight>list.clientHeight-14){
    list.scrollTo({top:Math.max(0,pos+list.scrollTop-list.clientHeight*.28),behavior:always?'instant':'smooth'});
  }
}
function select(i,scroll=false){
  if(!book?.rows[i])return;
  rowEls[current]?.classList.remove('active');
  current=i;
  rowEls[i]?.classList.add('active');
  saveMark(book.id,row().start,video.paused);
  if(scroll)centerLine();
  if(i===current)refreshClip();
}
function refreshClip(){
  const playable=!!row()&&book?.playable;
  clipbarEl.hidden=!playable;
  $('frame').disabled=!playable;$('edit').disabled=!row();
  $('copy').disabled=$('explain').disabled=!row();
  const reading=book?.mode==='subtitles';
  $('readingCard').hidden=!reading||!row();
  for(const id of ['frame','sync'])$(id).hidden=reading;
  if(reading&&row()){
    $('readingLine').textContent=row().text;
    $('readingTime').textContent=time(row().start);
    $('readPrev').disabled=current===0;
    $('readNext').disabled=current===book.rows.length-1;
    $('yomiTip').textContent='· 用 ＋ 加词';
  }else linkState();
  if(!playable)return;
  $('prev').disabled=current===0;$('next').disabled=current===book.rows.length-1;
  $('interval').textContent=time(row().start,true)+' – '+time(row().end,true);
  const [a,b]=bounds();
  $('clipSeconds').textContent=(b-a).toFixed(1)+'s';
  if(book.audio){$('mp3').href=clipURL();$('mp3').removeAttribute('aria-disabled')}
  else{$('mp3').removeAttribute('href');$('mp3').setAttribute('aria-disabled','true')}
  $('mp3').classList.toggle('disabled',!book.audio);
  $('anki').hidden=!desktop||!book.audio;
  wavePlayedIdx=-2;
  paintWave(true);
}

function paintWave(force=false){
  if(!row()||clipbarEl.hidden)return;
  const w=waveW||waveEl.clientWidth, h=waveH||waveEl.clientHeight;
  if(!w||!h)return;
  const scale=waveDpr;
  const [a,b]=bounds(), span=b-a;
  const r=row();
  const key=book.id+'|'+current+'|'+a+'|'+b+'|'+w+'|'+h+'|'+scale;
  if(key!==waveKey){
    waveKey=key;
    const cw=Math.floor(w*scale), ch=Math.floor(h*scale);
    if(waveEl.width!==cw||waveEl.height!==ch){waveEl.width=cw;waveEl.height=ch}
    const peaks=book.peaks, dur=book.duration, plen=peaks.length;
    const count=Math.max(0,Math.ceil((w-2)/4));
    const heights=new Float32Array(count), padFlags=new Uint8Array(count);
    for(let idx=0,x=1;idx<count;idx++,x+=4){
      const t=a+span*(x/w);
      let v=6;
      if(plen&&dur>0){
        const p=t/dur*plen, l=p|0, factor=p-l;
        v=(peaks[l]||0)*(1-factor)+(peaks[l+1]||0)*factor;
      }
      heights[idx]=Math.max(2,v/100*(h-2));
      padFlags[idx]=(t<r.start||t>r.end)?1:0;
    }
    waveBars={heights,padFlags,count};
    force=true;
  }
  const playedIdx=span>0?Math.ceil(((video.currentTime-a)/span*w-1)/4):0;
  if(!force&&playedIdx===wavePlayedIdx)return;
  wavePlayedIdx=playedIdx;
  const ctx=waveCtx;
  ctx.setTransform(scale,0,0,scale,0,0);
  ctx.clearRect(0,0,w,h);
  const {heights,padFlags,count}=waveBars;
  const drawGroup=(color,pred)=>{
    ctx.fillStyle=color;ctx.beginPath();
    let any=false;
    for(let i=0;i<count;i++){
      if(!pred(i))continue;
      any=true;
      const bh=heights[i];
      ctx.roundRect(1+i*4,(h-bh)/2,2.5,bh,1.2);
    }
    if(any)ctx.fill();
  };
  drawGroup('#d64a2f',i=>i<playedIdx);
  drawGroup('#e2e2dc',i=>i>=playedIdx&&padFlags[i]===1);
  drawGroup('#b1b8af',i=>i>=playedIdx&&padFlags[i]===0);
}
new ResizeObserver(entries=>{
  const cr=entries[0]?.contentRect;
  waveW=Math.round(cr?.width||waveEl.clientWidth);
  waveH=Math.round(cr?.height||waveEl.clientHeight);
  waveDpr=window.devicePixelRatio||1;
  paintWave(true);
}).observe(waveEl);
function rowMatches(item,query){
  return (filter==='all'||(filter==='star'?item.star:!item.checked))&&(!query||item._lc.includes(query));
}
function updateCountAndEmpty(query){
  countEl.textContent=visibleCount===book.rows.length?visibleCount+' 行':visibleCount+' / '+book.rows.length;
  const existing=list.querySelector('.nomatch');
  if(visibleCount){existing?.remove();return}
  let hint=filter==='star'?'点击原文右侧的书签，收藏想要复习的句子。':'当前版本的文字已全部核对。';
  if(!book.rows.length){
    hint=isBusy()?'正在准备原稿…':book.playable?'可在右上角「···」中载入字幕或框选识别区域。':'视频导入未完成。请查看日志，解决问题后点「重试」。';
  }
  const msg=query?'没有匹配的原文':hint;
  if(existing){existing.textContent=msg}else{list.append(make('p','nomatch',msg))}
}
function visibility(){
  const query=findEl.value.toLocaleLowerCase().trim();
  const rows=book.rows, n=rows.length;
  let count=0;
  if(filter==='all'&&!query){
    for(let i=0;i<n;i++){
      if(rowEls[i].hidden)rowEls[i].hidden=false;
    }
    count=n;
  }else{
    for(let i=0;i<n;i++){
      const hide=!rowMatches(rows[i],query);
      if(rowEls[i].hidden!==hide)rowEls[i].hidden=hide;
      if(!hide)count++;
    }
  }
  visibleCount=count;
  updateCountAndEmpty(query);
}
function markButton(b,marked){
  b.classList.toggle('marked',marked);
  b.title=marked?'取消收藏':'收藏本句';
  b.setAttribute('aria-label',b.title);
  b.setAttribute('aria-pressed',String(!!marked));
}
function updateStamp(stamp,item){
  stamp.textContent=time(item.start);
  const review=!!item.recovered&&!item.checked;
  stamp.classList.toggle('recovered',review);
  stamp.title=review?'复查补充的语音，点击回听':book.playable?'从这里播放':'选择这句';
  stamp.setAttribute('aria-label',stamp.textContent+' · '+stamp.title);
}
function render(){
  const lines=document.createDocumentFragment();
  rowEls=new Array(book.rows.length);
  book.rows.forEach((item,i)=>{
    item._lc=item.text.toLocaleLowerCase();
    const el=make('div','line');el.id='row-'+i;el.dataset.index=i;
    const stamp=make('button','stamp');updateStamp(stamp,item);
    const jp=make('p','jp',item.text);jp.lang='ja';
    const b=make('button','bookmark');setIcon(b,'bookmark');markButton(b,item.star);
    el.append(stamp,jp,b);lines.append(el);
    rowEls[i]=el;
  });
  list.replaceChildren(lines);visibility();
}
async function patch(i,data){
  const key=book.id,track=book.track;
  const r=await api(lessonPath()+'/row/'+i,'PATCH',{track,...data});
  if(book?.id!==key||book.track!==track)return;
  r._lc=r.text.toLocaleLowerCase();
  book.rows[i]=r;
  const el=rowEls[i];
  el.querySelector('.jp').textContent=r.text;
  updateStamp(el.querySelector('.stamp'),r);
  markButton(el.querySelector('.bookmark'),r.star);
  const query=findEl.value.toLocaleLowerCase().trim();
  const hide=!rowMatches(r,query);
  if(el.hidden!==hide){
    el.hidden=hide;
    visibleCount+=hide?-1:1;
    updateCountAndEmpty(query);
  }
  if(i===current)refreshClip();
}
// Yomitan uses the native selection for the matched surface. Each registration
// freezes its own row, padding and clip. A single stream reports all saves.
const yomiButton=$('yomiAssist');
// Only reloads inherit an outstanding confirmation. A new tab gets its own
// identifier even when Chromium copies the opener's session storage.
const resuming=performance.getEntriesByType('navigation')[0]?.type==='reload'
  &&Number(readSession('kotobaUntil'))>Date.now()&&readSession('kotobaTab');
const tab=resuming||uuid();
let autoAudio=false;
let lookup=null, scanLine=null, scanAt=0, lastStatus=0;
let requests=Promise.resolve(), listening=false, revision=0;
let cursor=resuming?Number(readSession('kotobaCursor'))||0:0;
let recentSaves=[], listenUntil=resuming?Number(readSession('kotobaUntil')):0;
function rememberWait(){
  writeSession('kotobaTab',tab);
  writeSession('kotobaUntil',listenUntil);
  writeSession('kotobaCursor',cursor);
}
if(!resuming)rememberWait();
function linkState(){
  yomiButton.hidden=!(desktop&&autoAudio&&book?.audio&&lookup);
  yomiButton.querySelector('span').textContent=lookup?'等待加词':'';
  $('yomiTip').textContent=lookup?'· 点 ＋ 保存':autoAudio&&book?.audio?'· 附整句原声':'';
}
function warnLookup(message){
  if(Date.now()-lastStatus>10000){lastStatus=Date.now();toast(message)}
}
function clearLookup(){
  clearTimeout(lookup?.timer);
  lookup=null;linkState();
}
function stopLookup(hard=false){
  if(!desktop)return requests;
  const old=lookup;
  clearLookup();
  if(!hard&&!old)return requests;
  // Keep lifecycle messages in selection order, even if an earlier request
  // has not returned its token yet.
  requests=requests.then(async()=>{
    if(!hard&&!old.token)return;
    await api('/api/yomitan/cancel','POST',{tab,token:old?.token,release:!hard},true);
  }).catch(()=>{if(hard)toast('暂时无法取消已提交的任务，请在 Anki 核对。')});
  return requests;
}
function showReceipts(receipts){
  const now=Date.now(), problems=[];
  recentSaves=recentSaves.filter(s=>now-s.when<2800);
  for(const item of receipts){
    if(item.seq<=cursor)continue;
    cursor=item.seq;
    if(lookup?.token===item.token&&item.status!=='ambiguous')clearLookup();
    if(item.status==='attached')recentSaves.push({when:now,word:item.word});
    else problems.push(item.status);
  }
  const text=[];
  if(recentSaves.length)text.push(recentSaves.slice(-4).map(s=>'「'+s.word+'」').join('')+'已附上整句原声');
  if(problems.length)text.push((problems.includes('ambiguous')?'多个片段都能匹配':'有笔记未能确认')+'，请检查后用「手动制卡」补录。');
  if(text.length)toast(text.join('。'));
}
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
async function confirmations(){
  if(listening)return;
  listening=true;
  try{
    let backoff=400;
    while(Date.now()<listenUntil){
      const currentRevision=revision;
      try{
        const reply=await api('/api/bridge/wait','POST',{tab,after:cursor});
        if(reply.receipts.length){showReceipts(reply.receipts);rememberWait()}
        if(!reply.pending&&currentRevision===revision){
          listenUntil=0;rememberWait();break;
        }
        if(reply.busy)await delay(1800);
        backoff=400;
      }catch(e){
        if(backoff>=3200)warnLookup('连接暂时中断，恢复后将自动核对加词结果。');
        await delay(backoff);backoff=Math.min(backoff*2,8000);
      }
    }
  }finally{listening=false}
}
function scanSelection(){
  const selection=window.getSelection();
  if(!selection||selection.isCollapsed){stopLookup();return}
  if(!autoAudio||!book?.audio||document.hidden||openDialog())return;
  const range=selection.getRangeAt(0);
  const line=range.startContainer.parentElement?.closest('.jp');
  if(!line||line!==scanLine||!line.contains(range.endContainer)||performance.now()-scanAt>2200)return;
  const surface=selection.toString().trim();
  if(!surface||surface.length>60)return;
  const index=Number(line.parentElement.dataset.index);
  if(lookup?.index===index&&lookup?.surface===surface)return;
  clearLookup();
  miningLine(line);
  const task={index,surface}, path=lessonPath()+'/lookup', data={...fileParams(),tab,i:index,surface};
  lookup=task;linkState();
  requests=requests.then(async()=>{
    const r=await api(path,'POST',data);
    task.token=r.token;
    if(lookup===task)task.timer=setTimeout(clearLookup,r.ttl*1000);
    revision++;
    listenUntil=Date.now()+(r.ttl+310)*1000;
    rememberWait();confirmations();
  }).catch(e=>{
    if(task===lookup)clearLookup();
    warnLookup(e.message);
  });
}
function onScan(el){
  if(!el)return;
  const same=el===scanLine;
  scanLine=el;scanAt=performance.now();
  if(!same||!video.paused)miningLine(el);
}
document.addEventListener('selectionchange',scanSelection);
document.addEventListener('visibilitychange',()=>{
  if(document.hidden){flushMark();stopLookup();clearTimeout(pollTimer)}
  else if(book&&isBusy()){clearTimeout(pollTimer);pollTimer=setTimeout(poll,600)}
});
window.addEventListener('pagehide',()=>{flushMark();stopLookup()});
// Keep the card's audio aligned with a Yomitan lookup on a paused page.
function miningLine(el){
  if(!el||!book?.playable)return;
  const line=el.closest('.line');
  if(!line)return;
  const i=Number(line.dataset.index);
  if(i===current){pause();return}
  pause();mode='clip';freeze=true;select(i);video.currentTime=row().start;
}
list.addEventListener('pointermove',e=>{if(e.shiftKey&&!e.buttons)onScan(e.target.closest('.jp'))});
window.addEventListener('keydown',e=>{
  if(e.key==='Shift'&&!e.repeat&&!openDialog())onScan(list.querySelector('.jp:hover'));
});
list.addEventListener('click',e=>{
  const el=e.target.closest('.line');
  if(!el)return;
  const i=Number(el.dataset.index);
  if(e.target.closest('.bookmark')){patch(i,{star:!book.rows[i].star}).catch(e=>toast(e.message));return}
  if(e.shiftKey||e.ctrlKey||e.metaKey||e.altKey||e.detail>1)return;
  if(!e.target.closest('.stamp')&&!window.getSelection().isCollapsed)return;
  start(i,loop?'clip':'all');
});
$('filters').onclick=e=>{
  const btn=e.target.closest('button');if(!btn)return;
  filter=btn.dataset.filter;pick('filters',btn);visibility();
  if(filter==='all')centerLine(true);else list.scrollTop=0;
};
on('find',()=>{
  clearTimeout(findTimer);
  if(book&&book.rows.length>200){findTimer=setTimeout(visibility,90)}
  else visibility();
},'input');
on('sync',()=>{follow=!follow;$('sync').setAttribute('aria-pressed',String(follow));if(follow)centerLine(true)});
function pause(){video.pause();clip.pause()}
function play(){
  clip.pause();freeze=false;
  video.play().catch(e=>{if(e.name!=='AbortError')toast('浏览器无法播放，请检查视频格式。')});
}
function start(i,kind='clip'){
  if(!book?.rows[i])return;
  if(!book.playable){select(i,true);return}
  pause();mode=kind;freeze=false;select(i,true);
  video.currentTime=mode==='clip'?bounds()[0]:row().start;
  play();
}
function toggle(){
  if(!video.paused){pause();return}
  const single=loop&&row();
  mode=single?'clip':'all';
  if(single&&(video.currentTime>=bounds()[1]-.01||video.currentTime<bounds()[0]))video.currentTime=bounds()[0];
  play();
}
let drawing=0;
function tick(){
  if(!book||mode==='test')return;
  const t=video.currentTime;
  const nowStr=time(t);
  if(nowStr!==lastNowText){lastNowText=nowStr;nowEl.textContent=nowStr}
  const pct=(book.duration>0?bound(100*t/book.duration,0,100):0).toFixed(2)+'%';
  if(pct!==lastPosPct){lastPosPct=pct;posEl.value=t;posEl.style.setProperty('--pos',pct)}
  let switched=false;
  if(!freeze&&mode==='all'&&book.rows.length){
    const i=Math.max(0,lineIndex(t));
    if(i!==current){select(i,!video.paused&&follow);switched=true}
  }
  if(!video.paused&&!video.seeking&&mode==='clip'&&row()&&t>=bounds()[1]-.018){
    if(loop){video.currentTime=bounds()[0]}
    else{pause()}
  }
  if(!switched)paintWave();
}
function draw(){
  if(!video.paused){tick();drawing=requestAnimationFrame(draw)}
  else drawing=0;
}
function buttons(){
  setIcon($('play'),video.paused?'play':'pause');
  $('play').title=video.paused?'播放（空格）':'暂停（空格）';
  $('play').setAttribute('aria-label',video.paused?'播放':'暂停');
  const playingClip=!video.paused&&mode==='clip';
  setIcon($('listen'),playingClip?'pause':'play');
  $('listen').setAttribute('aria-label',playingClip?'暂停本句':'只听本句');
  $('centerPlay').hidden=!video.paused||video.currentTime>.04||freeze;
}
video.addEventListener('play',()=>{buttons();cancelAnimationFrame(drawing);draw()});
video.addEventListener('pause',()=>{flushMark();buttons();cancelAnimationFrame(drawing);drawing=0;tick()});
video.addEventListener('timeupdate',()=>{if(video.paused||!drawing)tick()});
video.addEventListener('loadeddata',()=>{if($('editDlg').open)still()});
video.addEventListener('seeked',()=>{tick();buttons();if($('editDlg').open)still()});
video.addEventListener('ended',()=>{if(loop&&mode==='clip')start(current)});
video.addEventListener('error',()=>{if(video.hasAttribute('src'))toast('当前视频无法播放，请重试导入。')});
on('position',()=>{
  const prev=current;
  mode='all';freeze=false;video.currentTime=Number($('position').value);tick();
  if(follow&&current===prev)centerLine();
},'input');
for(const name of ['play','centerPlay','video'])on(name,toggle);
on('listen',()=>!video.paused&&mode==='clip'?pause():start(current));
on('prev',()=>start(current-1));on('next',()=>start(current+1));
on('repeat',()=>{loop=!loop;$('repeat').setAttribute('aria-pressed',String(loop));if(loop)start(current)});
on('speed',()=>{video.playbackRate=Number($('speed').value);writeStore('kotobaSpeed',$('speed').value)},'change');
on('volume',()=>{
  video.muted=!video.muted;
  setIcon($('volume'),video.muted?'mute':'sound');
  const label=video.muted?'取消静音':'静音';
  $('volume').title=label;$('volume').setAttribute('aria-label',label);$('volume').setAttribute('aria-pressed',String(video.muted));
});
on('fullscreen',()=>{
  if(document.fullscreenElement)document.exitFullscreen?.().catch(()=>{});
  else if($('player').requestFullscreen)$('player').requestFullscreen().catch(()=>{});
});
on('wave',e=>{
  const w=$('wave').clientWidth;
  if(!row()||!w)return;
  mode='clip';const [a,b]=bounds();
  video.currentTime=a+bound(e.offsetX/w,0,1)*(b-a);play();
});
on('copy',async()=>{
  if(!row())return;
  try{
    if(!navigator.clipboard?.writeText)throw new Error();
    await navigator.clipboard.writeText(row().text);
    toast('已复制本句');
  }catch{toast('无法访问剪贴板，请直接选中文字复制。')}
});
function updateNotice(){
  $('notice').hidden=!book.message;
  $('notice').querySelector('p').textContent=book.message||'';
  $('notice').querySelector('.noticeActions').hidden=!book.message;
  $('cancelJob').hidden=!isBusy()||!book.jobId||book.phase==='cancelling';
  $('retry').hidden=!['error','cancelled'].includes(book.state);
}
async function load(id,mark=null,restoring=null){
  flushMark();stopLookup();scanLine=null;lastNowText='';lastPosPct='';waveKey='';
  const seq=++loadSeq;
  clearTimeout(pollTimer);pause();
  const data=await api('/api/'+id);
  if(seq!==loadSeq)return;
  const same=book?.id===id;
  book=data;current=-1;
  $('workspace').hidden=false;$('empty').hidden=true;
  writeStore('kotobaLast',id);
  history.replaceState(null,'','#'+id);
  document.title=book.title+' · Karasu';
  $('title').textContent=book.title;
  $('channel').textContent=book.channel||'我的视频';
  $('duration').textContent=book.duration?time(book.duration):book.state==='error'?'导入失败':book.state==='cancelled'?'已取消':'准备中';
  $('total').textContent=time(book.duration);
  $('position').max=book.duration||1;
  $('find').value='';filter='all';pick('filters',$('filters').firstElementChild);
  $('tracks').replaceChildren(...book.tracks.map(t=>new Option(t.name+(book.tracks.some(other=>other.id!==t.id&&other.name===t.name)?' · '+t.id:''),t.id)));
  if(book.track&&!book.tracks.find(t=>t.id===book.track)?.basedOn&&!book.tracks.some(t=>t.basedOn===book.track)){
    $('tracks').append(new Option('生成整句精读','sentences'));
  }
  $('tracks').value=book.track||'';$('tracks').disabled=isBusy();
  $('trackChoice').hidden=!book.tracks.length;
  $('proofread').disabled=!book.rows.length||isBusy();
  for(const id of ['transcribe','combineRecognition']){
    $(id).hidden=!book.audio||!book.playable;
    $(id).disabled=isBusy();
  }
  $('crop').hidden=book.mode==='subtitles';$('crop').disabled=!book.playable||isBusy();$('sidecar').disabled=!book.duration||isBusy();
  $('player').hidden=!book.playable;
  const exportQuery=new URLSearchParams({track:book.track||''});
  $('textExport').href=lessonPath()+'/export/txt?'+exportQuery;
  $('srtExport').href=lessonPath()+'/export/srt?'+exportQuery;
  $('textExport').hidden=$('srtExport').hidden=!book.rows.length;
  updateNotice();render();
  mode='clip';freeze=true;
  if(!same){loop=false;$('repeat').setAttribute('aria-pressed','false')}
  const back=restoring?.track===book.track?restoring:null;
  const resume=Number(mark??readStore('kotobaMark-'+id)??0);
  if(book.rows.length)select(back&&book.rows[back.current]?back.current:Math.max(0,lineIndex(resume)));
  else refreshClip();
  if(book.playable){
    const ready=()=>{
      if(seq!==loadSeq)return;
      const savedSpeed=readStore('kotobaSpeed');
      const validSpeed=[...$('speed').options].some(o=>o.value===savedSpeed)?savedSpeed:'1';
      $('speed').value=validSpeed;video.playbackRate=Number(validSpeed)||1;
      video.currentTime=back&&Number.isFinite(back.time)?bound(back.time,0,book.duration):row()?.start??0;
      freeze=false;buttons();tick();if(!back)centerLine(true);
    };
    video.onloadedmetadata=ready;
    if(!same||!video.hasAttribute('src'))video.src=lessonPath()+'/video';
    else if(video.readyState>=1)ready();
  }else{video.removeAttribute('src');video.load();if(!back)centerLine(true)}
  if(back){
    const button=[...$('filters').children].find(btn=>btn.dataset.filter===back.filter);
    if(button){filter=back.filter;pick('filters',button)}
    $('find').value=back.query||'';visibility();
    list.scrollTo({top:back.scroll,behavior:'instant'});
    window.scrollTo({top:back.windowY,behavior:'instant'});
    if(back.discussion)window.dispatchEvent(new CustomEvent('karasu:resume',{detail:back.discussion}));
  }
  if(isBusy()&&!document.hidden)pollTimer=setTimeout(poll,1500);
}
async function poll(){
  const id=book?.id,ticket=loadSeq;
  if(!id||document.hidden)return;
  let reload=false;
  try{
    const meta=await api('/api/'+id+'/status');
    if(book?.id!==id||ticket!==loadSeq)return;
    if(meta.state!=='working'||meta.playable!==book.playable||meta.track!==book.track){
      reload=true;
    }else{
      Object.assign(book,{message:meta.message,phase:meta.phase,jobId:meta.jobId});updateNotice();
    }
  }catch(err){
    if(book?.id!==id||ticket!==loadSeq||err.status===404)return;
  }
  if(reload){
    if(openDialog()){pendingReload=id;return}
    try{await load(id,book?.playable?video.currentTime:row()?.start??null)}
    catch(err){toast(err.message)}
    return;
  }
  if(book?.id===id&&ticket===loadSeq&&!document.hidden)pollTimer=setTimeout(poll,2100);
}
async function bootstrap(){
  const section=location.hash.slice(1);
  const pos=savedPosition();
  const ids=[...new Set([section,pos?.id,readStore('kotobaLast')].filter(v=>/^[0-9a-f]{12}$/.test(v)))];
  const [page,status]=await Promise.all([api('/api/shelf?limit=1&active='+(ids[0]||'')),
    api('/api/bridge/status').catch(()=>({}))]);
  desktop=!!status.enabled;
  autoAudio=desktop&&prefs.auto;
  linkState();
  if(resuming&&desktop)confirmations();
  removeSession(returnKey);
  let found=page.active?.id;
  for(const id of ids.slice(1)){
    if(found)break;
    try{found=(await api('/api/'+id+'/status')).id}catch(err){if(err.status!==404)throw err}
  }
  found ||= page.items[0]?.id;
  if(found)await load(found,null,pos?.id===found?pos:null);else $('empty').hidden=false;
  if(['library','inbox','trash'].includes(section)){
    if(!found)history.replaceState(null,'',location.pathname);
    window.dispatchEvent(new CustomEvent('karasu:library',{detail:section}));
  }
}
on('home',()=>$('library').click());
on('settings',()=>openDlg('optionsDlg'));
on('tracks',async()=>{
  if(!book)return;
  const id=book.id, selection=$('tracks').value;
  $('tracks').value=book.track;
  $('tracks').disabled=true;
  try{
    await api('/api/'+id+'/track','POST',selection==='sentences'?{track:book.track,sentences:true}:{track:selection});
    if(book?.id===id)await load(id,book.playable?video.currentTime:row()?.start??null);
  }finally{if(book?.id===id)$('tracks').disabled=isBusy()}
},'change');
on('sidecar',async()=>{
  const f=$('sidecar').files[0];if(!f||!book)return;
  const id=book.id;
  const form=new FormData();form.set('sub',f);$('sidecar').value='';
  $('sidecar').disabled=true;
  try{
    await api('/api/'+id+'/track','POST',form);
    $('optionsDlg').close();
    if(book?.id===id)await load(id,book.playable?video.currentTime:row()?.start??null);
  }finally{if(book?.id===id)$('sidecar').disabled=!book.duration||isBusy()}
},'change');
const form=$('importForm');
let importInfo=null;
function importNote(){
  const target=$('importNote');
  const limits=importInfo?.limits;
  const size=limits&&formatMiB(limits.maxMiB);
  $('uploadLimit').textContent='MP4 · WebM · MKV · MOV'+(limits?' · 上限 '+size+' / '+limits.maxMinutes+' 分钟':'');
  const disabled=importInfo?.video===false&&!form.elements.sub.required;
  form.querySelector('[type=submit]').disabled=!!disabled||(!limits&&!form.elements.sub.required);
  if(disabled){
    target.textContent='视频处理尚未启用。可直接导入字幕，或在服务端的 runtime.json 中配置视频处理。';
  }else if(!form.elements.sub.required&&importInfo?.workers.some(name=>name!=='本机')){
    target.textContent='仅导入有权保存的材料。视频和配套字幕通过 SSH 临时传送，依次尝试 '+importInfo.workers.join('、')+'。完成后清理远端任务目录。';
  }else if(form.elements.sub.required){
    target.textContent='只导入字幕即可取词、讲解和追问。此模式没有视频或原声。';
  }else{
    target.textContent=importInfo?'仅导入有权保存的材料。':'正在检查处理方式…';
  }
  const mode=form.elements.sub.required?'subtitles':form.elements.mode.value;
  const warning=disabled?'':inferenceNotice(limits,mode,importInfo?.recognition?.language);
  target.classList.toggle('external',!!warning);
  if(limits&&!disabled&&mode!=='subtitles'){
    if(mode==='auto')target.textContent+=importInfo.recognition?.language==='ja'?'缺少原字幕时结合语音和日文画面。':'缺少原字幕时识别语音。';
    target.textContent+=warning||(mode==='track'?'跳过语音和画面识别。':'所选识别在本地完成。');
  }
}
function inputType(type){
  const local=type==='file',textOnly=type==='subtitles';
  $('urlBox').hidden=type!=='url';$('fileBox').hidden=!local;
  form.elements.url.disabled=type!=='url';form.elements.file.disabled=!local;
  form.elements.file.required=local;
  $('modeBox').hidden=form.elements.mode.disabled=textOnly;
  form.elements.sub.required=textOnly;
  $('subLabel').textContent=textOnly?'日语字幕 · SRT / VTT':'附带字幕（可选）';
  pick('types',$('types').querySelector('[data-type="'+type+'"]'));
  importNote();
}
$('types').onclick=e=>{if(e.target.dataset.type)inputType(e.target.dataset.type)};
function fileLabel(){$('fileName').textContent=form.elements.file.files[0]?.name||'拖入视频，或点击选择'}
form.elements.file.onchange=fileLabel;
form.elements.mode.onchange=importNote;
async function openImport(){
  const seq=++importSeq;
  importInfo=null;openDlg('importDlg');importNote();
  try{
    const info=await api('/api/import/settings');
    if(seq!==importSeq||!$('importDlg').open)return;
    importInfo=info;
    if(!importInfo.video&&!form.elements.file.files.length)inputType('subtitles');
    else importNote();
  }catch(e){if(seq===importSeq&&$('importDlg').open)$('importNote').textContent=e.message}
}
$('importDlg').addEventListener('close',()=>{
  ++importSeq;
  importAbort?.abort();importAbort=null;
});
for(const k of ['bring','first'])on(k,openImport);
on('demo',async()=>{
  $('demo').disabled=true;
  try{
    const sample=await fetch('/static/sample.srt');
    if(!sample.ok)throw new Error('无法打开示例。');
    const data=new FormData();
    data.set('mode','subtitles');data.set('sub',await sample.blob(),'雨の帰り道.srt');
    const result=await api('/api/library','POST',data);
    await load(result.id);
  }finally{$('demo').disabled=false}
});
on('readPrev',()=>start(current-1));on('readNext',()=>start(current+1));
on('readExplain',()=>{getSelection().removeAllRanges();$('explain').click()});
document.addEventListener('dragover',e=>{
  if(!e.dataTransfer?.types.includes('Files'))return;
  e.preventDefault();
  if(!document.querySelector('dialog[open]')){openImport();inputType('file')}
  if($('importDlg').open)$('fileBox').classList.add('over');
});
$('fileBox').ondragleave=()=>$('fileBox').classList.remove('over');
document.addEventListener('drop',e=>{
  if(!e.dataTransfer?.types.includes('Files'))return;
  e.preventDefault();$('fileBox').classList.remove('over');
  if(!$('importDlg').open||!e.dataTransfer.files.length)return;
  const subsOnly=[...e.dataTransfer.files].every(f=>/\.(srt|vtt)$/i.test(f.name));
  if(!(subsOnly&&form.elements.file.files.length))inputType(subsOnly?'subtitles':'file');
  for(const f of e.dataTransfer.files){
    const d=new DataTransfer();d.items.add(f);
    form.elements[/\.(srt|vtt)$/i.test(f.name)?'sub':'file'].files=d.files;
  }
  fileLabel();
});
form.onsubmit=async e=>{
  e.preventDefault();const b=form.querySelector('[type=submit]');
  const controller=importAbort=new AbortController();
  b.disabled=true;b.textContent='正在导入…';
  try{
    const file=form.elements.file;
    if(!file.disabled&&importInfo?.limits&&file.files[0]?.size>importInfo.limits.maxMiB*1024**2)
      throw new Error('视频超过服务器允许的大小，请分段后再导入。');
    if(!form.elements.sub.required){
      const latest=await api('/api/import/settings','GET',null,false,{signal:controller.signal}),{queue}=latest;
      const notice=info=>inferenceNotice(info?.limits,form.elements.mode.value,info?.recognition?.language);
      if(notice(latest)!==notice(importInfo)){
        importInfo=latest;importNote();
        throw new Error('识别配置已更新，请确认处理方式后再导入。');
      }
      if(queue && queue.waiting+queue.running>=queue.capacity+queue.workers)
        throw new Error('处理队列已满，请等待任务完成或在课程库取消任务。');
    }
    const payload=new FormData(form);
    if(form.elements.sub.required)payload.set('mode','subtitles');
    const res=await api('/api/library','POST',payload,false,{signal:controller.signal});
    if(controller.signal.aborted||!$('importDlg').open)return;
    importAbort=null;
    $('importDlg').close();form.reset();inputType('url');fileLabel();await load(res.id);
  }catch(err){if(err.name!=='AbortError')toast(err.message)}
  finally{
    if(importAbort===controller)importAbort=null;
    b.textContent='开始导入';importNote();
  }
};
on('viewLogs',()=>visitSettings('logs/'+book.id));
async function confirmInference(mode){
  const info=await api('/api/import/settings');
  const warning=inferenceNotice(info.limits,mode,info.recognition?.language);
  return !warning||window.confirm(warning+'继续处理吗？');
}
async function changeJob(item,cancel){
  const path='/api/'+item.id;
  if(cancel)await api(path+'/cancel','POST',{jobId:item.jobId});
  else{
    if(!await confirmInference('combined'))return;
    await api(path+'/process','POST',{});
  }
  if(book?.id===item.id)await load(item.id,book.playable?video.currentTime:row()?.start??null);
}
on('retry',async()=>{
  if(!book)return;
  $('retry').disabled=true;
  try{await changeJob(book,false)}finally{$('retry').disabled=false}
});
on('cancelJob',async()=>{
  if(!book)return;
  $('cancelJob').disabled=true;
  try{await changeJob(book,true)}finally{$('cancelJob').disabled=false}
});
for(const [button,mode] of [['transcribe','speech'],['combineRecognition','combined']])on(button,async()=>{
  if(!book)return;
  const id=book.id;
  $(button).disabled=true;
  try{
    if(!await confirmInference(mode)||book?.id!==id)return;
    await api('/api/'+id+'/process','POST',{mode});
    $('optionsDlg').close();
    if(book?.id===id)await load(id,video.currentTime);
  }finally{$(button).disabled=isBusy()}
});

function proofreadRowCount(){
  if(!book?.rows?.length)return 0;
  return $('proofreadUnchecked').checked?book.rows.filter(r=>!r.checked).length:book.rows.length;
}
function isLocalModelBase(base){
  if(!base)return false;
  if(base.startsWith('ssh://'))return true;
  try{return new URL(base).protocol==='http:'}catch{return false}
}
function updateProofreadNote(){
  const sel=proofreadProfiles.find(p=>p.id===$('proofreadModel').value);
  const note=$('proofreadNote');
  const count=proofreadRowCount();
  if(!sel){
    note.textContent='';note.classList.remove('external');
    $('proofreadRun').disabled=true;
    return;
  }
  if(!count){
    note.textContent='当前所有行都已人工核对，可取消勾选下方选项以校对全部 '+book.rows.length+' 行。';
    note.classList.remove('external');
    $('proofreadRun').disabled=true;
    return;
  }
  const local=isLocalModelBase(sel.base);
  const extra=book?.mode!=='subtitles'?'及画面 OCR 参考文字':'';
  if(local){
    note.textContent='本地模型（'+sel.model+'），将逐段校对 '+count+' 行字幕'+extra+'。完成后自动保存为新版本，原版本保留。';
  }else{
    let host=sel.base;
    try{host=new URL(sel.base).host}catch{}
    note.textContent='云端模型（'+host+' · '+sel.model+'），将发送 '+count+' 行字幕文本'+extra+'进行逐段校对，可能产生费用。完成后自动保存为新版本，原版本保留。';
  }
  note.classList.toggle('external',!local);
  $('proofreadRun').disabled=!!proofreadAbort;
}
function setProofreadBusy(busy){
  $('proofreadModel').disabled=busy;
  $('proofreadUnchecked').disabled=busy;
  $('proofreadRun').hidden=busy||!proofreadProfiles.length;
  $('proofreadCancel').hidden=busy;
  $('proofreadStop').hidden=!busy;
  if(!busy)updateProofreadNote();
}
on('proofread',async()=>{
  if(!book||!book.rows.length||isBusy())return;
  const seq=++proofreadOpenSeq, id=book.id, track=book.track;
  $('proofread').disabled=true;
  try{
    const settings=await api(profileEndpoint);
    if(seq!==proofreadOpenSeq||!$('optionsDlg').open||book?.id!==id||book.track!==track||isBusy())return;
    proofreadProfiles=settings.profiles||[];
    const hasModels=proofreadProfiles.length>0;
    $('proofreadEmpty').hidden=hasModels;
    $('proofreadBody').hidden=!hasModels;
    $('proofreadSetup').hidden=hasModels;
    $('proofreadRun').hidden=!hasModels;
    $('proofreadStatus').hidden=true;$('proofreadStatus').textContent='';
    if(hasModels){
      $('proofreadModel').replaceChildren(...proofreadProfiles.map(p=>new Option(p.name+' · '+p.model,p.id)));
      $('proofreadModel').value=proofreadProfiles.some(p=>p.id===settings.active)?settings.active:proofreadProfiles[0].id;
      $('proofreadUnchecked').checked=true;
      updateProofreadNote();
    }
    $('optionsDlg').close();
    openDlg('proofreadDlg');
  }finally{if(book?.id===id)$('proofread').disabled=!book.rows.length||isBusy()}
});
on('proofreadModel',updateProofreadNote,'change');
on('proofreadUnchecked',updateProofreadNote,'change');
on('proofreadSetup',()=>{$('proofreadDlg').close();visitSettings('models')});
on('proofreadStop',()=>{proofreadAbort?.abort()});
$('proofreadDlg').addEventListener('cancel',e=>{if(proofreadAbort)e.preventDefault()});
$('proofreadDlg').addEventListener('click',e=>{
  if(proofreadAbort&&(e.target===$('proofreadDlg')||e.target.closest('.close,[data-close]')))e.stopImmediatePropagation();
},true);
$('proofreadDlg').addEventListener('close',()=>{
  if(proofreadAbort){proofreadAbort.abort();proofreadAbort=null}
  setProofreadBusy(false);
});
on('proofreadRun',async()=>{
  if(!book||proofreadAbort)return;
  const sel=proofreadProfiles.find(p=>p.id===$('proofreadModel').value);
  if(!sel||!proofreadRowCount())return;
  const id=book.id, track=book.track, scope=$('proofreadUnchecked').checked?'unchecked':'all';
  const controller=new AbortController();
  proofreadAbort=controller;
  const status=$('proofreadStatus');
  status.textContent='正在连接模型…';status.hidden=false;
  $('proofreadDlg').querySelector('.dialogMsg')?.remove();
  setProofreadBusy(true);
  $('proofreadStop').focus();
  let result=null;
  try{
    await consumeStream('/api/'+id+'/proofread',{track,scope,profile:sel.id,version:sel.version},controller,ev=>{
      if(proofreadAbort!==controller)return;
      if(ev.ready)status.textContent='正在校对字幕，请稍候…';
      if(ev.progress){
        const p=ev.progress;
        status.textContent='正在校对 '+p.done+' / '+p.total+' 段'+(p.changed?'（已修正 '+p.changed+' 行）':'')+'…';
      }
      if(ev.done)result=ev;
    },'AI 校对失败，请稍后重试。');
    if(proofreadAbort!==controller)return;
    if(!result)throw new Error('连接中断，校对未完成。');
    proofreadAbort=null;
    $('proofreadDlg').close();
    if(result.changed>0&&book?.id===id){
      await load(id,book.playable?video.currentTime:row()?.start??null);
    }
    if(result.changed>0){
      toast('AI 校对完成，修正了 '+result.changed+' 行'+(result.failed?'（'+result.failed+' 段保留原文，原版本已保留）':'（原版本已保留）'));
    }else if(result.failed){
      toast('校对未完成全部段落（'+result.failed+' 段失败），当前字幕已保留');
    }else{
      toast('未发现明显错误，当前字幕已保留');
    }
  }catch(err){
    if(proofreadAbort!==controller)return;
    if(err?.name==='AbortError'){
      if($('proofreadDlg').open){status.textContent='已停止校对。';status.hidden=false}
      return;
    }
    status.hidden=true;
    toast(err.message||'AI 校对失败，请稍后重试。');
  }finally{
    if(proofreadAbort===controller){
      proofreadAbort=null;
      setProofreadBusy(false);
      if($('proofreadDlg').open)($('proofreadRun').disabled?$('proofreadCancel'):$('proofreadRun')).focus();
    }
  }
});
function canvasFrame(canvas,region=[0,0,1,1]){
  if(video.readyState<2)throw new Error('请等待视频加载完成。');
  const [x,y,a,b]=region,w=video.videoWidth,h=video.videoHeight;
  const tw=Math.round(w*(a-x)), th=Math.round(h*(b-y));
  if(canvas.width!==tw||canvas.height!==th){canvas.width=tw;canvas.height=th}
  const ctx=canvas.getContext('2d');ctx.drawImage(video,w*x,h*y,w*(a-x),h*(b-y),0,0,tw,th);
  return ctx;
}
function drawBox(){
  const c=$('box');
  let ctx;
  if(cropCache){
    if(c.width!==cropCache.width||c.height!==cropCache.height){c.width=cropCache.width;c.height=cropCache.height}
    ctx=c.getContext('2d');ctx.drawImage(cropCache,0,0);
  }else{
    ctx=canvasFrame(c);
  }
  const w=c.width,h=c.height;
  const [x,y,a,b]=box;
  ctx.fillStyle='#1217138c';ctx.beginPath();ctx.rect(0,0,w,h);ctx.rect(w*x,h*y,w*(a-x),h*(b-y));ctx.fill('evenodd');
  ctx.lineWidth=w/340;ctx.strokeStyle='#ff7243';ctx.strokeRect(w*x,h*y,w*(a-x),h*(b-y));
}
on('crop',()=>{
  box=row()?.box||book.box||[0,0,1,1];$('bright').checked=book.bright??true;
  cropCache=document.createElement('canvas');
  canvasFrame(cropCache);
  drawBox();
  $('optionsDlg').close();openDlg('cropDlg');
});
$('cropDlg').addEventListener('close',()=>{cancelAnimationFrame(cropRaf);cropRaf=0;cropCache=null});
function point(e){
  const r=$('box').getBoundingClientRect();
  return [bound((e.clientX-r.left)/r.width,0,1),bound((e.clientY-r.top)/r.height,0,1)];
}
$('box').onpointerdown=e=>{rectStart=point(e);$('box').setPointerCapture(e.pointerId)};
$('box').onpointermove=e=>{
  if(!rectStart)return;
  const [x,y]=rectStart,[a,b]=point(e);
  box=[Math.min(x,a),Math.min(y,b),Math.max(x,a),Math.max(y,b)];
  if(!cropRaf)cropRaf=requestAnimationFrame(()=>{cropRaf=0;drawBox()});
};
$('box').onlostpointercapture=()=>rectStart=null;
on('rescan',async()=>{
  if(!book)return;
  const id=book.id;
  $('rescan').disabled=true;
  try{
    if(!await confirmInference('ocr')||book?.id!==id)return;
    await api('/api/'+id+'/process','POST',{box,bright:$('bright').checked});
    $('cropDlg').close();
    if(book?.id===id)await load(id,video.currentTime);
  }finally{$('rescan').disabled=false}
});

function reference(r){
  return (r.frame!=null&&r.frame>=0&&r.frame<book.duration)?r.frame:(r.start+r.end)/2;
}
function showFrame(t){
  pause();freeze=true;mode='clip';video.currentTime=t;buttons();
}
on('frame',()=>{showFrame(reference(row()));toast('已定格在 '+time(video.currentTime,true))});
let full=false, duringTest=false;
function still(){
  if(video.readyState<2||video.seeking)return;
  const c=$('still');
  const [x,y,a,b]=book.rows[editing]?.box||book.box||[0,0,1,1];
  canvasFrame(c,full?[0,0,1,1]:[0,Math.max(0,y-.04),1,Math.min(1,b+.03)]);
  $('scrubTime').textContent=time(video.currentTime,true);
  $('scrub').value=video.currentTime;
}
on('edit',()=>{
  editing=current;const r=row();full=r.frame==null;
  $('fullStill').setAttribute('aria-pressed',String(full));
  $('wording').value=r.text;$('checked').checked=r.checked;
  $('start').value=r.start;$('end').value=r.end;
  $('editHeading').textContent=book.playable?'原画校对':'校对字幕';
  for(const id of ['stillWrap','scrubRow','audition'])$(id).hidden=!book.playable;
  $('editId').textContent='第 '+(current+1)+' 行'+(r.recovered?' · 语音复查补充':'');
  $('scrub').min=Math.max(0,Math.min(r.start,reference(r))-4);
  $('scrub').max=Math.min(book.duration,Math.max(r.end,reference(r))+4);
  openDlg('editDlg');if(book.playable){showFrame(reference(r));still()}else $('wording').focus();
});
on('scrub',()=>{duringTest=false;cancelAnimationFrame(auditionRaf);showFrame(+$('scrub').value)},'input');
on('fullStill',()=>{full=!full;$('fullStill').setAttribute('aria-pressed',String(full));still()});
on('audition',()=>{
  const start=Number($('start').value),end=Number($('end').value);
  if(duringTest&&!video.paused){pause();duringTest=false;cancelAnimationFrame(auditionRaf);return}
  if(!(start>=0&&start<end&&end<=book.duration+.001))throw new Error('请检查起止时间。');
  cancelAnimationFrame(auditionRaf);
  freeze=true;mode='test';duringTest=true;video.currentTime=start;
  video.play().then(function check(){
    if(!duringTest||!$('editDlg').open||video.paused)return;
    if(video.currentTime>=end){pause();duringTest=false;return}
    still();auditionRaf=requestAnimationFrame(check);
  }).catch(()=>{duringTest=false});
});
$('editDlg').addEventListener('close',()=>{
  duringTest=false;cancelAnimationFrame(auditionRaf);mode='clip';freeze=true;
  if(row()&&book.playable)video.currentTime=row().start;
});
on('save',async()=>{
  $('save').disabled=true;
  try{
    await patch(editing,{text:$('wording').value,start:Number($('start').value),end:Number($('end').value),checked:$('checked').checked});
    $('editDlg').close();toast('已保存这一行');
  }finally{$('save').disabled=false}
});
function target(){
  const note=notes.find(n=>String(n.id)===$('notes').value);
  $('fields').replaceChildren(...(note?.fields||[]).map(f=>new Option(f+(note.occupied.includes(f)?' · 有内容':''),f)));
  $('context').textContent=note?.sentence||'';
  $('append').checked=false;
  targetField();
}
function targetField(){
  const note=notes.find(n=>String(n.id)===$('notes').value);
  const occupied=note?.occupied.includes($('fields').value);
  $('confirmAppend').hidden=!occupied;
  $('writeAnki').disabled=!note||(occupied&&!$('append').checked);
}
let ankiSeq=0;
async function loadAnki(){
  const seq=++ankiSeq;
  const attach=ankiMode==='attach';
  $('attachBox').hidden=!attach;$('createBox').hidden=attach;
  $('writeAnki').disabled=true;$('writeAnki').textContent=attach?'添加音频':'创建卡片';
  $('ankiState').textContent='正在连接本机 Anki…';
  $('notes').replaceChildren();$('fields').replaceChildren();$('decks').replaceChildren();
  $('confirmAppend').hidden=true;$('context').textContent='';
  try{
    const data=await api(attach?'/api/anki/notes':'/api/anki/decks');
    if(seq!==ankiSeq||!$('ankiDlg').open)return;
    $('ankiState').textContent='';
    if(attach){
      notes=data;
      const lineText=row()?.text||'';
      const matches=n=>n.word.length>0&&lineText.includes(n.word);
      const first=notes.find(matches);
      $('notes').replaceChildren(new Option('请选择一条笔记',''),...notes.map(n=>new Option(n.word+' · '+n.model+' · '+new Date(n.id).toLocaleTimeString('zh-CN'),n.id)));
      if(first)$('notes').value=String(first.id);
      target();
      if(!notes.length)$('ankiState').textContent='最近两天没有可附加音频的笔记，请先用 Yomitan 加词，或新建句子卡。';
    }else{
      $('decks').replaceChildren(...data.map(d=>new Option(d,d)));
      const lastDeck=readStore('kotobaDeck');
      if(lastDeck&&data.includes(lastDeck))$('decks').value=lastDeck;
      $('writeAnki').disabled=!data.length;
    }
  }catch(e){if(seq===ankiSeq&&$('ankiDlg').open)$('ankiState').textContent=e.message}
}
on('notes',target,'change');
on('fields',()=>{$('append').checked=false;targetField()},'change');
on('append',targetField,'change');
on('refresh',loadAnki);
$('ankiTabs').onclick=e=>{
  if(!e.target.dataset.mode)return;
  ankiMode=e.target.dataset.mode;pick('ankiTabs',e.target);loadAnki();
};
on('anki',async()=>{
  if(!book||!row())return;
  const id=book.id, idx=current;
  $('anki').disabled=true;
  try{
    await stopLookup(true);
    if(book?.id!==id||current!==idx||!row()||openDialog())return;
    $('sample').textContent=row().text;$('preview').src=clipURL();$('meaning').value='';
    dialogTarget={...fileParams(),key:book.id};
    openDlg('ankiDlg');loadAnki();
  }finally{$('anki').disabled=false}
});
on('writeAnki',async()=>{
  if(!dialogTarget||dialogTarget.key!==book.id||dialogTarget.i!==current||dialogTarget.track!==book.track)throw new Error('当前句子有变化，请重新打开制卡窗口。');
  const action=ankiMode;
  $('writeAnki').disabled=true;
  try{
    await api(lessonPath()+'/anki','POST',{...dialogTarget,action,note:$('notes').value,field:$('fields').value,
      append:$('append').checked,deck:$('decks').value,meaning:$('meaning').value});
    if(action==='create')writeStore('kotobaDeck',$('decks').value);
    $('ankiDlg').close();toast(action==='attach'?'整句录音已加入所选笔记':'句子卡已添加');
  }catch(e){$('ankiState').textContent=e.message;$('writeAnki').disabled=false}
});
window.addEventListener('keydown',e=>{
  if(e.ctrlKey||e.metaKey||e.altKey||e.isComposing||e.keyCode===229||!book||openDialog())return;
  if(e.target.matches('input:not([type=range]),textarea,select,[contenteditable]')){
    if(e.key==='Escape')e.target.blur();
    return;
  }
  if(e.key==='?'){e.preventDefault();visitSettings('guide');return}
  if(e.shiftKey)return;
  const key=e.key.length===1?e.key.toLowerCase():e.key;
  if(key===' '&&e.target.closest('button,a,summary,input[type=range]'))return;
  if((key==='ArrowLeft'||key==='ArrowRight')&&e.target.matches('input[type=range]'))return;
  if(!book.playable&&!['ArrowLeft','ArrowRight','/','e'].includes(key))return;
  const rowActions={'ArrowLeft':()=>start(current-1),'ArrowRight':()=>start(current+1),
    'r':()=>start(current),'l':()=>$('repeat').click(),'e':()=>$('edit').click()};
  const globalActions={' ':toggle,'/':()=>$('find').focus()};
  const action=globalActions[key]||(row()?rowActions[key]:null);
  if(action){e.preventDefault();action()}
});
window.KarasuReader={
  getLoadSeq:()=>loadSeq,
  cancelScan:()=>{scanLine=null},
  setTitle:title=>{
    if(!book)return;
    book.title=title;$('title').textContent=title;document.title=title+' · Karasu';
  },
  clearReader:()=>{
    ++loadSeq;clearTimeout(pollTimer);
    stopLookup();scanLine=null;pause();current=-1;book=null;
    video.onloadedmetadata=null;
    for(const media of [video,clip]){media.removeAttribute('src');media.load()}
    list.replaceChildren();rowEls=[];waveKey='';lastNowText='';lastPosPct='';
    $('workspace').hidden=true;$('empty').hidden=false;
    history.replaceState(null,'',location.pathname);
    document.title='Karasu · 日语精读';
    removeStore('kotobaLast');
  }
};
// Restore the selected phrase only once all deferred reader scripts have registered.
document.addEventListener('DOMContentLoaded',()=>{
  bootstrap().catch(e=>{$('empty').hidden=false;toast(e.message)});
},{once:true});
