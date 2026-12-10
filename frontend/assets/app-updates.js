(() => {
  'use strict';
  const $=id=>document.getElementById(id), base=location.pathname.startsWith('/app/quarkdrive')?'/app/quarkdrive':'';
  let info=null, support=null, status={stage:'idle'}, checking=false, starting=false, pending=false, error='', timer=null, target='', originalVersion='';
  const active=()=>['queued','downloading','verifying','installing','restarting'].includes(status.stage);
  const labels={queued:'准备升级',downloading:'正在下载安装包',verifying:'正在校验安装包',installing:'正在安装，应用将短暂离线',restarting:'正在等待新版本启动',success:'升级完成',error:'升级未完成'};
  async function request(path,method='GET',body){const res=await fetch(base+'/api/v1/'+path,{method,credentials:'same-origin',headers:{'Content-Type':'application/json','X-QuarkDrive-Request':'1','X-QuarkDrive-Page':$('quarkdrive-page').content},body:body===undefined?undefined:JSON.stringify(body),signal:AbortSignal.timeout(30000)});const out=await res.json();if(!res.ok){const e=Error(out.error||'更新服务请求失败');e.definite=res.status>=400&&res.status<500;throw e;}return out}
  function render(){
    const completed=status.stage==='success'&&status.target===info?.latest;
    const busy=!!(completed||checking||starting||pending||active()||status.uncertain);
    $('update-check').disabled=busy;$('update-check').textContent=checking?'正在检查…':'检查更新';
    $('update-install').classList.toggle('hidden',!info?.available||completed);$('update-install').disabled=busy||!info?.asset||!support?.supported;
    $('update-release').classList.toggle('hidden',!info?.url);if(info?.url)$('update-release').href=info.url;
    $('update-version').textContent=info?.latest?`最新发布 v${info.latest}${info.preview?' · 测试版':''}`:'';
    $('update-notes').textContent=info?.notes||'';$('update-notes-wrap').classList.toggle('hidden',!info?.notes);
    let text=error|| (checking?'正在检查 GitHub 发布版本…':info?(info.available?'发现新版本，可查看更新说明后升级':info.reason|| (info.latest?'当前版本已是最新，或高于公开发布版本':'仓库尚无可用发布版本')):'手动检查 GitHub 发布版本，包含标注的测试版。');
    if(active())text=error||labels[status.stage];if(pending&&!active())text='请求结果尚未确认，正在查询升级状态，请勿重复提交。';if(status.stage==='error')text=status.message||labels.error;
    if(status.uncertain)text+=' 请在飞牛应用中心确认结果，勿重复升级。';
    if(status.stage==='success'&&status.target===target){text='升级完成，新版本已启动。请重新加载页面。';$('app-version').textContent='版本 v'+target;}
    $('update-message').textContent=text;
    $('update-support').textContent=info?.available?(info.reason||(!support?.supported?(support?.reason||'正在检查升级服务…'):'')):'';
    $('update-progress').classList.toggle('hidden',!active());$('update-progress').value=status.progress||0;
    $('update-reload').classList.toggle('hidden',!(status.stage==='success'&&status.target===target));
  }
  async function poll(){clearTimeout(timer);try{support=await request('app/update-status');if(support.supported)status=support.status||{stage:'idle'};else if(active())pending=true;if(active()){target=status.target||target;pending=!support.supported}else if(status.stage==='success'&&status.target===target){pending=false}else if(status.stage==='error'){pending=false}
      if(pending){const health=await request('health');if(health.version===target){status={stage:'success',target,progress:100};pending=false}}
      if(support.supported&&(active()||pending))error='';
    }catch(e){if(active()||pending)error='应用暂时离线，正在等待升级服务恢复…';else error='无法读取升级状态，请重试'}render();if(active()||pending)timer=setTimeout(poll,3000)}
  async function check(){if(checking||starting||pending||active())return;checking=true;error='';render();try{const [result,health]=await Promise.all([request('app/check-update','POST'),request('health')]);info=result;originalVersion=health.version;$('app-version').textContent=health.version==='development'?'版本 开发预览':'版本 v'+health.version;await poll()}catch(e){error='检查失败：'+e.message}finally{checking=false;render()}}
  $('update-check').addEventListener('click',check);
  $('update-install').addEventListener('click',()=>{if(!info?.available||!support?.supported||!info.asset||active()||pending)return;$('update-confirm-text').textContent=`将从 v${originalVersion||info.current} 升级到 v${info.latest}${info.preview?'（测试版）':''}。升级期间应用会短暂停止，账号、任务和下载数据将保留。如新版本需要许可或额外授权，请在应用中心完成。`;$('update-confirm').showModal()});
  $('update-cancel').addEventListener('click',()=>$('update-confirm').close());
  $('update-accept').addEventListener('click',async()=>{$('update-confirm').close();if(starting||pending||active())return;starting=true;pending=true;target=info.latest;error='';render();try{status=await request('app/update','POST',{version:target});pending=false}catch(e){if(e.definite)pending=false;error='升级请求未完成：'+e.message;/* A lost response can mean the mutation was accepted. Keep polling. */}finally{starting=false;await poll()}});
  $('update-reload').addEventListener('click',()=>location.reload());
  document.querySelector('[data-section="about-section"]').addEventListener('click',()=>{if(!info&&!checking)check();else poll()});
  document.addEventListener('visibilitychange',()=>{if(!document.hidden&&(active()||pending))poll()});
  // Restore an active upgrade after reopening the window; no release request here.
  poll();render();
})();
