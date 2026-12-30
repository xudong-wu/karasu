'use strict';
(()=>{
const dialog=$('tutorDlg'), hint=$('tutorHint'), scroll=$('tutorScroll'), ask=$('tutorQuestion');
const bubble=$('phraseAction');
const clipAudio=new Audio();
let settings=null, target=null, preview=null, thread=null, pending=null;
let epoch=0, dragged=false, frozen=null, showNeighbors=false;
let listCache=[];
let readerProfile=null;
const profile=id=>settings?.profiles.find(m=>m.id===id);
const secondModel=()=>profile(settings?.second);
const quickQuestions={
  'zh-CN':['换个说法呢？','再举两个例句','拆开讲讲语法'],
  'zh-TW':['換個說法呢？','再舉兩個例句','解析文法'],
  en:['Rephrase it','Give two examples','Explain the grammar'],
  ja:['言い換えると？','例文を二つ','文法を説明して'],
  ko:['다른 표현은?','예문 두 개','문법 설명'],
  fr:['Reformule','Deux exemples','Explique la grammaire'],
  es:['Reformúlalo','Dos ejemplos','Explica la gramática'],
  de:['Anders formulieren','Zwei Beispiele','Grammatik erklären'],
  pt:['Reformule','Dois exemplos','Explique a gramática'],
  vi:['Nói cách khác','Hai ví dụ','Giải thích ngữ pháp'],
  id:['Katakan dengan cara lain','Dua contoh','Jelaskan tata bahasanya'],
  th:['พูดอีกแบบ','ขอสองตัวอย่าง','อธิบายไวยากรณ์'],
  ru:['Перефразируй','Два примера','Объясни грамматику']
};
const iconButton=(name,label)=>{
  const el=make('button');
  setIcon(el,name);el.type='button';el.title=label;el.setAttribute('aria-label',label);return el;
};
function updateReader(options){
  const current=options.profiles.find(m=>m.id===options.active);
  const changed=readerProfile&&(current?.id!==readerProfile.id||current?.version!==readerProfile.version);
  readerProfile=current||null;
  $('explain').title=current?('用 '+current.name+' 讲解选段或当前句（A）'):'讲解选段或当前句（A）';
  return !!current&&!changed;
}
function configure(section='models'){
  if(pending)return;
  let data=null;
  if(dialog.open&&preview&&target){
    const {first,last,start,end,nearby}=target;
    data={first,last,start,end,nearby,digest:preview.digest,thread:thread?.id};
  }
  visitSettings(section==='tutor'?'tutor':'models',data);
}
$('configureTutor').onclick=()=>configure('models');
window.addEventListener('karasu:resume',async e=>{
  const {first,last,start,end,nearby,thread:id,digest}=e.detail;
  if(!book?.rows[first]||!book.rows[last]||last<first||last-first>=8)return;
  const lines=book.rows.slice(first,last+1).map(r=>r.text);
  const data={key:book.id,track:book.track,first,last,start,end,nearby,lines};
  const previous=id&&readThreads().find(t=>t.id===id&&t.target.key===book.id&&t.target.track===book.track);
  openDlg('tutorDlg');
  const startedEpoch=epoch+1;
  await begin(data,previous||null,false);
  if(epoch===startedEpoch&&dialog.open&&preview&&digest!==preview.digest&&!previous)
    setHint('原文或上下文有变化，确认选段后再开始。','开始讲解',()=>chooseThread(true));
});

// Read only the Japanese paragraphs. Timestamps and bookmarks in a multi-line
// DOM selection are excluded. Use Unicode code points on both sides of the API.
function selection(){
  if(!book||!book.rows.length)return;
  const s=window.getSelection();
  if(!s?.rangeCount||s.isCollapsed)return;
  const range=s.getRangeAt(0);
  if(!list.contains(range.startContainer)||!list.contains(range.endContainer))return;
  const nodeLine=n=>(n.nodeType===1?n:n.parentElement)?.closest('.line');
  const startLine=nodeLine(range.startContainer), endLine=nodeLine(range.endContainer);
  const lo=startLine?Number(startLine.dataset.index):0;
  const hi=endLine?Number(endLine.dataset.index):book.rows.length-1;
  const picked=[];
  for(let idx=Math.max(0,lo);idx<=Math.min(book.rows.length-1,hi);idx++){
    const el=$('row-'+idx);
    if(!el||el.hidden)continue;
    const p=el.querySelector('.jp');
    if(!p||!range.intersectsNode(p))continue;
    const part=range.cloneRange();
    if(!p.contains(range.startContainer))part.setStart(p,0);
    if(!p.contains(range.endContainer))part.setEnd(p,p.childNodes.length);
    const selected=part.toString();
    if(!selected.trim())continue;
    const prefix=document.createRange();
    prefix.selectNodeContents(p);prefix.setEnd(part.startContainer,part.startOffset);
    const start=[...prefix.toString()].length;
    if(picked.length&&idx!==picked.at(-1).i+1)throw new Error('请在最多 8 行连续的原文内拖选。');
    picked.push({i:idx,start,end:start+[...selected].length,text:p.textContent});
    if(picked.length>8)throw new Error('请在最多 8 行连续的原文内拖选。');
  }
  if(!picked.length)return;
  const a=picked[0], b=picked.at(-1);
  return {key:book.id,track:book.track,first:a.i,last:b.i,start:a.start,end:b.end,
          lines:picked.map(p=>p.text)};
}
function wholeLine(){
  if(!row())throw new Error('请先选择一行日文。');
  return {key:book.id,track:book.track,first:current,last:current,start:0,
          end:[...row().text].length,lines:[row().text]};
}
function hideBubble(){bubble.hidden=true;frozen=null}
function positionAction(){
  if(!dragged||openDialog()||window.getSelection().isCollapsed)return hideBubble();
  let data;
  try{data=selection()}catch{return hideBubble()}
  if(!data)return hideBubble();
  const range=getSelection().getRangeAt(0);
  const rectangles=[...range.getClientRects()].filter(r=>r.width>1&&r.height>2);
  const r=rectangles.at(-1);
  if(!r||r.bottom<0||r.top>innerHeight)return hideBubble();
  frozen=data;bubble.hidden=false;
  const x=bound(r.left+r.width/2-bubble.offsetWidth/2,9,innerWidth-bubble.offsetWidth-9);
  const below=r.bottom+7;
  const y=below+bubble.offsetHeight>innerHeight-8?r.top-bubble.offsetHeight-7:below;
  bubble.style.left=x+'px';bubble.style.top=bound(y,8,innerHeight-bubble.offsetHeight-8)+'px';
}
list.addEventListener('pointerdown',e=>{
  hideBubble();
  dragged=!!e.target.closest('.jp')&&!e.shiftKey&&!e.altKey&&!e.ctrlKey&&!e.metaKey&&e.button===0;
  if(dragged)window.KarasuReader?.cancelScan();
});
document.addEventListener('pointerup',()=>{
  if(dragged)requestAnimationFrame(()=>{positionAction();dragged=false});
});
document.addEventListener('pointercancel',()=>{dragged=false});
document.addEventListener('selectionchange',()=>{
  if(getSelection().isCollapsed){hideBubble();return}
  if(dragged)pause();
});
document.addEventListener('keydown',e=>{
  if(e.key==='Shift'||e.key==='Escape'){dragged=false;hideBubble()}
  if(e.ctrlKey||e.altKey||e.metaKey||e.shiftKey||e.isComposing||e.keyCode===229||e.repeat||openDialog())return;
  if(e.target.closest('input,textarea,select,[contenteditable]'))return;
  if(e.key.toLowerCase()==='a'&&row()){e.preventDefault();invoke()}
});
for(const el of [list,window])el.addEventListener('scroll',hideBubble,{passive:true});
window.addEventListener('resize',hideBubble);
for(const button of [bubble,$('explain')]){
  button.addEventListener('pointerdown',e=>{e.preventDefault()});
  button.addEventListener('click',()=>invoke(button===bubble?frozen:null));
}

function readThreads(){
  try{
    const data=JSON.parse(readStore(historyKey)||'[]');
    if(Array.isArray(data))listCache=data;
  }catch{}
  return listCache;
}
function saveThreads(data){
  listCache=data.slice(0,20);
  const maxBytes=1500000;
  let serialized=JSON.stringify(listCache);
  while(listCache.length>1&&serialized.length>maxBytes){
    listCache.pop();
    serialized=JSON.stringify(listCache);
  }
  while(!writeStore(historyKey,serialized)){
    if(listCache.length<=1){
      $('historyHint').textContent='浏览器存储空间不足，暂未保存对话';
      return;
    }
    listCache.pop();
    serialized=JSON.stringify(listCache);
  }
}
function remember(){
  if(!thread?.turns.length)return;
  thread.updated=Date.now();
  saveThreads([thread,...readThreads().filter(t=>t.id!==thread.id)]);
}
function identity(){
  const item=profile($('tutorModel').value);
  return [target.key,target.track,target.first,target.last,target.start,target.end,preview.digest,
          item?.id,item?.version,$('tutorLang').value].join('|');
}
function setHint(message,label,callback){
  hint.hidden=!message;
  hint.querySelector('p').textContent=message||'';
  const btn=$('tutorFix');btn.hidden=!label;btn.textContent=label||'';
  btn.onclick=callback||null;
}
function setBusy(){
  const busy=!!pending, canAsk=!!thread?.turns.length&&!!preview&&thread.key===identity();
  $('askStop').hidden=!busy;$('askSend').hidden=busy;
  $('askSend').disabled=!canAsk||!ask.value.trim();
  for(const id of ['tutorModel','tutorLang','configureTutor','showThreads','newAnswer'])$(id).disabled=busy;
  $('newAnswer').hidden=!thread?.turns.length;
  const selected=profile($('tutorModel').value);
  const second=secondModel(),button=$('askSecond');
  button.hidden=busy||!canAsk||!second||selected?.id===second.id;
  if(second){
    const label=second.name.split(' · ')[0];
    button.textContent='用 '+label+' 再讲';
    button.title='由 '+second.name+' 独立讲解。只发送原句和选段上下文，不发送已有对话。';
    button.setAttribute('aria-label',button.title);
  }
  $('tutorProgress').hidden=!busy;
  ask.disabled=!canAsk&&!busy;
  $('followPrompts').hidden=busy||!canAsk||!hint.hidden;
  const prompts=quickQuestions[$('tutorLang').value]||quickQuestions['zh-CN'];
  [...$('followPrompts').children].forEach((b,i)=>b.textContent=prompts[i]);
  $('historyHint').textContent=thread?.turns.length>6?'保留原句、首次讲解和近期追问':'原句与对话保存在此浏览器';
}
function bottom(){
  scroll.scrollTop=scroll.scrollHeight;
}
function showSource(){
  const show=showNeighbors;
  $('quotePrev').textContent=preview.previous;
  $('quoteNext').textContent=preview.next;
  $('quotePrev').hidden=!show||!preview.previous;$('quoteNext').hidden=!show||!preview.next;
  $('moreContext').hidden=!preview.previous&&!preview.next;
  $('moreContext').setAttribute('aria-expanded',String(show));
  $('moreContext').textContent=show?'收起上下文':'查看上下文';
  $('sourceSentence').replaceChildren(document.createTextNode(preview.before),make('mark','',preview.focus),
                                      document.createTextNode(preview.after));
  const forms=$('sourceForms');
  forms.replaceChildren(...(preview.forms||[]).map(f=>make('span','',f.base+' → '+f.word+' · '+f.form)));
  forms.hidden=!forms.childElementCount;
  $('sourceTime').textContent=time(book.rows[target.first].start)+' – '+time(book.rows[target.last].end);
  $('sourceTag').textContent=preview.before||preview.after?'选段':'整句';
  $('tutorAudio').hidden=!book.audio||target.first!==target.last;
}
$('moreContext').onclick=()=>{showNeighbors=!showNeighbors;showSource()};
on('tutorAudio',async()=>{
  if(!clipAudio.paused){clipAudio.pause();return}
  clipAudio.src='/api/'+target.key+'/clip?'+new URLSearchParams({i:target.first,track:target.track,pre,post});
  await clipAudio.play();
});
clipAudio.onplay=()=>{setIcon($('tutorAudio'),'pause');$('tutorAudio').title='暂停播放';$('tutorAudio').setAttribute('aria-label','暂停播放')};
clipAudio.onpause=()=>{setIcon($('tutorAudio'),'sound');$('tutorAudio').title='重听本句';$('tutorAudio').setAttribute('aria-label','重听本句')};

function renderText(el,text){
  // Deliberately render only emphasis and short headings. Model output and
  // imported subtitles never become HTML, executable links, or image requests.
  const frag=document.createDocumentFragment();
  for(const [i,line] of text.trim().split('\n').entries()){
    if(i)frag.append('\n');
    const heading=line.match(/^#{1,5}\s+(.+)/);
    if(heading){frag.append(make('strong','ansTitle',heading[1].replaceAll('**','')));continue}
    const parts=line.split(/(\*\*[^*\n]+\*\*|\x60[^\x60]+\x60)/g);
    for(const part of parts){
      if(part.startsWith('**')&&part.endsWith('**')&&part.length>=5)
        frag.append(make('strong',part===line?'ansTitle':'',part.slice(2,-2)));
      else if(part.startsWith('\x60')&&part.endsWith('\x60'))frag.append(make('strong','',part.slice(1,-1)));
      else frag.append(document.createTextNode(part));
    }
  }
  el.replaceChildren(frag);
}
function appendAnswerActions(wrap,answer,usage){
  const actions=make('div','answerActions'),copy=iconButton('copy','复制回答');
  copy.append('复制回答');
  let copyTimer;
  copy.onclick=async()=>{
    try{
      if(!navigator.clipboard?.writeText)throw new Error();
      await navigator.clipboard.writeText(answer);
      copy.lastChild.data='已复制';
    }catch{copy.lastChild.data='请选中文字复制'}
    clearTimeout(copyTimer);
    copyTimer=setTimeout(()=>copy.lastChild.data='复制回答',1700);
  };
  actions.append(copy);
  if(usage?.prompt_tokens!=null&&usage?.completion_tokens!=null){
    const cost=make('small','usage','输入 '+usage.prompt_tokens+' · 输出 '+usage.completion_tokens+' tokens');
    cost.title='输入包含 '+(usage.prompt_cache_hit_tokens||0)+' 个缓存命中的 token';
    actions.append(cost);
  }
  wrap.append(actions);
}
function message(question,answer,usage){
  const feed=$('tutorMessages');
  if(question)feed.append(make('div','askUser',question));
  const wrap=make('article'),el=make('div','askAnswer');
  wrap.append(el);feed.append(wrap);
  if(answer){
    renderText(el,answer);
    appendAnswerActions(wrap,answer,usage);
  }
  return el;
}
function paintThread(){
  $('tutorMessages').replaceChildren();
  for(const turn of thread?.turns||[])message(turn.question,turn.answer,turn.usage);
}
function setQuestion(value){
  ask.value=value;
  ask.style.height='auto';ask.style.height=Math.min(ask.scrollHeight,105)+'px';
  $('askSend').disabled=!value.trim()||!thread?.turns.length;
}
async function generate(question=''){
  if(pending||!preview||!target)return;
  const model=profile($('tutorModel').value);
  if(!model)return configure();
  const language=$('tutorLang').value;
  if(!question){
    thread={id:uuid(),key:identity(),target,source:preview,model:model.id,version:model.version,
            label:model.name,language,focus:preview.focus,turns:[],time:book.rows[target.first].start};
    scroll.scrollTop=0;
  }
  if(thread.key!==identity())return;
  const task=pending=new AbortController();
  let output='', buffered='', rafId=0, startedTyping=false;
  const recent=thread.turns.length<=8?thread.turns:[thread.turns[0],...thread.turns.slice(-7)];
  const history=recent.filter(t=>t.answer&&t.answer.trim()).map(({question,answer})=>({
    question,answer:[...answer].length>6000?[...answer].slice(0,6000).join(''):answer
  }));
  const data={...target,digest:preview.digest,language,profile:model.id,version:model.version,history,question};
  setQuestion('');setHint();paintThread();
  const body=message(question,'');
  const streamNode=document.createTextNode('');
  body.append(streamNode);
  const thinking=!!model.effort&&model.effort!=='none';
  $('tutorProgress').querySelector('b').textContent=thinking?'正在结合语境思考…':question?'正在结合上文回答…':'正在看原句…';
  setBusy();
  if(question)bottom();
  const flushStream=()=>{
    rafId=0;
    if(!buffered||task!==pending)return;
    const follow=question&&(scroll.scrollHeight-scroll.scrollTop-scroll.clientHeight<60);
    streamNode.appendData(buffered);
    buffered='';
    if(!startedTyping){
      startedTyping=true;
      $('tutorProgress').hidden=true;
      body.classList.add('typing');
    }
    if(follow)bottom();
  };
  try{
    const usage=await consume('/api/'+target.key+'/explain',data,task,piece=>{
      if(task!==pending)return;
      output+=piece;buffered+=piece;
      if(!rafId)rafId=requestAnimationFrame(flushStream);
    });
    if(rafId){cancelAnimationFrame(rafId);rafId=0}
    if(task!==pending)return;
    const finalAnswer=output.trim();
    if(!finalAnswer)throw new Error('模型未返回内容，请重试。');
    thread.turns.push({question,answer:finalAnswer,usage});
    if(thread.turns.length>24){
      thread.turns.splice(1,1);
      remember();paintThread();
    }else{
      remember();
      body.classList.remove('typing');
      renderText(body,finalAnswer);
      appendAnswerActions(body.parentElement,finalAnswer,usage);
    }
  }catch(err){
    if(rafId){cancelAnimationFrame(rafId);rafId=0}
    if(task!==pending)return;
    paintThread();if(!ask.value.trim())setQuestion(question);
    setHint(task.signal.aborted?'已停止回复，本次内容不会用作后续上下文。':
      (err instanceof TypeError?'无法连接精读服务，请检查网络或服务状态。':err.message),
      '重试',()=>generate(question));
  }finally{
    if(task===pending){
      const follow=scroll.scrollHeight-scroll.scrollTop-scroll.clientHeight<120;
      pending=null;setBusy();
      if(question&&(follow||!hint.hidden))bottom();
      if(!ask.disabled&&matchMedia('(pointer:fine)').matches)ask.focus({preventScroll:true});
    }
  }
}

function chooseThread(run=false){
  if(!preview||pending)return;
  const model=profile($('tutorModel').value);
  thread=model?readThreads().find(t=>t.key===identity()):null;
  paintThread();setQuestion('');setHint();
  if(!model&&settings.profiles.length){
    setHint('请选择本次讲解的模型，或在设置中指定默认模型。','选择默认模型',()=>configure('tutor'));
  }else if(!model){
    setHint('在设置中添加讲解模型，返回后会保留这段日文。','设置模型',configure);
  }else if(!thread){
    if(run){generate();return}
    setHint('使用 '+model.name+' · '+settings.languages[$('tutorLang').value]+' 开始新对话。','开始讲解',()=>generate());
  }
  setBusy();scroll.scrollTop=0;
}
function populate(model,language){
  const models=Object.fromEntries(settings.profiles.map(p=>[p.id,p.name]));
  choices($('tutorModel'),!settings.profiles.length?{'':'尚未配置模型'}:model?models:{'':'选择模型',...models},model);
  choices($('tutorLang'),settings.languages,language);
}
async function begin(data,existing=null,run=true){
  const round=++epoch;
  pending?.abort();pending=null;
  thread=null;preview=null;target=null;
  clipAudio.pause();setQuestion('');setHint();paintThread();
  $('tutorSource').hidden=true;
  $('askSecond').hidden=true;
  $('tutorProgress').hidden=false;
  $('tutorProgress').querySelector('b').textContent='正在核对原文…';
  $('followPrompts').hidden=true;
  $('askStop').hidden=true;$('askSend').hidden=false;
  ask.disabled=true;
  for(const id of ['tutorModel','tutorLang','newAnswer','askSend','showThreads','configureTutor'])$(id).disabled=true;
  try{
    const options=await api(profileEndpoint);
    if(round!==epoch||!dialog.open)return;
    settings=options;
    if(!updateReader(options))run=false;
    target={...data,nearby:existing?data.nearby:settings.nearby};
    const ctx=await api('/api/'+target.key+'/context','POST',target);
    if(round!==epoch||!dialog.open)return;
    preview=ctx;
    showNeighbors=false;$('tutorSource').hidden=false;showSource();
    const which=existing&&profile(existing.model)?existing.model:settings.active;
    populate(which,existing?.language||settings.language);
    if(existing&&existing.key!==identity()){
      thread=existing;paintThread();setBusy();
      setHint('原文、模型或上下文已变化。可阅读旧对话，重新讲解后再追问。','重新讲解',()=>chooseThread(true));
      $('followPrompts').hidden=true;
      return;
    }
    if(existing){
      thread=existing;paintThread();setBusy();bottom();
    }else chooseThread(run);
  }catch(e){
    if(round!==epoch)return;
    $('tutorProgress').hidden=true;
    $('showThreads').disabled=false;
    $('configureTutor').disabled=false;
    if(existing?.source){
      thread=existing;paintThread();
      if(settings)populate(existing.model,existing.language);
      $('newAnswer').hidden=true;
      $('sourceSentence').replaceChildren(document.createTextNode(existing.source.before),
        make('mark','',existing.source.focus),document.createTextNode(existing.source.after));
      for(const id of ['sourceForms','moreContext','tutorAudio','quotePrev','quoteNext'])$(id).hidden=true;
      $('sourceTime').textContent=time(existing.time);$('sourceTag').textContent='对话存档';
      $('tutorSource').hidden=false;
      setHint('当前原文无法匹配，已打开当时的记录。请重新选择原文以发起新对话。');
      return;
    }
    setHint(e.message,'关闭',()=>dialog.close());
  }
}
function invoke(saved){
  if(openDialog())return;
  try{
    const data=saved||selection()||wholeLine();
    if(data.key!==book.id||data.track!==book.track)throw new Error('字幕已有变化，请重新选择。');
    hideBubble();pause();window.KarasuReader?.cancelScan();
    openDlg('tutorDlg');begin(data).catch(()=>{});
  }catch(e){toast(e.message)}
}
dialog.addEventListener('close',()=>{
  // The native close event can run after the next dialog has already opened.
  if(dialog.open)return;
  ++epoch;pending?.abort();pending=null;
  clipAudio.pause();clipAudio.removeAttribute('src');clipAudio.load();
  setQuestion('');setHint();thread=null;target=null;preview=null;
});
$('tutorModel').onchange=()=>chooseThread(false);
$('tutorLang').onchange=()=>chooseThread(false);
function hostLabel(raw){
  try{const u=new URL(raw);return u.hostname||raw}catch{return raw}
}
$('askSecond').onclick=()=>{
  const second=secondModel(),current=profile($('tutorModel').value);
  if(!second||pending)return;
  if(second.base!==current?.base&&!confirm('将同一选段和上下文发送到 '+hostLabel(second.base)+' 由 '+second.name+' 单独讲解？不会发送已有对话。'))return;
  $('tutorModel').value=second.id;
  chooseThread(true);
};
$('newAnswer').onclick=()=>{if(!pending&&preview)generate()};
$('askStop').onclick=()=>pending?.abort();
ask.oninput=()=>{
  ask.style.height='auto';ask.style.height=Math.min(ask.scrollHeight,105)+'px';
  $('askSend').disabled=!ask.value.trim()||!thread?.turns.length;
};
ask.onkeydown=e=>{
  if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&e.keyCode!==229){
    e.preventDefault();if(!pending)$('askTutor').requestSubmit();
  }
};
$('askTutor').onsubmit=e=>{
  e.preventDefault();
  if(!pending&&thread?.turns.length&&ask.value.trim())generate(ask.value.trim());
};
$('followPrompts').onclick=e=>{
  const btn=e.target.closest('button');
  if(btn&&!pending)generate(btn.textContent);
};
function historyDialog(){
  const items=readThreads().filter(t=>t.target.key===book.id&&t.target.track===book.track);
  const root=$('threadList');
  root.replaceChildren();
  if(!items.length)root.append(make('p','fine','还没有对话。选中日文，点击「AI 讲解」即可开始。'));
  for(const t of items){
    const entry=make('div','threadEntry'), resume=make('button');
    const summary=make('b','',t.focus);summary.lang='ja';
    resume.append(summary,make('small','',time(t.time)+' · '+t.label+' · '+Math.max(0,t.turns.length-1)+' 次追问'));
    resume.onclick=()=>{
      $('threadsDlg').close();
      if(!dialog.open)openDlg('tutorDlg');
      begin(t.target,t,false).catch(()=>{});
    };
    const remove=iconButton('trash','删除对话');
    remove.onclick=()=>{
      if(!confirm('删除此段讲解和所有追问？'))return;
      saveThreads(readThreads().filter(x=>x.id!==t.id));
      if(thread?.id===t.id)chooseThread(false);
      historyDialog();
    };
    entry.append(resume,remove);root.append(entry);
  }
  if(!$('threadsDlg').open)openDlg('threadsDlg');
}
$('showThreads').onclick=historyDialog;
$('recentTutor').onclick=historyDialog;

})();
