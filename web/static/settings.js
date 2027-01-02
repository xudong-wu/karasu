'use strict';
(()=>{
const panels=[...document.querySelectorAll('[data-panel]')];
const links=[...$('sections').querySelectorAll('a')];
const dialog=$('profilesDlg');
const form=$('modelForm');
const provider=$('providerType');
let settings, editing, testing, showing, timer, saving=false, suggested='';
const position=savedPosition();
if(position){
  for(const id of ['returnReader','returnHome'])$(id).href='/#'+position.id;
  if(position.discussion)$('returnReader').lastChild.textContent='返回讲解';
}
function notify(text){
  clearTimeout(timer);
  $('toast').textContent=text;
  $('toast').hidden=false;
  timer=setTimeout(()=>$('toast').hidden=true,2200);
}
function status(el,message,kind=''){
  el.textContent=message;
  el.hidden=!message;
  el.className=kind;
}
function closeEditor(){
  $('providerKey').value='';
  editing=null;
  dialog.close();
}
const logs=logPanel(notify);
function route(){
  const scope=/^#logs\/([0-9a-f]{12})$/.exec(location.hash);
  const guideTopic=location.hash==='#guide/youtube'?'guideYoutube':'';
  const name=scope?'logs':guideTopic?'guide':location.hash.substring(1);
  const section=panels.find(p=>p.dataset.panel===name)||panels[0];
  if(showing!==section){
    if(dialog.open)closeEditor();
    testing?.abort();
    for(const panel of panels)panel.hidden=panel!==section;
    for(const a of links){
      if(a.hash==='#'+section.dataset.panel){
        a.setAttribute('aria-current','page');
      }else a.removeAttribute('aria-current');
    }
    const title=section.querySelector('h1');
    document.title=title.textContent+' · Karasu 设置';
    if(showing)title.focus({preventScroll:true});
    showing=section;
    window.scrollTo({top:0,behavior:'instant'});
  }
  if(guideTopic)$(guideTopic)?.scrollIntoView({behavior:'smooth',block:'start'});
  logs.show(section.dataset.panel==='logs',scope?.[1]||'');
}
window.addEventListener('hashchange',route);
window.addEventListener('pageshow',e=>{if(e.persisted)location.reload()});
window.addEventListener('pagehide',()=>{testing?.abort();$('providerKey').value=''});
document.addEventListener('keydown',e=>{
  if(e.key!=='Escape'||dialog.open||e.isComposing||e.keyCode===229)return;
  if(e.target?.closest('input,textarea,select,[contenteditable]'))return;
  const saveRec=$('saveRecognition');
  if(saveRec&&!saveRec.disabled&&showing?.dataset.panel==='recognition')return;
  $('returnReader').click();
});
route();

// Device preferences are kept separate from the model store.
const prefs=readerOptions();
function displayReader(){
  applyType(prefs);
  $('size').value=prefs.font;
  $('fontValue').textContent=prefs.font+' px';
  $('follow').checked=prefs.follow;
  $('lead').value=prefs.pre;$('tail').value=prefs.post;
  $('leadLabel').textContent=prefs.pre.toFixed(2)+' 秒';
  $('tailLabel').textContent=prefs.post.toFixed(2)+' 秒';
  for(const [id,key] of [['typeChoice','type'],['spacingChoice','spacing']]){
    for(const option of $(id).children){
      const current=option.dataset.choice===prefs[key];
      option.classList.toggle('selected',current);
      option.setAttribute('aria-pressed',String(current));
    }
  }
}
function saveReader(){
  const ok=[
    writeStore('kotobaFont',String(prefs.font)),
    writeStore('karasuType',prefs.type),
    writeStore('karasuSpacing',prefs.spacing),
    writeStore('karasuFollow',prefs.follow?'on':'off'),
    writeStore('kotobaPre',String(prefs.pre)),
    writeStore('kotobaPost',String(prefs.post))
  ].every(Boolean);
  if(!ok)notify('浏览器无法保存设置，请检查存储权限。');
  displayReader();
}
for(const [id,key] of [['size','font'],['lead','pre'],['tail','post']]){
  $(id).oninput=()=>{prefs[key]=+$(id).value;saveReader()};
}
for(const [id,key] of [['typeChoice','type'],['spacingChoice','spacing']]){
  $(id).onclick=e=>{
    const value=e.target.closest('button')?.dataset.choice;
    if(value){prefs[key]=value;saveReader()}
  };
}
$('follow').onchange=()=>{prefs.follow=$('follow').checked;saveReader()};
$('resetReader').onclick=()=>{
  Object.assign(prefs,{font:19,type:'sans',spacing:'standard',pre:.1,post:.15,follow:true});
  saveReader();notify('阅读与播放设置已恢复默认');
};
displayReader();

async function bridge(){
  $('checkBridge').disabled=true;
  try{
    const info=await api('/api/bridge/status');
    $('autoRow').hidden=!info.enabled;
    $('autoAudio').checked=prefs.auto;
    $('bridgeStatus').className='pill'+(info.ready?' ok':'');
    $('bridgeStatus').textContent=info.ready?'已连接':info.enabled?'未连接':'独立部署';
    $('bridgeDescription').textContent=info.ready?'已检测到同一台电脑上的 Anki 插件。':
      info.enabled?'打开 Anki 并加载插件后重试。':'此服务与 Anki 分开运行。可用 Yomitan 取词，并下载 MP3。自动附加需使用桌面模式。';
  }catch(e){
    $('autoRow').hidden=true;
    $('bridgeStatus').textContent='暂不可用';
    $('bridgeDescription').textContent=e.message;
  }finally{$('checkBridge').disabled=false}
}
$('checkBridge').onclick=bridge;
$('autoAudio').onchange=()=>{
  prefs.auto=$('autoAudio').checked;
  writeStore('kotobaYomitan',prefs.auto?'on':'off');
  notify(prefs.auto?'已开启整句原声':'已关闭自动附加原声');
};
function historyInfo(){
  let n=0;
  try{n=JSON.parse(readStore(historyKey)||'[]').length||0}catch{}
  $('historyInfo').textContent='已保存 '+n+' 段，最多保留 20 段。清空后不影响课程和 Anki 笔记。';
  $('clearHistory').disabled=!n;
}
$('clearHistory').onclick=()=>{
  if(!confirm('清空此浏览器中的全部讲解对话？这项操作无法撤销。'))return;
  removeStore(historyKey);removeSession(returnKey);historyInfo();notify('对话记录已清空');
};
historyInfo();
bridge();
api('/api/import/settings').then(info=>{
  const hosts=info.workers.filter(x=>x!=='本机');
  $('videoPolicy').textContent=!info.video?'已关闭视频处理，仍可以导入字幕。':
    !hosts.length?'视频由当前 Karasu 服务处理。链接导入会访问对应的视频网站。':
    '视频和配套字幕通过 SSH 临时传送到 '+hosts.join('、')+'，任务结束后清理工作目录。AI 密钥和笔记不会传送。';
  if(info.video)$('videoPolicy').textContent+=inferenceNotice(info.limits,'combined')||'语音和画面识别在本地完成。';
}).catch(()=>{$('videoPolicy').textContent='暂时无法读取视频处理设置。'});

// Service preferences use the server's revision to prevent stale tabs from
// overwriting another edit. Connection tests only run on an explicit click.
const currentSpec=()=>settings.providers[provider.value];
const profile=id=>settings.profiles.find(p=>p.id===id);
const button=(text,cls,handler)=>{
  const b=make('button',cls,text);b.type='button';b.onclick=handler;return b;
};
function enableActions(on){
  for(const el of document.querySelectorAll('[data-panel="tutor"] select,[data-panel="tutor"] input,[data-panel="models"] button'))el.disabled=!on;
}
function drawModels(){
  const list=$('profiles');
  list.replaceChildren();
  if(!settings.profiles.length){
    const empty=make('div','modelEmpty');
    const symbol=make('i');
    setIcon(symbol,'insight');
    empty.append(symbol,make('strong','','添加第一个讲解模型'),
      make('p','','选择接口类型，填写模型名称和连接信息。没有模型也能使用原稿、词典和回听功能。'));
    list.append(empty);
  }
  for(const p of settings.profiles){
    const row=make('div','providerRow'),info=make('div','modelInfo');
    const symbol=make('i');
    setIcon(symbol,p.base.startsWith('https://')?'insight':'screen');
    const copy=make('div'),name=make('div','modelName');
    name.append(make('strong','',p.name));
    if(p.id===settings.active)name.append(make('span','pill current','默认'));
    else if(p.id===settings.second)name.append(make('span','pill','对照'));
    const preset=settings.providers[p.provider];
    const details=[preset?.name||p.provider,p.model];
    if(p.effort!=='none'&&preset?.efforts?.[p.effort])details.push(preset.efforts[p.effort]);
    if(p.keyFile)details.push('密钥文件');
    else if(p.hasKey)details.push('已存密钥');
    else if(p.base.startsWith('ssh:'))details.push('SSH');
    copy.append(name,make('div','modelDetail',details.join(' · ')));
    info.append(symbol,copy);
    const actions=make('div','modelActions');
    const test=button('测试连接','',()=>testConnection(p));
    test.setAttribute('aria-label','测试连接 · '+p.name);
    const edit=button('编辑','outline',()=>editModel(p));
    edit.setAttribute('aria-label','编辑 · '+p.name);
    actions.append(test,edit);
    row.append(info,actions);list.append(row);
  }
}
function drawPrefs(){
  const models=Object.fromEntries(settings.profiles.map(p=>[p.id,p.name]));
  const active=settings.active;
  $('noModels').hidden=!!settings.profiles.length;
  for(const id of ['defaultRow','comparisonRow','manageModels'])$(id).hidden=!settings.profiles.length;
  choices($('profileLang'),settings.languages,settings.language);
  $('profileNearby').checked=settings.nearby;
  choices($('defaultProfile'),active?models:{'':'请选择模型',...models},active);
  delete models[active];
  choices($('comparisonProfile'),{'':'不使用',...models},settings.second===active?'':settings.second);
  drawModels();
}
async function refresh(){
  enableActions(false);
  try{
    settings=await api(profileEndpoint);
    drawPrefs();
    status($('settingsError'),'');
    enableActions(!saving&&!testing);
    return true;
  }catch(e){
    status($('settingsError'),'无法获取模型设置，请刷新后重试。 '+e.message);
    return false;
  }
}
async function change(data){
  if(saving||!settings)return;
  saving=true;enableActions(false);
  for(const el of form.elements)el.disabled=true;
  let refreshed=true;
  try{
    settings=await api(profileEndpoint,'POST',{...data,revision:settings.revision});
    if(dialog.open)closeEditor();
    status($('settingsError'),'');
    status($('connectionStatus'),'');
    drawPrefs();
    notify(data.action==='delete'?'已删除模型':data.action==='prefer'?'讲解设置已保存':'模型已保存');
  }catch(e){
    if(e.status===409){
      // Do not retry a stale form with the new revision or retain a typed key.
      if(dialog.open)closeEditor();
      refreshed=await refresh();
      if(refreshed&&$('settingsError').hidden)status($('settingsError'),e.message);
    }else if(dialog.open)status($('profileFeedback'),e.message);
    else{drawPrefs();status($('settingsError'),e.message)}
  }finally{
    for(const el of form.elements)el.disabled=false;
    saving=false;enableActions(refreshed&&!!settings&&!testing);
  }
}
function changePreferences(){
  const id=$('defaultProfile').value;
  const compare=$('comparisonProfile').value;
  change({action:'prefer',id,comparison:compare===id?'':compare,language:$('profileLang').value,nearby:$('profileNearby').checked});
}
for(const id of ['profileLang','profileNearby','defaultProfile','comparisonProfile'])$(id).onchange=changePreferences;
async function testConnection(saved){
  if(testing||saving)return;
  const controller=testing=new AbortController();
  enableActions(false);
  const result=$('connectionStatus');
  status(result,'正在测试 '+saved.name+'，只发送一句问候…','busy');
  try{
    const start=performance.now();
    await consume('/api/tutor/test',{profile:saved.id,version:saved.version},controller,()=>{});
    status(result,saved.name+' 连接成功 · '+((performance.now()-start)/1000).toFixed(1)+' 秒','ok');
  }catch(e){status(result,controller.signal.aborted?'':e.message)}
  finally{if(testing===controller){testing=null;enableActions(!!settings&&!saving)}}
}
function updateProvider(){
  const spec=currentSpec(),model=$('presetModel').value,level=$('presetEffort').value;
  $('providerId').readOnly=!!model;
  $('providerIdBox').hidden=!!model;
  if(model)$('providerId').value=model;
  const label=(spec.models?.[model]||'')+(level&&level!=='none'?' · '+spec.efforts[level]:'');
  if(!editing&&(!$('profileName').value||$('profileName').value===suggested))$('profileName').value=label;
  suggested=label;
  $('providerSuffix').textContent=(spec.fixed?'固定地址 · ':'')+'自动追加 '+spec.suffix;
  $('fileKeyBox').hidden=!spec.hasFile;
  $('keyBox').hidden=!spec.supportsKey||$('fileKey').checked;
  $('clearKeyBox').hidden=!editing?.hasKey||$('keyBox').hidden||spec.keyRequired;
  if($('keyBox').hidden)$('providerKey').value='';
  if($('clearKeyBox').hidden)$('clearKey').checked=false;
  $('providerKey').required=!$('keyBox').hidden&&!!spec.keyRequired&&!(editing?.hasKey&&editing.provider===provider.value);
}
function setupProvider(saved){
  const spec=currentSpec();
  $('providerBase').value=saved?.base||spec.base;
  $('providerBase').readOnly=spec.fixed;
  $('providerId').value=saved?.model||spec.defaultModel||'';
  $('providerKey').value='';
  $('providerKey').placeholder=saved?.hasKey?'已保存，留空保留原密钥':spec.keyRequired?'输入此服务的 API 密钥':'此接口支持免密时可留空';
  $('fileKey').checked=spec.hasFile&&(saved?saved.keyFile:true);
  const models=spec.models||{},efforts=spec.efforts||{};
  $('modelChoices').hidden=!Object.keys(models).length;
  $('effortChoices').hidden=!Object.keys(efforts).length;
  $('providerOptions').hidden=$('modelChoices').hidden&&$('effortChoices').hidden;
  choices($('presetModel'),models,saved?.model||spec.defaultModel);
  const ordered=Object.fromEntries(['none','low','high','max',...Object.keys(efforts)].filter(k=>efforts[k]).map(k=>[k,efforts[k]]));
  choices($('presetEffort'),ordered,saved?.effort||'none');
  updateProvider();
}
function editModel(saved=null){
  editing=saved;suggested='';
  $('modelTitle').textContent=saved?'编辑模型':'添加模型';
  $('profileName').value=saved?.name||'';
  $('deleteProfile').hidden=!saved;
  $('makeDefault').checked=!settings.active||saved?.id===settings.active;
  $('makeDefaultBox').hidden=!settings.active||saved?.id===settings.active;
  status($('profileFeedback'),'');
  const keys=Object.keys(settings.providers);
  const initial=saved?.provider||keys.find(id=>settings.providers[id].base.startsWith('http://'))||keys[0];
  choices(provider,Object.fromEntries(keys.map(id=>[id,settings.providers[id].name])),initial);
  setupProvider(saved);
  dialog.showModal();
  (editing?$('profileName'):provider).focus();
}
provider.onchange=()=>setupProvider(editing?.provider===provider.value?editing:null);
$('fileKey').onchange=$('presetModel').onchange=$('presetEffort').onchange=updateProvider;
$('addModel').onclick=()=>editModel();
$('dismissModel').onclick=$('cancelModel').onclick=()=>{if(!saving)closeEditor()};
dialog.oncancel=e=>{e.preventDefault();if(!saving)closeEditor()};
$('deleteProfile').onclick=()=>{
  if(!editing)return;
  const detail=editing.keyFile?'独立密钥文件将保留。':'配置中的密钥也会删除。';
  if(confirm('删除「'+editing.name+'」？'+detail+'已有对话不会被删除。'))change({action:'delete',id:editing.id});
};
form.onsubmit=e=>{
  e.preventDefault();
  const activate=$('makeDefault').checked;
  const spec=currentSpec();
  const data={action:'save',id:editing?.id||'',activate,
    name:$('profileName').value,provider:provider.value,model:$('providerId').value.trim(),
    base:$('providerBase').value.trim(),key:$('providerKey').value.trim(),
    clearKey:$('clearKey').checked||!spec.supportsKey,
    keyFile:spec.hasFile&&$('fileKey').checked,effort:$('presetEffort').value||'none'};
  if(activate&&editing?.id===settings.second)data.second=false;
  change(data);
};

// Optional YouTube Netscape cookies stored privately in the data volume.
const ytCookieEndpoint='/api/youtube/cookies';
let ytCookieBusy=false;
function formatCookieTime(unixSec){
  if(!unixSec)return '';
  const d=new Date(unixSec*1000);
  const pad=n=>String(n).padStart(2,'0');
  return d.getFullYear()+'-'+pad(d.getMonth()+1)+'-'+pad(d.getDate())+' '+pad(d.getHours())+':'+pad(d.getMinutes());
}
function drawYouTubeCookies(state){
  const info=$('ytCookieInfo'), file=$('ytCookieFile'), upload=$('ytCookieUploadBtn'), clear=$('ytCookieClear');
  if(!info)return;
  if(state?.configured&&state.source==='env'){
    info.textContent='已由服务端环境变量挂载（'+state.count+' 条，只读）';
    upload.hidden=true;clear.hidden=true;file.disabled=true;
    return;
  }
  upload.hidden=false;
  file.disabled=ytCookieBusy;
  if(state?.configured){
    const when=formatCookieTime(state.updatedAt);
    info.textContent='已保存 '+state.count+' 条 YouTube Cookie'+(when?' · 更新于 '+when:'');
    clear.hidden=false;clear.disabled=ytCookieBusy;
  }else{
    info.textContent='未配置。下载公开视频通常无需登录。';
    clear.hidden=true;
  }
}
async function refreshYouTubeCookies(){
  if(!$('ytCookieInfo'))return;
  try{
    drawYouTubeCookies(await api(ytCookieEndpoint));
  }catch(e){
    $('ytCookieInfo').textContent='无法读取状态';
    status($('ytCookieStatus'),e.message);
  }
}
if($('ytCookieFile')){
  $('ytCookieFile').onchange=async()=>{
    const f=$('ytCookieFile').files[0];
    $('ytCookieFile').value='';
    if(!f||ytCookieBusy)return;
    if(f.size>512*1024){status($('ytCookieStatus'),'Cookies 文件过大（上限 512 KB）。');return}
    ytCookieBusy=true;
    $('ytCookieFile').disabled=true;$('ytCookieClear').disabled=true;
    status($('ytCookieStatus'),'正在验证并保存 YouTube Cookies…','busy');
    try{
      const body=new FormData();
      body.set('cookies',f);
      const state=await api(ytCookieEndpoint,'POST',body);
      ytCookieBusy=false;
      drawYouTubeCookies(state);
      status($('ytCookieStatus'),'已保存 '+state.count+' 条 YouTube Cookie（其余域名已自动剔除）。','ok');
      notify('YouTube Cookies 已保存');
    }catch(e){
      ytCookieBusy=false;
      status($('ytCookieStatus'),e.message);
      refreshYouTubeCookies();
    }
  };
  $('ytCookieClear').onclick=async()=>{
    if(ytCookieBusy||!confirm('清除已保存的 YouTube Cookies？'))return;
    ytCookieBusy=true;
    $('ytCookieFile').disabled=true;$('ytCookieClear').disabled=true;
    try{
      const state=await api(ytCookieEndpoint,'DELETE',{});
      ytCookieBusy=false;
      drawYouTubeCookies(state);
      status($('ytCookieStatus'),'已清除 YouTube Cookies。','ok');
      notify('已清除 YouTube Cookies');
    }catch(e){
      ytCookieBusy=false;
      status($('ytCookieStatus'),e.message);
      refreshYouTubeCookies();
    }
  };
}
refresh();
refreshYouTubeCookies();
})();
