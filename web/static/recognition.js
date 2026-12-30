'use strict';
(()=>{
  const endpoint='/api/recognition/settings',form=$('recognitionForm');
  const model=$('speechModel'),lang=$('speechLanguage'),save=$('saveRecognition');
  const reset=$('resetRecognition'),advanced=$('recognitionAdvanced'),fields=$('recognitionFields');
  const result=$('recognitionResult'),problem=$('recognitionProblem');
  let data,saving=false;
  const labels={
    threshold:['检测阈值','数值越低，越容易保留轻声，也更容易拾取杂音。'],
    beam:['候选数','较高的值可能提高准确度，也会增加处理时间。'],
    chunkSeconds:['分段长度（秒）','长视频分段处理，较短的分段可节省内存。'],
    fps:['画面采样率（帧／秒）','较高的值有助于捕捉一闪而过的字幕。'],
    minSamples:['确认区域所需的画面数','需要在同一位置看到内容变化，避免把台标当成字幕。'],
    regions:['字幕区域上限','可以同时追踪多处字幕，例如访谈画面顶部和底部。'],
    fallbackTop:['备用区域上边界（%）','未能定位字幕时使用，按画面高度从上往下计。'],
    fallbackBottom:['备用区域下边界（%）','与上边界至少相隔画面高度的 5%。'],
    confidence:['画面文字置信度','画面文字参与校对所需的最低分数。'],
    similarity:['文字相似度','听到和看到的内容越接近，越适合用画面校对。'],
    tolerance:['时间容差（秒）','语音和字幕的起始时间可以相差多少。'],
    gapSeconds:['空白时长（秒）','达到这个时长时可复查语音，识别结束后会提示最长空白。']
  };
  function info(message,error=false){
    result.textContent=message;
    result.classList.toggle('error',error);
  }
  function resources(l){
    const size=formatMiB(l.maxMiB);
    const service=(device,threads,count,limit)=>device==='remote'?
      '外部服务 · 每次处理最多 '+limit+' 次请求':device.toUpperCase()+' · 并行 '+count+' · 每路 '+threads+' 线程';
    const lines=[
      ['语音识别',service(l.device,l.speechThreads,l.speechConcurrency,l.speechRequests)],
      ['画面识别',service(l.ocrDevice,l.ocrThreads,l.ocrConcurrency,l.ocrRequests)],
      ['视频解码','每个任务 '+l.threads+' 线程'],
      ['任务队列','上传 '+l.uploads+' · 并行 '+l.workers+' · 等待 '+l.queue],
      ['临时错误',l.retries?'最多重试 '+l.retries+' 次 · 首次等待 '+l.retrySeconds+' 秒':'不自动重试'],
      ['单个视频上限',size+' · '+l.maxMinutes+' 分钟'],
      ['传输时限',l.transferMinutes+' 分钟'],
      ['单次处理时限',l.timeoutMinutes+' 分钟']
    ];
    $('resourceList').replaceChildren(...lines.map(([k,v])=>{
      const line=make('div','setting');
      line.append(make('span','',k),make('strong','',v));
      return line;
    }));
  }
  function capabilities(){
    const speech=data.limits.device==='remote',ocr=data.limits.ocrDevice==='remote';
    model.disabled=speech;
    for(const id of ['pref-threshold','pref-beam','recoverGaps','screenGaps']){
      const field=$(id);
      field.disabled=field.closest('.setting').hidden=id==='screenGaps'?ocr:speech;
    }
    $('pref-chunkSeconds').closest('.setting').querySelector('small').textContent=speech?
      '外部语音识别每段最多 600 秒，超出时自动分段。':labels.chunkSeconds[1]+' 范围 30–1800。';
    $('ocrEngine').textContent=ocr?'外部视觉模型':'RapidOCR · '+data.limits.ocrDevice.toUpperCase();
  }
  function read(){
    const m=data.available[Number(model.value)]||data.available[0]||{id:data.current.model,provider:data.current.provider};
    const prefs={...data.current,model:m.id,provider:m.provider,screenGaps:$('screenGaps').checked,recoverGaps:$('recoverGaps').checked,reuseRegions:$('reuseRegions').checked,language:lang.value,sensitivity:$('sensitivity').value};
    for(const {field} of data.ranges)prefs[field]=$('pref-'+field).valueAsNumber;
    return prefs;
  }
  function changed(){
    if(!data)return;
    const prefs=read();
    $('pref-fallbackBottom').setCustomValidity(prefs.fallbackBottom-prefs.fallbackTop<5?'备用区域高度至少为 5%。':'');
    $('speechEngine').textContent=prefs.provider==='external'?'由服务器配置':prefs.provider+' · '+data.limits.device.toUpperCase();
    const warning=inferenceNotice(data.limits,'combined');
    $('recognitionNote').classList.toggle('external',!!warning);
    $('recognitionNote').textContent=(prefs.language==='ja'?
      '自动模式会结合语音和画面。导入时也可只识别其中一种。':
      '自动模式只识别语音。需要日语画面字幕时可单独选择。')+warning;
    save.disabled=saving||(!data.reset&&Object.keys(prefs).every(k=>prefs[k]===data.current[k]));
    info(save.disabled?'':'有未保存的更改');
  }
  function apply(prefs){
    const selected=data.available.findIndex(m=>m.id===prefs.model&&m.provider===prefs.provider);
    model.value=String(selected>=0?selected:0);
    lang.value=prefs.language;
    $('reuseRegions').checked=prefs.reuseRegions;
    $('recoverGaps').checked=prefs.recoverGaps;
    $('screenGaps').checked=prefs.screenGaps;
    $('sensitivity').value=prefs.sensitivity;
    for(const {field} of data.ranges)$('pref-'+field).value=prefs[field];
    changed();
  }
  function show(settings){
    data=settings;
    model.replaceChildren(...data.available.map((m,i)=>new Option(m.label,String(i))));
    const names=new Intl.DisplayNames(['zh-CN'],{type:'language'});
    lang.replaceChildren(...data.languages.map(v=>new Option(v==='auto'?'自动检测':names.of(v),v)));
    fields.replaceChildren();
    for(const {field,min,max,step} of data.ranges){
      const row=make('div','setting'),label=make('label','',labels[field][0]),input=make('input');
      label.htmlFor=input.id='pref-'+field;
      label.append(make('small','',labels[field][1]+' 范围 '+min+'–'+max+'。'));
      Object.assign(input,{type:'number',min,max,step,required:true});
      input.addEventListener('invalid',()=>{advanced.open=true});
      row.append(label,input);fields.append(row);
    }
    resources(data.limits);
    capabilities();
    apply(data.current);
    form.hidden=false;reset.disabled=false;
    problem.hidden=!data.reset;
    if(data.reset)problem.textContent='原先使用的模型已不可用，当前暂用默认模型。保存后将替换原配置。';
  }
  reset.onclick=()=>apply(data.default);
  form.addEventListener('input',changed);
  form.addEventListener('change',changed);
  form.onsubmit=async e=>{
    e.preventDefault();
    if(!data||saving||save.disabled)return;
    const current=read();
    saving=true;
    for(const el of [reset,...form.elements])el.disabled=true;
    info('正在保存…');
    try{
      data=await api(endpoint,'POST',{revision:data.revision,current});
      apply(data.current);
      problem.hidden=true;
      info('已保存，下次识别时生效。');
    }catch(err){
      if(err.status===409){
        try{
          show(await api(endpoint));
          info(err.message,true);
        }catch(reloadErr){info(reloadErr.message,true)}
      }else info(err.message,true);
    }
    finally{
      for(const el of [reset,...form.elements])el.disabled=false;
      capabilities();
      saving=false;
      const latest=read();
      save.disabled=Object.keys(latest).every(k=>latest[k]===data.current[k])&&!data.reset;
    }
  };
  api(endpoint).then(show).catch(err=>{
    problem.hidden=false;
    problem.textContent='无法读取识别设置。'+err.message;
  });
})();
