'use strict';
const $=id=>document.getElementById(id);

function uuid(){
  if(typeof crypto!=='undefined'&&typeof crypto.randomUUID==='function'){
    try{return crypto.randomUUID()}catch{}
  }
  const bytes=new Uint8Array(16);
  if(typeof crypto!=='undefined'&&typeof crypto.getRandomValues==='function'){
    crypto.getRandomValues(bytes);
  }else{
    for(let i=0;i<16;i++)bytes[i]=Math.floor(Math.random()*256);
  }
  bytes[6]=(bytes[6]&0x0f)|0x40;
  bytes[8]=(bytes[8]&0x3f)|0x80;
  const hex=[...bytes].map(b=>b.toString(16).padStart(2,'0')).join('');
  return hex.slice(0,8)+'-'+hex.slice(8,12)+'-'+hex.slice(12,16)+'-'+hex.slice(16,20)+'-'+hex.slice(20);
}

function _makeStore(kind){
  const mem=new Map();
  const getStorage=()=>{try{return kind==='session'?window.sessionStorage:window.localStorage}catch{return null}};
  return [
    key=>{const s=getStorage();if(s){try{const v=s.getItem(key);if(v!==null)return v}catch{}}return mem.has(key)?mem.get(key):null},
    (key,val)=>{const str=String(val);mem.set(key,str);const s=getStorage();if(s){try{s.setItem(key,str);return true}catch{return false}}return false},
    key=>{mem.delete(key);const s=getStorage();if(s){try{s.removeItem(key)}catch{}}}
  ];
}
const [readStore,writeStore,removeStore]=_makeStore('local');
const [readSession,writeSession,removeSession]=_makeStore('session');

function formatBytes(n){
  if(n<1024)return n+' B';
  const unit=n>=2**30?3:n>=2**20?2:1;
  return (n/1024**unit).toFixed(1)+' '+['','KB','MB','GB'][unit];
}
function formatMiB(mib){
  return mib%1024?mib+' MiB':mib/1024+' GiB';
}

function inferenceNotice(limits,mode,lang){
  if(!limits||['subtitles','track'].includes(mode))return '';
  const parts=[];
  if(limits.device==='remote'&&mode!=='ocr')parts.push('音频片段（最多 '+limits.speechRequests+' 次）');
  if(limits.ocrDevice==='remote'&&mode!=='speech'&&(mode!=='auto'||lang==='ja'))
    parts.push('视频帧或字幕截图（最多 '+limits.ocrRequests+' 次）');
  return parts.length?'每次处理可能向已配置的外部识别服务发送'+parts.join('、')+'，可能产生费用。':'';
}

const icons=Object.assign(Object.create(null),{
  terminal:'M3 4h18v16H3zM7 9l3 3-3 3M13 15h4',
  inbox:'M3 13 6 4h12l3 9v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1zM3 13h5l1 3h6l1-3h5',
  file:'M6 3h8l5 5v13H6zM14 3v6h5M9 13h6M9 17h4',
  film:'M3 5h18v14H3zM10 9l5 3-5 3z',
  restore:'M4 5v5h5M4 10q2-7 9-7a9 9 0 1 1-9 13M12 7v5l3 2',
  gear:'M9.5 3.5 10 2h4l.5 1.5.8 1.7 1.9.5 1.6-.6 2 3.5-1.1 1.1-.5 2.3.5 2.3 1.1 1.1-2 3.5-1.6-.6-1.9.5-.8 1.7L14 22h-4l-.5-1.5-.8-1.7-1.9-.5-1.6.6-2-3.5 1.1-1.1.5-2.3-.5-2.3-1.1-1.1 2-3.5 1.6.6 1.9-.5zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0',
  back:'M20 12H4m7-7-7 7 7 7',
  right:'M9 5l7 7-7 7',
  shield:'M12 2l8 3v6q0 6-8 11-8-5-8-11V5zM8.5 11.5l2.5 2.5 5-5',
  key:'M14 13a6 6 0 1 0-3-3l-8 8v3h4v-3h3l4-5zM17 7h.1',
  type:'M3 7V4h18v3M12 4v16M8 20h8',
  screen:'M4 4h16q1 0 1 1v11H3V5q0-1 1-1zM12 16v4m-5 0h10',
  insight:'M9 3C8 9 7 10 2 11c5 1 6 2 7 9 1-7 2-8 7-9-5-1-6-2-7-8ZM18 2v6M15 5h6M19 14v7M15.5 17.5h7',
  history:'M3 4v6h6M3.5 9a9 9 0 1 1-.2 5M12 7v5l3 2',
  trash:'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
  send:'M12 20V4m-7 7 7-7 7 7',
  stop:'M6 6h12v12H6z',
  help:'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M9.3 9a2.8 2.8 0 1 1 4.2 2.4C12.4 12 12 12.4 12 14m0 3h.01',
  books:'M3 4h4v16H3zM7 4h4v16H7zM13 5l4-1 4 15-4 1zM3 8h8M3 17h8',
  plus:'M12 4v16M4 12h16',close:'M6 6l12 12M6 18 18 6',
  headset:'M3 15v-3a9 9 0 1 1 18 0v3M3 14a2 2 0 0 1 2-2h2v8H5a2 2 0 0 1-2-2zM21 14a2 2 0 0 0-2-2h-2v8h2a2 2 0 0 0 2-2z',
  play:'M6 4.8Q6 3 7.5 4l12 7Q21 12 19.5 13l-12 7Q6 21 6 19.2Z',
  pause:'M6 4h3v16H6zM15 4h3v16h-3z',
  sound:'M3 9h4l5-4v14l-5-4H3zM16 8a6 6 0 0 1 0 8M18.8 5a10 10 0 0 1 0 14',
  mute:'M3 9h4l5-4v14l-5-4H3zM16 9l6 6M22 9l-6 6',
  expand:'M4 9V4h5M15 4h5v5m0 6v5h-5m-6 0H4v-5',
  sliders:'M3 7h10m4 0h4M13 5h4v4h-4zM3 17h4m4 0h10M7 15h4v4H7z',
  prev:'M5 5v14M19 5 9 12l10 7z',next:'M19 5v14M5 5l10 7-10 7z',
  repeat:'M17 2l3 3-3 3m3-3H7a4 4 0 0 0-4 4v3m4 10-3-3 3-3m-3 3h13a4 4 0 0 0 4-4v-3',
  download:'M12 3v12m-5-5 5 5 5-5M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4',
  upload:'M12 15V3m-5 5 5-5 5 5M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4',
  cards:'M3 8l1-3 14-2M6 8h14a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1zM13 11v6m-3-3h6',
  layers:'M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5',
  more:'M5 12h.1M12 12h.1M19 12h.1',
  search:'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0zm-2 5 6 6',
  sync:'M3 6h18M3 18h18M7 12h14M2 10l2 2-2 2',
  cursor:'M4 3l16 8-7 2-2 7zM14 14l6 6',
  frame:'M3 8V4h5m8 0h5v4M3 16v4h5m8 0h5v-4M7 9h10v6H7z',
  copy:'M9 8h10a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H9a2 2 0 0 1-2-2v-9a2 2 0 0 1 2-2zM3 16V5a2 2 0 0 1 2-2h11',
  edit:'M4 20l4.5-1 12-12-4-4-12 12zM14 5l4 4',
  refresh:'M21 5v5h-5M3 19v-5h5M4 9a8.5 8.5 0 0 1 16-1l1 2M3 14l1 2a8.5 8.5 0 0 0 16-1',
  bookmark:'M6 21V5q0-2 2-2h8q2 0 2 2v16l-6-4z',
  bars:'M3 10v4M9 5v14M15 7v10M21 9v6'
});
const SVG_NS='http://www.w3.org/2000/svg';
const _iconCache=new Map();
function iconNode(name){
  let tpl=_iconCache.get(name);
  if(!tpl){
    tpl=document.createElementNS(SVG_NS,'svg');
    tpl.setAttribute('aria-hidden','true');
    tpl.setAttribute('viewBox','0 0 24 24');
    tpl.setAttribute('stroke','currentColor');
    tpl.setAttribute('stroke-width',name==='more'?'4':'1.8');
    tpl.setAttribute('stroke-linejoin','round');
    tpl.setAttribute('stroke-linecap','round');
    tpl.setAttribute('fill',name==='play'||name==='pause'?'currentColor':'none');
    if(Object.hasOwn(icons,name)){
      const path=document.createElementNS(SVG_NS,'path');
      path.setAttribute('d',icons[name]);
      tpl.append(path);
    }
    _iconCache.set(name,tpl);
  }
  return tpl.cloneNode(true);
}
function setIcon(el,name){
  el.replaceChildren(iconNode(name));
}
function make(tag,cls,content){
  const n=document.createElement(tag); if(cls)n.className=cls; if(content!=null)n.textContent=content;return n;
}
function openDialog(){return !!document.querySelector('dialog[open]')}
document.querySelectorAll('[data-icon]').forEach(el=>setIcon(el,el.dataset.icon));

async function api(path,method='GET',data=null,keepalive=false,opts={}){
  const init={method,keepalive,headers:{'X-Karasu':'1'}};
  if(opts.signal)init.signal=opts.signal;
  if(opts.cache)init.cache=opts.cache;
  if(data instanceof FormData){init.body=data}
  else if(data!==null){init.headers['Content-Type']='application/json';init.body=JSON.stringify(data)}
  const r=await fetch(path,init);
  const body=await r.json().catch(()=>({}));
  if(!r.ok)throw Object.assign(new Error(body.error||'服务暂时不可用'),{status:r.status});
  return body;
}
function choices(el,values,pick){
  el.replaceChildren(...Object.entries(values).map(([id,name])=>new Option(name,id)));
  el.value=pick;
}
async function consumeStream(path,data,controller,onEvent,fallbackMsg='服务暂时不可用，请稍后重试。'){
  const response=await fetch(path,{method:'POST',headers:{'Content-Type':'application/json','X-Karasu':'1'},
                                   body:JSON.stringify(data),signal:controller.signal});
  if(!response.ok){
    const obj=await response.json().catch(()=>({}));
    throw new Error(obj.error||fallbackMsg);
  }
  if(!response.body)throw new Error(fallbackMsg);
  const reader=response.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer='',failed=false;
  const parseRecord=record=>{
    let event;
    try{event=JSON.parse(record)}
    catch{throw new Error('回复格式异常，请稍后重试。')}
    if(event.error)throw new Error(event.error);
    onEvent(event);
  };
  try{
    for(;;){
      const {value,done}=await reader.read();
      if(done)break;
      buffer+=value;
      const records=buffer.split('\n');buffer=records.pop();
      for(const record of records){
        if(record.trim())parseRecord(record);
      }
    }
    if(buffer.trim())parseRecord(buffer);
  }catch(err){
    failed=true;
    throw err;
  }finally{
    if(failed){try{await reader.cancel()}catch{}}
    reader.releaseLock();
  }
}
async function consume(path,data,controller,onText){
  let finished=false,usage;
  await consumeStream(path,data,controller,event=>{
    if(event.text)onText(event.text);
    if(event.done){finished=true;usage=event.usage}
  });
  if(!finished)throw new Error('连接中断，回复未完成。');
  return usage;
}

const historyKey='kotobaDiscussionsV1';
const profileEndpoint='/api/tutor/settings';
const returnKey='karasuReadingPosition';
const clampValue=(raw,min,max,fallback)=>raw!=null&&raw!==''&&Number.isFinite(+raw)?Math.max(min,Math.min(max,+raw)):fallback;
function readerOptions(){
  return {
    font:clampValue(readStore('kotobaFont'),15,30,19),
    type:readStore('karasuType')==='serif'?'serif':'sans',
    spacing:['compact','standard','relaxed'].includes(readStore('karasuSpacing'))?readStore('karasuSpacing'):'standard',
    pre:clampValue(readStore('kotobaPre'),0,1.5,.10),
    post:clampValue(readStore('kotobaPost'),0,1.5,.15),
    follow:readStore('karasuFollow')!=='off', auto:readStore('kotobaYomitan')!=='off'
  };
}
function applyType(prefs){
  const root=document.documentElement;
  root.style.setProperty('--font',prefs.font+'px');
  root.dataset.font=prefs.type;
  root.dataset.spacing=prefs.spacing;
}
function savedPosition(){
  try{
    const pos=JSON.parse(readSession(returnKey)||'null');
    if(pos&&/^[0-9a-f]{12}$/.test(pos.id)&&Number.isFinite(pos.at)&&Date.now()-pos.at<12*3600000)return pos;
  }catch{}
  return null;
}
