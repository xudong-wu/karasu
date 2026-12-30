'use strict';
(()=>{
  const dlg=$('libraryDlg'), manager=$('manageDlg'), shelf=$('shelf'), query=$('shelfSearch');
  const limit=30;
  let view='lessons', page={items:[],queue:{}}, inbox={items:[]}, snapshot='', seq=0, timer, offset=0;
  let lastRequest='';
  let selected=null, submitting=false, noticeUntil=0, choosing=false, loadingFirst=false;
  const tabs=[...$('libraryTabs').children];
  const status=msg=>{$('shelfStatus').textContent=msg};
  const announce=msg=>{status(msg);noticeUntil=Date.now()+3200};
  function action(label,symbol,fn,cls=''){
    const b=make('button',cls);
    b.type='button';b.title=label;b.setAttribute('aria-label',label);setIcon(b,symbol);
    b.onclick=fn;return b;
  }
  function art(name){
    const el=make('span','lessonIcon');setIcon(el,name);return el;
  }
  function lessonRow(item){
    const archived=view==='trash', busy=item.state==='working', active=item.id===book?.id;
    const line=make('div','shelfItem'+(active?' current':''));
    line.dataset.id=item.id;
    const info=make(archived?'div':'button','itemInfo');
    info.append(art(item.mode==='subtitles'?'file':'film'));
    const text=make('span','itemCopy'), title=make('strong','',item.title);
    const detail=item.state==='ready'?
      [item.mode==='subtitles'?'仅字幕':time(item.duration),item.count+' 行',item.source].filter(Boolean).join(' · '):
      item.message||(busy?'处理中':'请检查文件');
    const size=item.storedBytes&&!busy?' · '+formatBytes(item.storedBytes):'';
    text.append(title,make('small',item.state,detail+size));info.append(text);line.append(info);
    if(archived){
      const restore=action('恢复 · '+item.title,'restore',()=>confirm('restore',item),'restoreLesson');
      restore.append('恢复');
      line.append(restore,action('永久删除 · '+item.title,'trash',()=>confirm('purge',item),'removeLesson'));
    }else{
      if(active)info.setAttribute('aria-current','true');
      info.onclick=()=>{choosing=true;dlg.close();load(item.id).catch(err=>toast(err.message))};
      if(busy){
        const label={queued:'排队中',retry:'等待重试',running:'处理中',cancelling:'取消中'};
        line.append(make('span','workingFlag',label[item.phase]||'处理中'));
        if(item.jobId&&item.phase!=='cancelling')line.append(jobButton(item,true));
      }else {
        if(['error','cancelled'].includes(item.state)&&item.mode!=='subtitles')line.append(jobButton(item,false));
        if(item.original){
          const download=make('a','button original');
          download.href='/api/'+item.id+'/original';download.download='';
          download.title='下载原件 '+item.original.slice(1).toUpperCase()+' · '+item.title;
          download.setAttribute('aria-label',download.title);setIcon(download,'download');
          line.append(download);
        }
        line.append(action('重命名 · '+item.title,'edit',()=>confirm('rename',item),'renameLesson'),
          action('移到回收站 · '+item.title,'trash',()=>confirm('remove',item),'removeLesson'));
      }
    }
    return line;
  }
  function jobButton(item,cancel){
    const b=make('button','jobAction',cancel?'取消':'重试');
    b.setAttribute('aria-label',b.textContent+'处理 · '+item.title);
    b.onclick=async()=>{
      b.disabled=true;
      try{await changeJob(item,cancel);noticeUntil=0}
      catch(err){announce(err.message)}
      finally{b.disabled=false;lastRequest='';update()}
    };
    return b;
  }
  function pendingRow(item){
    const line=make('div','shelfItem incoming');
    const info=make('div','itemInfo'), text=make('span','itemCopy');
    for(const name of item.names)text.append(make('strong','',name));
    text.append(make('small',item.state,formatBytes(item.size)+' · '+item.message));
    info.append(art(item.state==='error'?'help':'inbox'),text);
    line.append(info);
    return line;
  }
  function render(){
    const watching=view==='inbox';
    const term=query.value.trim().toLocaleLowerCase();
    const filtered=watching?inbox.items.filter(v=>v.names.join(' ').toLocaleLowerCase().includes(term)):page.items;
    const total=watching?filtered.length:page.total;
    $('shelfPages').hidden=watching||total<=limit;
    $('shelfPrev').disabled=offset===0;
    $('shelfNext').disabled=offset+limit>=total;
    $('shelfPage').textContent=(Math.floor(offset/limit)+1)+' / '+Math.max(1,Math.ceil(total/limit));
    $('inboxInfo').hidden=!watching;
    $('trashInfo').hidden=view!=='trash';
    $('shelfInbox').hidden=watching||!inbox.enabled;
    query.placeholder=watching?'搜索文件':'搜索课程';
    tabs.forEach((b,i)=>{
      const value=[page.lessons,inbox.items.length,page.trash][i];
      b.lastElementChild.textContent=value?String(value):'';
      b.setAttribute('aria-pressed',String(b.dataset.view===view));
    });
    if(Date.now()>=noticeUntil){
      const size=watching?filtered.reduce((n,v)=>n+(v.size||0),0):page.bytes;
      const count=total+(watching?' 组文件':' 门课程')+(size?' · '+formatBytes(size):'');
      const q=page.queue;
      const jobs=view==='lessons'&&(q.running||q.waiting)?
        ' · 运行 '+q.running+'/'+q.workers+' · 等待 '+q.waiting+(q.delayed?'（含 '+q.delayed+' 项重试）':''):'';
      status((term?'找到 ':'')+count+jobs);
    }
    // Polling should leave focus and scroll untouched when nothing changed.
    const key=watching
      ?JSON.stringify([view,term,inbox.enabled,filtered])
      :[view,term,book?.id||'',inbox.enabled,page.revision,offset,page.total,filtered.length].join('|');
    if(key===snapshot)return;
    snapshot=key;
    const current=document.activeElement;
    const focusId=current?.closest('.shelfItem')?.dataset.id;
    const rows=filtered.map(watching?pendingRow:lessonRow);
    if(!rows.length){
      const state=make('div','shelfEmpty');
      const message=term?'没有匹配的结果':watching?(inbox.enabled?'正在等待新文件':'收件箱已停用'):
        view==='trash'?'回收站是空的':'还没有课程';
      state.append(art(term?'search':watching?'inbox':view==='trash'?'trash':'books'),make('strong','',message));
      if(!term&&view==='lessons')state.append(make('small','','点击「导入」选择视频或字幕。'));
      rows.push(state);
    }
    shelf.replaceChildren(...rows);
    if(focusId){
      const row=rows.find(el=>el.dataset.id===focusId);
      const btn=row&&[...row.querySelectorAll('button,a.original')].find(b=>b.className===current.className);
      (btn||tabs.find(b=>b.dataset.view===view)).focus({preventScroll:true});
    }
  }
  function folders(data){
    const {enabled,message}=inbox;
    const pathBox=$('folderPaths');
    $('watchStatus').textContent=!enabled?'自动导入已停用':message?'需要检查':'正在监听';
    $('watchStatus').classList.toggle('paused',!enabled||!!message);
    $('scanInbox').hidden=!enabled;
    const hint=enabled?'视频与同名 SRT 或 VTT 放在一起。文件稳定 6 秒后入库，也可单独放字幕。原件随课程保存。':
      '将 KARASU_INBOX 设为专用目录并重启服务即可启用。';
    $('watchHelp').textContent=(message||hint)+(enabled&&data.remote?' 视频及配套字幕会发往已配置的处理机。':'')+
      (enabled?inferenceNotice(data.limits,'auto',data.language):'');
    const paths=[['收件箱',data.inboxDir||'KARASU_INBOX'],['课程存储',data.processedDir||'KARASU_PROCESSED']];
    if(pathBox.dataset.key===JSON.stringify(paths))return;
    pathBox.dataset.key=JSON.stringify(paths);
    pathBox.replaceChildren();
    for(const [title,path] of paths){
      const value=make('dd'), code=make('code','',path);
      value.append(code);
      if(path.includes('/')){
        value.append(action('复制'+title+'路径','copy',async()=>{
          try{await navigator.clipboard.writeText(path);announce('已复制'+title+'路径')}
          catch{announce('无法访问剪贴板，请直接选择路径复制。')}
        }));
      }
      pathBox.append(make('dt','',title),value);
    }
  }
  async function update(){
    clearTimeout(timer);
    if(!dlg.open||manager.open||document.hidden)return;
    const ticket=++seq;
    const params=new URLSearchParams({view:view==='trash'?'trash':'lessons',limit,offset,
      q:view==='inbox'?'':query.value.trim(),active:book?.id||''});
    const key=params.toString();
    try{
      let c, next;
      if(key!==lastRequest){
        [c,next]=await Promise.all([api('/api/inbox'),api('/api/shelf?'+key)]);
      }else{
        c=await api('/api/inbox');
        if(ticket!==seq||!dlg.open||manager.open)return;
        next=c.revision!==page.revision?await api('/api/shelf?'+key):page;
      }
      if(ticket!==seq||!dlg.open||manager.open)return;
      lastRequest=key;
      page=next;offset=page.offset;inbox=c.inbox;
      folders(c);
      if(book&&params.get('active')===book.id){
        if(page.active&&book.title!==page.active.title)window.KarasuReader.setTitle(page.active.title);
        if(!page.active)window.KarasuReader.clearReader();
      }
      render();
    }catch(err){if(ticket===seq)announce(err.message)}
    finally{
      if(ticket===seq&&dlg.open&&!manager.open&&!document.hidden)timer=setTimeout(update,2400);
    }
  }
  document.addEventListener('visibilitychange',()=>{
    if(document.hidden)clearTimeout(timer);
    else if(dlg.open&&!manager.open)update();
  });
  function switchView(next){
    view=next;
    pick('libraryTabs',tabs.find(b=>b.dataset.view===next));
    query.value='';$('libraryBody').scrollTop=0;
    offset=0;noticeUntil=0;
    shelf.replaceChildren();snapshot='';lastRequest='';
    $('shelfPages').hidden=$('inboxInfo').hidden=$('trashInfo').hidden=true;
    status('正在读取…');
    if(dlg.open)update();
  }
  function openLibrary(next){
    choosing=false;switchView(next);
    openDlg('libraryDlg');update();
  }
  function confirm(kind,item){
    const titles={rename:'重命名课程',remove:'移到回收站？',restore:'恢复课程？',purge:'永久删除课程？'};
    const buttons={rename:'保存名称',remove:'移到回收站',restore:'恢复课程',purge:'永久删除'};
    const descriptions={
      rename:'链接、阅读进度和字幕版本都会保留。',
      remove:'「'+item.title+'」及其原始文件、音频和字幕将移到回收站，可随时恢复。',
      restore:'恢复「'+item.title+'」的原始文件、字幕和收藏。原链接仍然有效。',
      purge:'「'+item.title+'」的原件、音频、字幕、收藏和本浏览器中的相关对话都会删除。此操作无法撤销，已保存的 Anki 卡片不受影响。'
    };
    selected={kind,item};
    $('manageTitle').textContent=titles[kind];$('confirmChange').textContent=buttons[kind];
    $('manageDescription').textContent=descriptions[kind];$('manageError').hidden=true;
    $('renameField').hidden=$('renameTitle').disabled=kind!=='rename';
    $('renameTitle').value=item.title;
    $('confirmChange').className=kind==='purge'||kind==='remove'?'primary':'dark';
    clearTimeout(timer);++seq;openDlg('manageDlg');
    if(kind==='rename'){$('renameTitle').focus();$('renameTitle').select()}
    else $('cancelChange').focus();
  }
  function forget(id){
    removeStore('kotobaMark-'+id);
    try{
      const threads=JSON.parse(readStore(historyKey)||'[]');
      if(Array.isArray(threads))writeStore(historyKey,JSON.stringify(threads.filter(t=>t.target?.key!==id)));
    }catch{}
    const pos=savedPosition();
    if(pos?.id===id)removeSession(returnKey);
  }
  $('manageForm').onsubmit=async event=>{
    event.preventDefault();
    if(!selected||submitting)return;
    const {kind,item}=selected;
    const {id,title:expected}=item;
    const active='/api/library/'+id, removed='/api/trash/'+id;
    $('manageError').hidden=true;
    submitting=true;$('confirmChange').disabled=true;
    try{
      let msg;
      if(kind==='rename'){
        const result=await api(active,'PATCH',{expected,title:$('renameTitle').value});
        if(book?.id===id)window.KarasuReader.setTitle(result.title);
        item.title=result.title;
        msg='课程已重命名';
      }else if(kind==='remove'){
        await api(active,'DELETE',{expected});
        if(book?.id===id)window.KarasuReader.clearReader();
        msg='已移到回收站';
      }else if(kind==='restore'){
        await api(removed+'/restore','POST',{expected});
        msg='已恢复到全部课程';
      }else{
        await api(removed,'DELETE',{expected,confirm:true});
        forget(id);msg='已永久删除';
      }
      if(kind==='rename'){query.value='';offset=0}
      lastRequest='';
      announce(msg);manager.close();
    }catch(err){
      $('manageError').textContent=err.message;$('manageError').hidden=false;
    }finally{submitting=false;$('confirmChange').disabled=false}
  };
  manager.addEventListener('close',()=>{selected=null;update()});
  manager.addEventListener('cancel',e=>{if(submitting)e.preventDefault()});
  manager.addEventListener('click',e=>{
    if(submitting&&(e.target===manager||e.target.closest('.close,[data-close]')))e.stopImmediatePropagation();
  },true);
  dlg.addEventListener('close',()=>{
    ++seq;clearTimeout(timer);
    if(!choosing&&!book&&page.lessons&&!openDialog()){
      loadFirst().catch(e=>toast(e.message));
    }
  });
  for(const btn of tabs)btn.onclick=()=>switchView(btn.dataset.view);
  query.oninput=()=>{
    ++seq;clearTimeout(timer);offset=0;
    $('libraryBody').scrollTop=0;
    if(view==='inbox'){render();return}
    timer=setTimeout(update,180);
  };
  function turnPage(delta){
    offset=Math.max(0,offset+delta*limit);
    $('libraryBody').scrollTop=0;
    $('shelfPrev').disabled=$('shelfNext').disabled=true;
    update();
  }
  on('shelfPrev',()=>turnPage(-1));
  on('shelfNext',()=>turnPage(1));
  on('library',()=>openLibrary('lessons'));
  window.addEventListener('karasu:library',e=>openLibrary(e.detail==='library'?'lessons':e.detail));
  window.addEventListener('hashchange',()=>{
    const name=location.hash.slice(1);
    if(!['library','inbox','trash'].includes(name)||openDialog())return;
    history.replaceState(null,'',book?'#'+book.id:location.pathname);
    openLibrary(name==='library'?'lessons':name);
  });
  on('libraryImport',()=>{dlg.close();return openImport()});
  on('importInbox',()=>{$('importDlg').close();openLibrary('inbox')});
  on('shelfInbox',()=>switchView('inbox'));
  on('scanInbox',async()=>{
    $('scanInbox').disabled=true;
    try{
      await api('/api/inbox/retry','POST',{});
      announce('正在重新检查文件');clearTimeout(timer);timer=setTimeout(update,350);
    }finally{$('scanInbox').disabled=false}
  });
  // Automatically leave the welcome screen after the first unattended
  // import. Never switch away from an open lesson or steal dialog focus.
  const idle=()=>!document.hidden&&!book&&!$('empty').hidden&&!openDialog();
  let welcomeTimer=0;
  async function loadFirst(){
    if(loadingFirst)return;
    loadingFirst=true;
    try{
      const ticket=window.KarasuReader.getLoadSeq();
      const [first]=(await api('/api/shelf?limit=1')).items;
      if(first&&idle()&&ticket===window.KarasuReader.getLoadSeq())await load(first.id);
    }finally{loadingFirst=false}
  }
  function scheduleWelcome(){
    clearTimeout(welcomeTimer);
    if(!book&&!document.hidden)welcomeTimer=setTimeout(()=>{
      if(idle())loadFirst().catch(()=>{});
      scheduleWelcome();
    },3500);
  }
  new MutationObserver(scheduleWelcome).observe($('empty'),{attributes:true,attributeFilter:['hidden']});
  document.addEventListener('visibilitychange',scheduleWelcome);
  scheduleWelcome();
})();
