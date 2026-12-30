'use strict';

// Poll only the visible panel. Copy a fixed set of fields from the displayed
// snapshot so a refresh cannot change the content halfway through a copy.
function logPanel(notify){
  let showing=false, live=true, level='all', lesson='', timer, pending, data, rows=[];
  const active=()=>showing&&!document.hidden;
  const labels={info:'信息',warn:'警告',error:'错误'};
  const stamp=new Intl.DateTimeFormat('zh-CN',{hour12:false,hour:'2-digit',minute:'2-digit',second:'2-digit'});
  const today=()=>new Date().toDateString();
  function runtime(){
    return 'Karasu '+data.version+(data.integrated?' · Docker':'');
  }
  function proxy(){return 'YouTube · '+(data.youtubeProxy?'已配置代理':'直连')}
  function meta(e){
    const values=[e.code];
    if(e.http)values.push('HTTP '+e.http);
    if(e.exit)values.push('exit '+e.exit);
    if(e.ms)values.push(e.ms<1000?e.ms+' ms':(e.ms/1000).toFixed(2)+' s');
    return values.join(' · ');
  }
  function draw(){
    const list=$('logEntries');
    $('logScope').hidden=!lesson;
    for(const b of $('logLevels').children){
      const selected=b.dataset.level===level;
      b.classList.toggle('selected',selected);
      b.setAttribute('aria-pressed',String(selected));
    }
    if(!data)return;
    $('logVersion').textContent=runtime();
    $('logProxy').textContent=proxy();
    $('logLimit').textContent=data.limit;
    rows=data.events.filter(e=>(!lesson||lesson===e.lesson)&&(level==='all'||e.level===level));
    $('logCount').textContent=rows.length+' 条';
    $('copyLogs').disabled=!rows.length;
    $('logEmpty').hidden=!!rows.length;
    $('logEmpty').textContent=lesson&&level==='all'?'本次启动后还没有这门课的记录。返回课程重试，或取消「本课」筛选。':'当前筛选下暂无记录。';
    const day=today();
    list.replaceChildren(...rows.map(e=>{
      const at=new Date(e.at);
      const safeLevel=Object.hasOwn(labels,e.level)?e.level:'info';
      const el=make('li','logEvent '+safeLevel);
      const when=make('time','',stamp.format(at));
      when.dateTime=e.at;when.title=at.toLocaleString('zh-CN');
      if(at.toDateString()!==day)when.prepend(make('span','',at.toLocaleDateString('zh-CN')));
      const content=make('div','logBody'),line=make('div','logLine');
      line.append(make('span','logBadge',labels[safeLevel]),make('strong','',e.area),make('span','logCode',meta(e)));
      content.append(line,make('p','',e.message));
      el.append(when,content);
      return el;
    }));
  }
  function schedule(){
    clearTimeout(timer);
    if(active()&&live)timer=setTimeout(refresh,3000);
  }
  async function refresh(){
    if(!active()||pending)return;
    clearTimeout(timer);
    const controller=pending=new AbortController();
    const deadline=setTimeout(()=>controller.abort(),10000);
    $('refreshLogs').disabled=true;
    try{
      const body=await api('/api/debug/logs','GET',null,false,{signal:controller.signal,cache:'no-store'});
      if(pending!==controller)return;
      $('logError').hidden=true;
      const previous=data?.events[0], current=body.events[0];
      if(!data||previous?.at!==current?.at||previous?.seq!==current?.seq||body.version!==data.version||body.youtubeProxy!==data.youtubeProxy){
        data=body;draw();
      }
    }catch{
      if(pending!==controller)return;
      $('logError').textContent=data?'刷新失败，当前为上次的记录。请检查连接后重试。':'无法读取日志。请检查连接或刷新页面。';
      $('logError').hidden=false;
      if(!data)$('logEmpty').hidden=true;
    }finally{
      clearTimeout(deadline);
      if(pending===controller){
        pending=null;$('refreshLogs').disabled=false;schedule();
      }
    }
  }
  function stop(){
    clearTimeout(timer);
    pending?.abort();pending=null;$('refreshLogs').disabled=false;
  }
  $('logLevels').onclick=e=>{
    const b=e.target.closest('button[data-level]');
    if(b){level=b.dataset.level;draw()}
  };
  $('liveLogs').onclick=()=>{
    live=!live;
    $('liveLogs').setAttribute('aria-pressed',String(live));
    $('liveLogs').title=live?'暂停自动刷新':'开启自动刷新';
    if(live)refresh();else stop();
  };
  $('refreshLogs').onclick=refresh;
  $('copyLogs').onclick=async()=>{
    const text=[runtime(),proxy(),...rows.map(e=>[e.at,labels[Object.hasOwn(labels,e.level)?e.level:'info'],e.area,meta(e),e.message].join('  '))].join('\n');
    const count=rows.length;
    try{await navigator.clipboard.writeText(text);notify('已复制 '+count+' 条日志')}
    catch{notify('无法访问剪贴板，请手动选择日志复制。')}
  };
  document.addEventListener('visibilitychange',()=>{
    if(!active())stop();
    else if(live||!data)refresh();
  });
  window.addEventListener('pagehide',stop);
  return {show(on,id){
    showing=on;
    if(!on){stop();return}
    if(id!==lesson){level='all';lesson=id}
    draw();refresh();
  }};
}
