(() => {
  'use strict';
  const $ = id => document.getElementById(id);
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;'}[c]));
  const base = location.pathname.startsWith('/app/quarkdrive') ? '/app/quarkdrive' : '';
  const ico = name => `<svg aria-hidden="true"><use href="#i-${name}"></use></svg>`;
  const state = {
    page: 'drive', drive: {parent:'0', stack:[{id:'0',name:'全部文件'}], files:[], selected:new Map(), total:0, search:'',sort:'name',direction:1},
    share: {parent:'0', stack:[{id:'0',name:'分享文件'}], files:[], selected:new Map(), total:0, preview:null,sort:'name',direction:1},
    tasks:[], ingesting:[], taskSelected:new Set(), taskBatchBusy:false, filter:'all', qr:null, poll:null, settings:null, locations:[], account:null,
    detailId:null, downloadKind:null, busy:false, settingsDirty:false, settingsSaving:false, settingsReady:false, settingsLoading:false, loginRequest:0, modal:null, modalTrigger:null, settingSection:'account-section', taskFresh:false, tasksRefreshing:false
  };
  const bytes = value => { const n = Number(value) || 0; if(n>=1073741824)return (n/1073741824).toFixed(2)+' GB'; if(n>=1048576)return (n/1048576).toFixed(1)+' MB'; if(n>=1024)return (n/1024).toFixed(1)+' KB'; return n+' B'; };
  const speed = n => bytes(Math.max(0,Number(n)||0))+'/s';
  const statuses = {QUEUED:'等待中',RESOLVING:'获取地址',DOWNLOADING:'下载中',UPLOADING:'上传中',RECEIVING:'传送到 NAS',RECEIVE_QUEUED:'等待传送',VERIFYING:'正在校验',COMPLETED:'已完成',PAUSED:'已暂停',FAILED:'下载失败',BLOCKED:'等待恢复',RETRY_WAIT:'稍后重试'};
  const active = t => !['COMPLETED','FAILED','PAUSED','CANCELLED'].includes(t.status);
  const progress = t => Number(t.size)>0 ? Math.max(0, Math.min(100,100*Number(t.downloaded||0)/Number(t.size))) : t.status==='COMPLETED' ? 100 : 0;
  const fileKind = f => {if(f.folder)return 'folder';const ext=(f.name.split('.').at(-1)||'').toLowerCase();if(['jpg','png','jpeg','webp','gif','svg'].includes(ext))return 'image';if(['mp4','mkv','avi','mov','ts'].includes(ext))return 'video';if(['zip','rar','7z','tar','gz'].includes(ext))return 'archive';if(ext==='pdf')return 'pdf';if(['xls','xlsx','csv'].includes(ext))return 'sheet';return 'doc'};
  const time = iso => {if(!iso)return '—';const d=new Date(iso);return Number.isNaN(d.getTime())?'—':d.toLocaleString('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit'})};
  async function api(route, method='GET', body){
    const response = await fetch(base+'/api/v1/'+route,{method,headers:{'Content-Type':'application/json','X-QuarkDrive-Request':'1','X-QuarkDrive-Page':$('quarkdrive-page').content},credentials:'same-origin',body:body===undefined?undefined:JSON.stringify(body)});
    let out;try {out=await response.json()}catch{throw Error('服务响应异常（HTTP '+response.status+'）')}
    if(!response.ok)throw Error(out.error || `请求失败（HTTP ${response.status}）`);
    return out;
  }
  function toast(message){const el=$('toast');el.textContent=String(message);el.classList.add('show');clearTimeout(el._timer);el._timer=setTimeout(()=>el.classList.remove('show'),3600)}
  async function run(callback){try{await callback()}catch(e){toast(e.message||String(e))}}
  const focusable = modal => [...modal.querySelectorAll('button,input,select,summary,a[href],[tabindex]')].filter(el=>!el.disabled&&el.tabIndex>=0&&el.getClientRects().length);
  function showModal(id){
    if(state.modal===id)return;
    state.modalTrigger=document.activeElement;state.modal=id;
    $(id).classList.remove('hidden');document.querySelector('.layout').inert=true;
    document.body.classList.add('modal-open');focusable($(id))[0]?.focus();
  }
  function hideModal(id){
    if(id==='drive-delete-modal'&&driveDeleteBusy)return;
    $(id).classList.add('hidden');if(state.modal!==id)return;
    state.modal=null;document.querySelector('.layout').inert=false;document.body.classList.remove('modal-open');
    if(state.modalTrigger?.isConnected&&state.modalTrigger.getClientRects().length)state.modalTrigger.focus();
    state.modalTrigger=null;
  }
  let confirmationAction=null;
  function askConfirmation(message,action){confirmationAction=action;$('confirmation-message').textContent=message;showModal('confirmation-modal')}
  $('confirmation-cancel').addEventListener('click',()=>{confirmationAction=null;hideModal('confirmation-modal')});
  $('confirmation-accept').addEventListener('click',()=>{const action=confirmationAction;confirmationAction=null;hideModal('confirmation-modal');if(action)run(action)});
  function page(name,confirmed=false){
    if(state.page==='settings'&&name!=='settings'&&state.settingsDirty&&!confirmed){askConfirmation('下载设置尚未保存，仍要离开？返回设置页可继续编辑。',()=>page(name,true));return;}
    state.page=name;
    for(const key of ['drive','share','tasks','settings'])$('page-'+key).classList.toggle('hidden',key!==name);
    document.querySelectorAll('.nav').forEach(el=>{const on=el.dataset.page===name;el.classList.toggle('active',on);el.setAttribute('aria-current',on?'page':'false')});
    if(name==='tasks'){state.nextTaskPoll=0;run(refreshTasks);}
    if(name==='settings'&&!state.settingsReady)run(loadSettings);
    if(name==='drive'&&state.account&&!state.drive.files.length)run(()=>loadFiles('drive'));
  }
  document.querySelectorAll('.nav').forEach(el=>el.addEventListener('click',()=>page(el.dataset.page)));
  function fileRow(f,kind){const type=fileKind(f),s=state[kind],checked=s.selected.has(f.id);
    // Single-click opens folders; checkboxes stay independent of navigation.
    const folderAttrs = f.folder ? ` data-folder-kind="${kind}" data-folder-id="${esc(f.id)}" tabindex="0" title="单击打开文件夹（或按回车）"` : '';
    return `<tr class="${checked?'row-selected':''}"${folderAttrs}><td class="cbox"><input aria-label="选择 ${esc(f.name)}" type="checkbox" data-select="${kind}" data-id="${esc(f.id)}" ${checked?'checked':''}></td><td><div class="file-label"><span class="file-icon ${type}">${ico(f.folder?'folder':'file')}</span><span class="filename" title="${esc(f.name)}">${esc(f.name)}</span></div></td>${kind==='drive'?`<td class="file-type">${esc(time(f.modified_at))}</td>`:''}<td>${f.folder?'—':bytes(f.size)}</td><td class="file-type">${f.folder?'文件夹':type==='pdf'?'PDF':type==='video'?'视频':type==='image'?'图片':type==='archive'?'压缩包':type==='sheet'?'表格':'文件'}</td></tr>`;
  }
  // Rebuilding rows must not discard keyboard focus during selection or polling.
  function replaceContent(el,html){
    if(el._renderHTML===html||el.innerHTML===html)return;
    el._renderHTML=html;
    const focused=document.activeElement;
    const attrs=el.contains(focused)?['id','data-id','data-select','data-task-select','data-detail','data-task-action','data-go'].map(key=>[key,focused.getAttribute(key)]).filter(([,value])=>value!==null):[];
    el.innerHTML=html;
    if(attrs.length){
      const replacement=[...el.querySelectorAll('button,input,summary,[tabindex]')].find(item=>attrs.every(([key,value])=>item.getAttribute(key)===value));
      if(replacement&&!replacement.disabled)replacement.focus({preventScroll:true});
      else if(state.modal&&$(state.modal).contains(el))focusable($(state.modal))[0]?.focus();
    }
  }
  function emptyMarkup(title,description,buttons=''){
    return `<strong>${esc(title)}</strong><p>${esc(description)}</p>${buttons?`<div class="empty-actions">${buttons}</div>`:''}`;
  }
  function replaceRows(el, rows){
    const existing=new Map([...el.children].map(row=>[row.dataset.rowKey,row]));
    let cursor=el.firstElementChild;
    for(const [key,html] of rows){
      let row=existing.get(key);existing.delete(key);
      if(!row||row._rowHTML!==html){
        const template=document.createElement('template');template.innerHTML='<table><tbody>'+html+'</tbody></table>';
        const fresh=template.content.querySelector('tr');
        if(row){row.className=fresh.className;replaceContent(row,fresh.innerHTML)}else row=fresh;
        row.dataset.rowKey=key;row._rowHTML=html;
      }
      if(row!==cursor)el.insertBefore(row,cursor);cursor=row.nextElementSibling;
    }
    for(const row of existing.values())row.remove();
  }
  function renderFileRows(kind, files){
    const el=$(kind+'-files'),wrap=el.closest('.tablewrap'),height=52;
    // Keep a bounded DOM even for very large folders, with overscan for scrolling.
    const virtual=files.length>200;
    let start=virtual?Math.max(0,Math.floor(Math.max(0,wrap.scrollTop-40)/height)-8):0;
    start=Math.min(start,Math.max(0,files.length-1));
    const end=virtual?Math.min(files.length,start+Math.ceil((wrap.clientHeight||600)/height)+20):files.length;
    const spacer=(key)=>[key,`<tr class="virtual-spacer" aria-hidden="true"><td colspan="${kind==='drive'?5:4}"></td></tr>`];
    const rows=[];if(start)rows.push(spacer('before'));
    for(let i=start;i<end;i++)rows.push(['file:'+files[i].id,fileRow(files[i],kind)]);
    if(end<files.length)rows.push(spacer('after'));
    replaceRows(el,rows);
    for(const [key,size] of [['before',start*height],['after',(files.length-end)*height]]){
      const row=[...el.children].find(r=>r.dataset.rowKey===key);if(row)row.firstElementChild.style.height=size+'px';
    }
    el.closest('table').setAttribute('aria-rowcount',String(files.length+1));
    [...el.children].filter(r=>!r.classList.contains('virtual-spacer')).forEach((row,i)=>row.setAttribute('aria-rowindex',String(start+i+2)));
  }
  function sortedFiles(s){
    const key=s.sort+':'+s.direction;
    if(s.sortedSource===s.files&&s.sortedKey===key)return s.sorted;
    s.sortedSource=s.files;s.sortedKey=key;
    return s.sorted=[...s.files].sort((a,b)=>{
      if(!!a.folder!==!!b.folder)return a.folder?-1:1;
      let result=s.sort==='name'?String(a.name).localeCompare(String(b.name),'zh-CN',{numeric:true}):Number(a[s.sort]||0)-Number(b[s.sort]||0);
      if(!result)result=String(a.name).localeCompare(String(b.name),'zh-CN',{numeric:true});
      return result*s.direction;
    });
  }
  function renderFiles(kind){
    const s=state[kind],count=s.files.length,unavailable=!!s.error||(kind==='drive'&&!state.account)||(kind==='share'&&!s.preview);
    const hasFiles=count>0&&!unavailable;
    renderFileRows(kind,hasFiles?sortedFiles(s):[]);
    const wrap=$(kind+'-files').closest('.tablewrap'),empty=$(kind+'-empty');
    wrap.classList.toggle('is-empty',!hasFiles);wrap.setAttribute('aria-busy',s.loading?'true':'false');
    if(s.loading)empty.innerHTML=emptyMarkup('正在加载文件…',s.loadedCount?`已读取 ${s.loadedCount} 项${s.loadingTotal?' / 共 '+s.loadingTotal+' 项':''}`:'正在读取完整目录，请稍候');
    else if(kind==='drive'&&!state.account)empty.innerHTML=emptyMarkup('登录夸克，开始下载到 NAS','扫码连接账号后，即可浏览和选择网盘文件。','<button class="btn primary" data-login>扫码登录夸克</button>');
    else if(s.error)empty.innerHTML=emptyMarkup('文件加载失败',s.error,`<button class="btn secondary" data-reload="${kind}">重新加载</button>`);
    else if(kind==='share'&&!s.preview)empty.innerHTML=emptyMarkup('等待解析分享链接','在上方粘贴夸克分享链接，解析后选择要下载的文件。');
    else if(s.search&&!count)empty.innerHTML=emptyMarkup('没有找到相关文件','试试其他关键词，或清除搜索查看全部文件。','<button class="btn secondary" data-clear-search>清除搜索</button>');
    else if(!count)empty.innerHTML=emptyMarkup('当前目录没有文件','返回上一级查看其他目录。');
    $(kind+'-load-status').textContent=s.loading?`正在读取目录 · 已显示 ${count} 项${s.loadingTotal?' / 共 '+s.loadingTotal+' 项':''}`:'';
    $(kind+'-selected').textContent=s.selected.size?`已选择 ${s.selected.size} 项`:'选择文件后可下载';
    $(kind+'-all').disabled=!hasFiles||!!s.loading;
    $(kind+'-all').checked=hasFiles&&s.files.every(f=>s.selected.has(f.id));
    $(kind+'-all').indeterminate=hasFiles&&s.files.some(f=>s.selected.has(f.id))&&!$(kind+'-all').checked;
    $(kind+'-download').disabled=unavailable||!s.selected.size;
    $(kind+'-selection').classList.toggle('hidden',!s.selected.size);
    document.querySelectorAll('#page-'+kind+' [data-sort]').forEach(button=>{
      const on=button.dataset.sort===s.sort;
      button.closest('th').setAttribute('aria-sort',on?(s.direction===1?'ascending':'descending'):'none');
      button.querySelector('.sort-indicator').textContent=on?(s.direction===1?' ↑':' ↓'):'';
      button.disabled=!hasFiles;
    });
    $(kind+'-crumbs').innerHTML=s.stack.map((item,index)=>`<button data-crumb="${kind}" data-pos="${index}">${esc(item.name)}</button>`).join('');
    if(kind==='drive'){
      $('drive-upload').disabled=!state.account||!!s.loading||!!s.search||uploadBusy;
      $('drive-upload').title=s.search?'请先进入目标目录再上传':'上传到当前目录';
      $('drive-delete').disabled=unavailable||!s.selected.size||driveDeleteBusy;
      $('drive-back').disabled=s.stack.length<=1;
      $('drive-search').disabled=!state.account;$('drive-search-toggle').disabled=!state.account;
      $('drive-reload').disabled=!state.account||!!s.loading;
    }else{
      $('share-reload').disabled=!s.preview||!!s.loading;
      $('share-crumbs').classList.toggle('hidden',!s.preview);
      $('share-browser-toolbar').classList.toggle('hidden',!s.preview);
      $('share-selection-info').textContent=`${count} 项文件或文件夹`;
    }
  }
  async function loadFiles(kind, firstPage){
    const s=state[kind];if((kind==='share'&&!s.preview)||(kind==='drive'&&!state.account)){renderFiles(kind);return}
    const request=(s.request||0)+1;s.request=request;s.loading=true;s.error='';s.loadedCount=0;s.loadingTotal=0;s.files=[];$(kind+'-files').closest('.tablewrap').scrollTop=0;renderFiles(kind);
    const parent=s.parent,search=s.search,previewId=s.preview?.id;
    const route=page=>kind==='drive'?(search?`files/search?q=${encodeURIComponent(search)}&page=${page}`:`files?parent=${encodeURIComponent(parent)}&page=${page}`):`shares/previews/${encodeURIComponent(previewId)}/files?parent=${encodeURIComponent(parent)}&page=${page}`;
    try{
      const files=await window.QuarkFilePages.collectPages(page=>api(route(page)),{
        firstPage,isCurrent:()=>s.request===request,
        onProgress:(count,total,files)=>{if(s.request!==request)return;s.loadedCount=count;s.loadingTotal=total;s.files=files;renderFiles(kind)}
      });
      if(s.request!==request||files===null)return;
      s.files=files;s.total=files.length;
      const ids=new Set(files.map(file=>file.id));for(const id of s.selected.keys())if(!ids.has(id))s.selected.delete(id);
    }catch(e){if(s.request===request)s.error=e.message||String(e)}
    finally{if(s.request===request){s.loading=false;renderFiles(kind)}}
  }
  async function descend(kind,id){const s=state[kind],file=s.files.find(f=>f.id===id);if(!file||!file.folder)return;s.stack.push({id,name:file.name});s.parent=id;s.selected.clear();s.search='';if(kind==='drive')resetSearchControl();await loadFiles(kind)}
  async function crumb(kind,pos){const s=state[kind];s.stack=s.stack.slice(0,pos+1);s.parent=s.stack.at(-1).id;s.selected.clear();s.search='';if(kind==='drive')resetSearchControl();await loadFiles(kind)}
  async function searchDrive(){const s=state.drive;s.search=$('drive-search').value.trim();s.parent='0';s.selected.clear();s.stack=[{id:'0',name:s.search?'搜索结果':'全部文件'}];if(!s.search)expandSearch(false,true);await loadFiles('drive')}
  for(const kind of ['drive','share']){
    const wrap=$(kind+'-files').closest('.tablewrap');let frame=0;
    wrap.addEventListener('scroll',()=>{if(frame)return;frame=requestAnimationFrame(()=>{frame=0;renderFileRows(kind,state[kind].error?[]:sortedFiles(state[kind]))})},{passive:true});
  }
  function expandSearch(open,focus=false){
    $('drive-search-field').classList.toggle('hidden',!open);
    $('drive-search-toggle').setAttribute('aria-expanded',String(open));
    if(focus)(open?$('drive-search'):$('drive-search-toggle')).focus();
  }
  function resetSearchControl(){
    $('drive-search').value='';$('drive-search-clear').classList.add('hidden');expandSearch(false);
  }
  $('drive-search-toggle').addEventListener('click',()=>{
    const open=$('drive-search-toggle').getAttribute('aria-expanded')==='true';
    expandSearch(!open||!!$('drive-search').value,true);
  });
  $('drive-search').addEventListener('keydown',e=>{
    if(e.key==='Enter')run(searchDrive);
    if(e.key==='Escape'){
      e.preventDefault();$('drive-search').value=state.drive.search;
      $('drive-search-clear').classList.toggle('hidden',!state.drive.search);
      if(!state.drive.search)expandSearch(false,true);else $('drive-search-toggle').focus();
    }
  });
  $('drive-search').addEventListener('input',e=>$('drive-search-clear').classList.toggle('hidden',!e.target.value));
  $('drive-search-control').addEventListener('focusout',e=>{
    if(!e.currentTarget.contains(e.relatedTarget)&&!$('drive-search').value&&!state.drive.search)expandSearch(false);
  });
  $('drive-search-clear').addEventListener('click',()=>{resetSearchControl();$('drive-search-toggle').focus();run(searchDrive)});
  $('drive-back').addEventListener('click',()=>run(()=>crumb('drive',Math.max(0,state.drive.stack.length-2))));
  let uploadBusy=false,driveDeleteBusy=false,uploadTarget=null,deleteSnapshot=[],uploadFiles=[];
  function renderUploadFiles(){
    $('upload-summary').textContent=uploadFiles.length?`已选择 ${uploadFiles.length} 个文件 · ${bytes(uploadFiles.reduce((n,f)=>n+f.size,0))}`:'尚未选择文件';
    $('upload-results').innerHTML=uploadFiles.map((f,i)=>`<li><span class="file-icon ${fileKind({name:f.name})}">${ico('file')}</span><div><strong>${esc(f.name)}</strong><small>${bytes(f.size)}</small></div><button class="icon-btn" data-remove-upload="${i}" aria-label="移除 ${esc(f.name)}">${ico('x')}</button></li>`).join('');
    $('upload-add').classList.toggle('hidden',!uploadFiles.length);$('upload-confirm').disabled=!uploadFiles.length;
  }
  function addUploadFiles(files){
    const known=new Set(uploadFiles.map(f=>[f.name,f.size,f.lastModified].join('/')));let oversized=false;
    for(const file of files){if(file.size>5*1024**3){oversized=true;continue}const key=[file.name,file.size,file.lastModified].join('/');if(!known.has(key)){uploadFiles.push(file);known.add(key)}}
    if(oversized)toast('已跳过超过 5 GiB 的文件');renderUploadFiles();
  }
  $('drive-upload').addEventListener('click',()=>{
    if(!state.account||state.drive.search||uploadBusy)return;
    uploadTarget={id:state.drive.parent,name:state.drive.stack.map(x=>x.name).join(' / ')};
    $('upload-destination').textContent='上传到 '+uploadTarget.name;
    uploadFiles=[];$('upload-files').value='';renderUploadFiles();showModal('upload-modal');
  });
  for(const id of ['upload-cancel','upload-close'])$(id).addEventListener('click',()=>hideModal('upload-modal'));
  for(const id of ['upload-pick','upload-add'])$(id).addEventListener('click',()=>$('upload-files').click());
  $('upload-files').addEventListener('change',()=>{addUploadFiles([...$('upload-files').files]);$('upload-files').value=''});
  $('upload-results').addEventListener('click',e=>{const button=e.target.closest('[data-remove-upload]');if(button){uploadFiles.splice(Number(button.dataset.removeUpload),1);renderUploadFiles()}});
  for(const name of ['dragenter','dragover'])$('upload-pick').addEventListener(name,e=>{e.preventDefault();$('upload-pick').classList.add('drag-over')});
  for(const name of ['dragleave','drop'])$('upload-pick').addEventListener(name,e=>{e.preventDefault();$('upload-pick').classList.remove('drag-over');if(name==='drop')addUploadFiles([...e.dataTransfer.files])});
  function uploadOne(file,target,onProgress){
    return new Promise((resolve,reject)=>{
      const xhr=new XMLHttpRequest();
      xhr.open('POST',base+'/api/v1/files/upload?parent='+encodeURIComponent(target.id)+'&destination='+encodeURIComponent(target.name)+'&name='+encodeURIComponent(file.name));
      xhr.setRequestHeader('X-QuarkDrive-Request','1');xhr.setRequestHeader('X-QuarkDrive-Page',$('quarkdrive-page').content);xhr.setRequestHeader('Content-Type','application/octet-stream');
      xhr.upload.onprogress=e=>onProgress(e.loaded);
      xhr.onerror=()=>reject(Error('文件未确认送达 NAS，请重新选择文件；可先查看任务列表确认'));
      xhr.onabort=()=>reject(Error('文件接收已中断，请重新选择文件'));
      xhr.onload=()=>{
        let out;try{out=JSON.parse(xhr.responseText)}catch{reject(Error('接收响应异常，请检查任务列表后再试'));return}
        if(xhr.status!==202||!out.task?.id)reject(Error(out.error||'创建上传任务失败'));else resolve(out);
      };
      xhr.send(file);
    });
  }
  $('upload-confirm').addEventListener('click',()=>run(async()=>{
    if(uploadBusy||!uploadTarget||!uploadFiles.length)return;
    const files=[...uploadFiles],target={...uploadTarget};uploadFiles=[];uploadBusy=true;hideModal('upload-modal');page('tasks');renderFiles('drive');
    const pending=files.map((file,i)=>({id:'receiving-'+crypto.randomUUID(),file,target,name:file.name,size:file.size,downloaded:0,status:'RECEIVE_QUEUED',kind:'upload',client_upload:true,created:new Date().toISOString()}));
    state.ingesting.push(...pending);state.tasks.push(...pending);let succeeded=0;renderTasks();
    try{
      for(let i=0;i<files.length;i++){
        const file=files[i],local=pending[i];local.status='RECEIVING';renderTasks();
        try{
          const result=await uploadOne(file,target,n=>{local.downloaded=n;renderTasks()});
          succeeded++;state.ingesting=state.ingesting.filter(t=>t.id!==local.id);state.tasks=state.tasks.filter(t=>t.id!==local.id);state.tasks.push(result.task);
        }catch(e){local.status='FAILED';local.message=e.message;local.downloaded=0}
        finally{renderTasks()}
      }
      toast(`已创建 ${succeeded} 个后台上传任务${succeeded<files.length?`，${files.length-succeeded} 个文件未能送达 NAS`:''}`);
      await refreshTasks();
    }finally{uploadBusy=false;renderTasks();renderFiles('drive')}
  }));
  window.addEventListener('beforeunload',e=>{if(uploadBusy||state.settingsDirty||state.ingesting.some(t=>t.status==='FAILED')){e.preventDefault();e.returnValue=''}});
  $('drive-delete').addEventListener('click',()=>{
    if(driveDeleteBusy||!state.drive.selected.size)return;
    deleteSnapshot=[...state.drive.selected.values()];
    if(deleteSnapshot.length>100){toast('每次最多删除 100 项，请减少选择');return}
    $('drive-delete-names').replaceChildren(...deleteSnapshot.map(f=>{const li=document.createElement('li');li.textContent=f.name+(f.folder?'（文件夹及其内容）':'');return li}));
    $('drive-delete-error').textContent='';showModal('drive-delete-modal');
  });
  $('drive-delete-cancel').addEventListener('click',()=>hideModal('drive-delete-modal'));
  $('drive-delete-confirm').addEventListener('click',()=>run(async()=>{
    if(driveDeleteBusy||!deleteSnapshot.length)return;
    driveDeleteBusy=true;$('drive-delete-confirm').disabled=true;$('drive-delete-cancel').disabled=true;
    $('drive-delete-error').textContent='正在删除，请稍候…';
    try{
      const out=await api('files/delete','POST',{ids:deleteSnapshot.map(f=>f.id)});
      for(const f of deleteSnapshot)state.drive.selected.delete(f.id);
      driveDeleteBusy=false;hideModal('drive-delete-modal');toast(`已删除 ${out.deleted} 项网盘文件`);await loadFiles('drive');
    }catch(e){$('drive-delete-error').textContent=e.message+'。可刷新网盘确认结果，尚未确认的选择已保留。'}
    finally{driveDeleteBusy=false;$('drive-delete-confirm').disabled=false;$('drive-delete-cancel').disabled=false;renderFiles('drive')}
  }));
  $('drive-reload').addEventListener('click',()=>run(()=>loadFiles('drive')));
  $('share-reload').addEventListener('click',()=>run(()=>loadFiles('share')));
  for(const kind of ['drive','share']){
    $(kind+'-all').addEventListener('change',e=>{const s=state[kind];s.files.forEach(f=>e.target.checked?s.selected.set(f.id,f):s.selected.delete(f.id));renderFiles(kind)});
    $(kind+'-download').addEventListener('click',()=>run(()=>openDownload(kind)));
  }
  function shareError(message){
    $('share-error').textContent=message;$('share-error').classList.toggle('hidden',!message);
    $('share-url').setAttribute('aria-invalid',message?'true':'false');
  }
  $('share-url').addEventListener('input',()=>shareError(''));
  $('share-code').addEventListener('input',()=>shareError(''));
  async function parseShare(){
    const url=$('share-url').value.trim();
    if(!url){shareError('请输入夸克分享链接');$('share-url').focus();return}
    const btn=$('share-parse');if(btn.disabled)return;
    shareError('');btn.disabled=true;btn.textContent='解析中…';
    const s=state.share;s.request=(s.request||0)+1;s.loading=true;s.error='';s.preview=null;s.files=[];s.selected.clear();renderFiles('share');
    try{
      const out=await api('shares/previews','POST',{url,code:$('share-code').value.trim()});
      s.preview=out.preview;s.parent='0';
      s.stack=[{id:'0',name:out.preview?.title||'分享文件'}];await loadFiles('share',out.files);if(!s.error)toast('分享解析成功');
    }catch(e){shareError(e.message||String(e));$('share-url').focus()}
    finally{s.loading=false;renderFiles('share');btn.disabled=false;btn.textContent='解析链接'}
  }
  $('share-parse').addEventListener('click',parseShare);
  for(const id of ['share-url','share-code'])$(id).addEventListener('keydown',e=>{if(e.key==='Enter'){e.preventDefault();parseShare()}});
  async function loadLocations(){const result=await api('storage/locations');state.locations=result.locations||[];return state.locations}
  function closeLocationMenus(){
    document.querySelectorAll('.location-trigger').forEach(trigger=>{trigger.setAttribute('aria-expanded','false');$(trigger.id+'-options').classList.add('hidden')});
  }
  function populateLocation(trigger,current){
    const selected=state.locations.find(l=>l.path===current)||state.locations[0];
    trigger.value=selected?.path||'';
    trigger.innerHTML=`<span>${esc(selected?.path||'暂无用户授权目录')}</span>${ico('chevron')}`;
    trigger.disabled=!state.locations.length;
    const list=$(trigger.id+'-options');
    list.innerHTML=state.locations.map(l=>`<button type="button" role="option" tabindex="-1" aria-selected="${l.path===trigger.value}" data-path="${esc(l.path)}"><strong>${esc(l.name||l.path)}</strong><span>${esc(l.path)}</span></button>`).join('');
    $(trigger.id+'-help').classList.toggle('hidden',!!current&&state.locations.some(l=>l.path===current));
    closeLocationMenus();
    if(trigger.id==='download-target')$('download-confirm').disabled=!trigger.value;
  }
  for(const id of ['download-target','setting-dir']){
    const trigger=$(id),list=$(id+'-options');
    const options=()=>[...list.querySelectorAll('[role="option"]')];
    const open=()=>{closeLocationMenus();if(!state.locations.length)return;trigger.setAttribute('aria-expanded','true');list.classList.remove('hidden');(options().find(o=>o.dataset.path===trigger.value)||options()[0])?.focus()};
    trigger.addEventListener('click',()=>trigger.getAttribute('aria-expanded')==='true'?closeLocationMenus():open());
    trigger.addEventListener('keydown',e=>{if(['ArrowDown','ArrowUp','Home','End'].includes(e.key)){e.preventDefault();open();if(e.key==='Home')options()[0]?.focus();if(e.key==='End')options().at(-1)?.focus()}});
    list.addEventListener('click',e=>{const option=e.target.closest('[role="option"]');if(!option)return;populateLocation(trigger,option.dataset.path);trigger.dispatchEvent(new Event('change'));trigger.focus()});
    list.addEventListener('keydown',e=>{
      const opts=options(),index=opts.indexOf(document.activeElement);
      if(['ArrowDown','ArrowUp','Home','End'].includes(e.key)){e.preventDefault();opts[e.key==='Home'?0:e.key==='End'?opts.length-1:(index+(e.key==='ArrowDown'?1:-1)+opts.length)%opts.length]?.focus()}
      if(e.key==='Escape'){e.preventDefault();e.stopPropagation();closeLocationMenus();trigger.focus()}
      if(e.key==='Tab'){closeLocationMenus();trigger.focus()}
    });
  }
  document.addEventListener('click',e=>{if(!e.target.closest('.location-picker'))closeLocationMenus()});
  document.addEventListener('keydown',e=>{if(e.key==='Escape'&&document.querySelector('.location-trigger[aria-expanded="true"]')){e.preventDefault();e.stopImmediatePropagation();closeLocationMenus()}});
  document.querySelectorAll('[data-open-authorization]').forEach(button=>button.addEventListener('click',()=>run(async()=>{
    if(button.disabled)return;button.disabled=true;button.textContent='打开中…';
    try{const {openAuthorization}=await import('./fnos-host.js');await openAuthorization()}
    finally{button.disabled=false;button.textContent='前往授权'}
  })));
  $('download-dir-refresh').addEventListener('click',()=>run(async()=>{const current=$('download-target').value;await loadLocations();populateLocation($('download-target'),current);toast('已刷新授权目录')}));
  async function openDownload(kind){
    const s=state[kind];if(!s.selected.size)throw Error('请先选择文件或文件夹');state.downloadKind=kind;
    const [settings]=await Promise.all([state.settings?Promise.resolve(state.settings):api('settings'),loadLocations()]);state.settings=settings;
    populateLocation($('download-target'),settings.download_dir);
    $('download-count').textContent=`已选择 ${s.selected.size} 项`;
    showModal('download-modal');
  }
  async function createDownload(){
    const kind=state.downloadKind,s=state[kind];if(!s.selected.size)return;
    if(state.busy)return;state.busy=true;$('download-confirm').disabled=true;
    try{
      const target=$('download-target').value;
      if(!target||!state.locations.some(l=>l.path===target))throw Error('没有可用的 NAS 授权目录');
      const settings=state.settings||await api('settings');
      if(settings.download_dir!==target){state.settings=await api('settings','PUT',{...settings,download_dir:target});if(state.settingsReady&&!state.settingsDirty)populateLocation($('setting-dir'),target);}
      const selected=[...s.selected.values()];
      const out=await api('tasks','POST',{source_kind:kind==='drive'?'personal':'share',parent:s.parent,selected,preview_id:s.preview?.id||'',search:s.search||'',subdir:''});
      hideModal('download-modal');s.selected.clear();renderFiles(kind);toast(`创建 ${out.created} 个下载任务`);page('tasks');
    }finally{state.busy=false;$('download-confirm').disabled=!$('download-target').value}
  }
  $('download-confirm').addEventListener('click',()=>run(createDownload));
  $('download-cancel').addEventListener('click',()=>hideModal('download-modal'));
  $('download-modal-close').addEventListener('click',()=>hideModal('download-modal'));
  function taskCounts(){const t=state.tasks;return {all:t.length,active:t.filter(active).length,completed:t.filter(x=>x.status==='COMPLETED').length,failed:t.filter(x=>x.status==='FAILED').length,paused:t.filter(x=>x.status==='PAUSED').length}}
  async function refreshTasks(){
    if(state.tasksRefreshing){state.tasksRefreshPending=true;return}state.tasksRefreshing=true;
    try{const out=await api('tasks');state.tasks=[...(out.tasks||[]),...state.ingesting];state.taskFresh=true;state.taskPollFailures=0;state.taskError='';renderTasks();if(state.detailId&&!$('task-modal').classList.contains('hidden'))renderDetail()}
    catch(e){state.taskFresh=false;state.taskError='连接中断，当前显示上次结果。'+(e.message||'');state.taskPollFailures=Math.min(5,(state.taskPollFailures||0)+1);renderTasks();if(state.detailId&&!$('task-modal').classList.contains('hidden'))renderDetail();throw e}
    finally{state.tasksRefreshing=false;state.nextTaskPoll=Date.now()+(state.taskPollFailures?Math.min(30000,1000*2**state.taskPollFailures):state.tasks.some(active)?1000:5000);if(state.tasksRefreshPending){state.tasksRefreshPending=false;run(refreshTasks)}}
  }
  const canStartTask=t=>!t.client_upload&&['PAUSED','FAILED'].includes(t.status);
  const canPauseTask=t=>!t.client_upload&&active(t);
  const visibleTasks=()=>state.tasks.filter(t=>state.filter==='all'||(state.filter==='active'?active(t):state.filter==='failed'?t.status==='FAILED':state.filter==='paused'?t.status==='PAUSED':t.status==='COMPLETED'));
  function renderTaskSelection(){
    const selected=state.tasks.filter(t=>state.taskSelected.has(t.id)),visible=visibleTasks().filter(t=>!t.client_upload),count=visible.filter(t=>state.taskSelected.has(t.id)).length;
    $('task-all').checked=visible.length>0&&count===visible.length;$('task-all').indeterminate=count>0&&count<visible.length;
    $('task-all').disabled=!visible.length||!state.taskFresh||state.taskBatchBusy;
    $('task-batch-actions').classList.toggle('hidden',!selected.length);
    $('task-selected-count').textContent=`已选 ${selected.length} 项`;
    $('task-batch-start').disabled=state.taskBatchBusy||!state.taskFresh||!selected.some(canStartTask);
    $('task-batch-pause').disabled=state.taskBatchBusy||!state.taskFresh||!selected.some(canPauseTask);
    const cleanup=selected.length?selected:visible;
    $('task-cleanup').disabled=state.taskBatchBusy||!state.taskFresh||!cleanup.some(t=>['COMPLETED','FAILED'].includes(t.status));
  }
  function renderTasks(){
    $('task-connection').textContent=state.taskError||'';$('task-connection').classList.toggle('hidden',!state.taskError);
    const visibleIds=new Set(visibleTasks().map(t=>t.id));for(const id of state.taskSelected)if(!visibleIds.has(id))state.taskSelected.delete(id);
    const c=taskCounts();Object.entries(c).forEach(([key,value])=>{$('filter-'+key).textContent=value;$('filter-'+key).classList.toggle('hidden',value===0)});
    $('task-count').textContent=c.active;$('task-count').classList.toggle('hidden',!c.active);
    const filtered=visibleTasks();
    replaceRows($('task-list'),filtered.slice().reverse().slice(0,state.taskVisibleLimit||100).map(t=>{
      const p=progress(t),status=t.status||'QUEUED',type=fileKind({name:t.name,folder:false});
      const buttons=t.client_upload?(t.status==='FAILED'?`<button class="icon-btn" data-receive-retry="${esc(t.id)}" aria-label="重新传送 ${esc(t.name)}" title="重新传送到 NAS" ${uploadBusy?'disabled':''}>${ico('refresh')}</button><button class="icon-btn" data-receive-dismiss="${esc(t.id)}" aria-label="移除失败记录">${ico('x')}</button>`:'<span class="action-placeholder" aria-hidden="true"></span>'):active(t)?`<button class="icon-btn" ${state.taskBatchBusy?'disabled':''} title="暂停任务" aria-label="暂停 ${esc(t.name)}" data-task-action="pause" data-id="${esc(t.id)}">${ico('pause')}</button>`:status==='PAUSED'?`<button class="icon-btn" ${state.taskBatchBusy?'disabled':''} title="继续任务" aria-label="继续 ${esc(t.name)}" data-task-action="resume" data-id="${esc(t.id)}">${ico('play')}</button>`:status==='FAILED'?`<button class="icon-btn" ${state.taskBatchBusy?'disabled':''} title="重试任务" aria-label="重试 ${esc(t.name)}" data-task-action="retry" data-id="${esc(t.id)}">${ico('refresh')}</button>`:'<span class="action-placeholder" aria-hidden="true"></span>';
      return [t.id,`<tr class="${state.taskSelected.has(t.id)?'row-selected':''}"><td class="cbox"><input type="checkbox" data-task-select="true" data-id="${esc(t.id)}" aria-label="选择任务 ${esc(t.name)}" ${state.taskSelected.has(t.id)?'checked':''} ${t.client_upload||state.taskBatchBusy||!state.taskFresh?'disabled':''}></td><td><div class="task-cell"><span class="file-icon ${type}">${ico('file')}</span><div class="minzero"><div class="task-title-line"><button class="task-name" title="${esc(t.relative||t.name)}" data-detail="${esc(t.id)}">${esc(t.name)}</button><span class="task-direction">${ico(t.kind==='upload'?'upload':'download')}${t.kind==='upload'?'上传':'下载'}</span></div>${t.status==='FAILED'&&t.message?`<span class="task-error" title="${esc(t.message)}">失败原因：${esc(t.message)}</span>`:''}</div></div></td><td>${bytes(t.size)}</td><td><div class="task-progress"><progress class="meter ${status==='COMPLETED'?'done':''}" value="${p.toFixed(2)}" max="100"></progress><span>${p.toFixed(0)}%</span></div></td><td>${['DOWNLOADING','UPLOADING'].includes(status)&&state.taskFresh?speed(t.speed):'—'}</td><td><span class="status ${esc(status)}">${esc(t.kind==='upload'&&status==='FAILED'?'上传失败':statuses[status]||status)}</span></td><td><div class="task-actions">${buttons}<button class="icon-btn" title="查看详情" aria-label="查看任务详情" data-detail="${esc(t.id)}">${ico('more')}</button></div></td></tr>`];
    }));
    $('task-more').classList.toggle('hidden',filtered.length<=(state.taskVisibleLimit||100));
    $('task-results').classList.toggle('is-empty',!filtered.length);
    $('tasks-empty').classList.toggle('hidden',!!filtered.length);
    const emptyHTML=state.tasks.length?emptyMarkup('暂无符合条件的传输任务','切换其他分类查看任务。'):emptyMarkup('还没有传输任务','上传本机文件到网盘，或选择网盘文件下载到 NAS。','<button class="btn primary" data-go="drive">去我的网盘</button><button class="btn secondary" data-go="share">解析分享链接</button>');
    if($('tasks-empty').innerHTML!==emptyHTML)$('tasks-empty').innerHTML=emptyHTML;
    renderTaskSelection();
  }
  function selectTaskTab(el){
    if(state.filter!==el.dataset.filter)state.taskSelected.clear();
    state.filter=el.dataset.filter;state.taskVisibleLimit=100;
    document.querySelectorAll('.tab').forEach(x=>{const on=x===el;x.classList.toggle('selected',on);x.setAttribute('aria-selected',String(on));x.tabIndex=on?0:-1});
    $('task-results').setAttribute('aria-labelledby',el.id);renderTasks();
  }
  document.querySelectorAll('.tab').forEach(el=>{
    el.addEventListener('click',()=>selectTaskTab(el));
    el.addEventListener('keydown',e=>{
      if(!['ArrowLeft','ArrowRight','Home','End'].includes(e.key))return;e.preventDefault();
      const tabs=[...document.querySelectorAll('.tab')],index=tabs.indexOf(el);
      const next=e.key==='Home'?0:e.key==='End'?tabs.length-1:(index+(e.key==='ArrowRight'?1:-1)+tabs.length)%tabs.length;
      tabs[next].focus();selectTaskTab(tabs[next]);
    });
  });
  $('task-more').addEventListener('click',()=>{state.taskVisibleLimit=(state.taskVisibleLimit||100)+100;renderTasks()});
  $('task-refresh').addEventListener('click',()=>run(refreshTasks));
  $('task-all').addEventListener('change',()=>{if(state.taskBatchBusy)return;for(const t of visibleTasks().filter(t=>!t.client_upload))$('task-all').checked?state.taskSelected.add(t.id):state.taskSelected.delete(t.id);renderTasks()});
  $('task-list').addEventListener('change',e=>{const input=e.target;if(!input.matches('[data-task-select]')||state.taskBatchBusy)return;input.checked?state.taskSelected.add(input.dataset.id):state.taskSelected.delete(input.dataset.id);renderTasks()});
  async function batchTaskAction(action){
    if(state.taskBatchBusy||!state.taskFresh)return;
    const targets=state.tasks.filter(t=>state.taskSelected.has(t.id)&&(action==='start'?canStartTask(t):canPauseTask(t)));
    if(!targets.length)return;
    state.taskBatchBusy=true;renderTasks();
    const failed=[];let succeeded=0;
    try{
      // Bound concurrent requests; preserve individual failures and continue the remaining tasks.
      let next=0;
      await Promise.all(Array.from({length:Math.min(4,targets.length)},async()=>{
        while(next<targets.length){const t=targets[next++],operation=action==='pause'?'pause':t.status==='FAILED'?'retry':'resume';
          try{await api(`tasks/${encodeURIComponent(t.id)}/${operation}`,'POST');succeeded++}
          catch(e){failed.push({id:t.id,name:t.name,message:e.message||String(e)})}
        }
      }));
      state.taskSelected=new Set(failed.map(t=>t.id));
      toast(`${action==='start'?'已开始':'已暂停'} ${succeeded} 项${failed.length?`，${failed.length} 项失败：${failed[0].name}（${failed[0].message}）`:''}`);
    }finally{state.taskBatchBusy=false;await refreshTasks();renderTasks()}
  }
  $('task-batch-start').addEventListener('click',()=>run(()=>batchTaskAction('start')));
  $('task-batch-pause').addEventListener('click',()=>run(()=>batchTaskAction('pause')));

  let cleanupSnapshot=[];
  function updateCleanupCount(){
    const files=$('cleanup-delete-files').checked;
    $('cleanup-title').textContent=`清理 ${cleanupSnapshot.length} 条任务记录？`;
    $('cleanup-file-warning').classList.toggle('hidden',!files);
    $('cleanup-confirm').textContent=files?'删除并清理':'清理';
    $('cleanup-confirm').classList.toggle('danger',files);$('cleanup-confirm').disabled=!cleanupSnapshot.length;
  }
  $('task-cleanup').addEventListener('click',()=>{
    const candidates=state.taskSelected.size?state.tasks.filter(t=>state.taskSelected.has(t.id)):visibleTasks();
    cleanupSnapshot=candidates.filter(t=>['COMPLETED','FAILED'].includes(t.status)).map(t=>({id:t.id,name:t.name,kind:t.kind}));
    if(!cleanupSnapshot.length)return;
    $('cleanup-delete-files').checked=false;$('cleanup-delete-files').disabled=cleanupSnapshot.every(t=>t.kind==='upload');$('cleanup-errors').textContent='';$('cleanup-errors').classList.add('hidden');
    updateCleanupCount();showModal('cleanup-modal');
  });
  $('cleanup-delete-files').addEventListener('change',updateCleanupCount);
  for(const id of ['cleanup-close','cleanup-cancel'])$(id).addEventListener('click',()=>hideModal('cleanup-modal'));
  $('cleanup-confirm').addEventListener('click',()=>run(async()=>{
    const ids=cleanupSnapshot.map(t=>t.id),deleteFiles=$('cleanup-delete-files').checked;if(!ids.length)return;
    $('cleanup-confirm').disabled=true;$('cleanup-delete-files').disabled=true;
    try{
      const out=await api('tasks/cleanup','POST',{ids,delete_files:deleteFiles});
      const failures=out.failures||[];
      if(failures.length){
        $('cleanup-errors').textContent=`${failures.length} 条任务未完成清理，记录已保留${deleteFiles?'（部分文件可能已删除）':''}：\n`+failures.slice(0,8).map(f=>`${cleanupSnapshot.find(t=>t.id===f.id)?.name||'任务'}：${f.message}`).join('\n');
        $('cleanup-errors').classList.remove('hidden');
        const failedIds=new Set(failures.map(f=>f.id));cleanupSnapshot=cleanupSnapshot.filter(t=>failedIds.has(t.id));
      }else hideModal('cleanup-modal');
      toast(`已清理 ${out.removed} 条记录${out.skipped?'，已跳过 '+out.skipped+' 条状态变化或仍在收尾的任务':''}`);await refreshTasks();
    }catch(e){$('cleanup-errors').textContent=e.message||String(e);$('cleanup-errors').classList.remove('hidden')}
    finally{$('cleanup-delete-files').disabled=false;updateCleanupCount()}
  }));

  function renderDetail(){
    const t=state.tasks.find(x=>x.id===state.detailId);if(!t){hideModal('task-modal');return}
    const p=progress(t),chunks=t.chunks||[],done=chunks.filter(x=>x.done).length;
    const expanded=$('task-diagnostics')?.open;
    const blocks=chunks.length?chunks.slice(0,480).map(x=>`<span class="chunk-cell ${x.done?'done':'pending'}" title="${x.done?'已完成':'未完成'}"></span>`).join(''):'<p class="chunk-caption">暂无分片信息</p>';
    const action=t.client_upload?'':active(t)?`<button class="btn secondary" data-task-action="pause" data-id="${esc(t.id)}">${ico('pause')} 暂停任务</button>`:t.status==='PAUSED'?`<button class="btn primary" data-task-action="resume" data-id="${esc(t.id)}">${ico('play')} 继续任务</button>`:t.status==='FAILED'?`<button class="btn primary" data-task-action="retry" data-id="${esc(t.id)}">${ico('refresh')} 重试任务</button>`:'';
    replaceContent($('task-detail-content'),`<div class="detail-title"><span class="file-icon ${fileKind({name:t.name,folder:false})}">${ico('file')}</span><div><h2>${esc(t.name)}</h2><div class="detail-meta">${esc(t.kind==='upload'?'上传到网盘':t.kind==='share'?'分享下载':'我的网盘下载')}</div></div></div><div class="detail-progress-heading"><strong>${p.toFixed(1)}%</strong><span class="status ${esc(t.status)}">${esc(t.kind==='upload'&&t.status==='FAILED'?'上传失败':statuses[t.status]||t.status)}</span></div><progress class="meter detail-meter ${t.status==='COMPLETED'?'done':''}" value="${p.toFixed(2)}" max="100"></progress><div class="detail-stats"><div class="detail-stat"><small>${t.kind==='upload'?'已上传':'已下载'} / 总大小</small><strong>${bytes(t.downloaded)} / ${bytes(t.size)}</strong></div><div class="detail-stat"><small>传输速度</small><strong>${['DOWNLOADING','UPLOADING'].includes(t.status)&&state.taskFresh?speed(t.speed):'—'}</strong></div></div><div class="detail-location"><small>${t.kind==='upload'?'网盘位置':'保存位置'}</small><p>${esc(t.kind==='upload'?(t.destination||'网盘目录'):(t.destination||'')+' / '+(t.relative||t.name))}</p></div>${t.message?`<p class="detail-feedback">${esc(t.message)}</p>`:''}${t.kind==='upload'&&['PAUSED','FAILED'].includes(t.status)?'<p class="tiny-help">继续或重试会使用 NAS 缓存重新上传，无需再次选择文件。</p>':''}<div class="detail-actions">${action}</div><details class="advanced-settings" id="task-diagnostics" ${expanded?'open':''}><summary id="diagnostic-toggle">诊断信息</summary><p class="tiny-help">重试 ${Number(t.attempts||0)} 次 · 创建于 ${esc(time(t.created))}</p><h3>${t.kind==='upload'?'上传校验':'下载分片（'+done+'/'+chunks.length+'）'}</h3><div class="${t.kind==='upload'?'':'chunk-grid'}">${t.kind==='upload'?'<p class="chunk-caption">NAS 缓存会在上传前校验，上传完成后自动释放。</p>':blocks}</div>${t.kind==='upload'?'':'<p class="chunk-caption">绿色为已完成分片，蓝色为未完成分片；最多显示前 480 个。</p>'}</details>`);
  }
  function openDetail(id){state.detailId=id;renderDetail();showModal('task-modal')}
  $('detail-close').addEventListener('click',()=>{state.detailId=null;hideModal('task-modal')});
  function folderRowFromEvent(e){
    if(e.target.closest('input,button,a,label'))return null;
    const row=e.target.closest('tr[data-folder-kind][data-folder-id]');
    return row && (row.closest('#drive-files') || row.closest('#share-files')) ? row : null;
  }
  // Ignore checkbox/control clicks so folders can still be selected for download.
  document.addEventListener('click',e=>{
    const row=folderRowFromEvent(e);
    if(row){e.preventDefault();run(()=>descend(row.dataset.folderKind,row.dataset.folderId))}
  });
  document.addEventListener('keydown',e=>{
    if(e.key!=='Enter' || e.target.tagName!=='TR')return;
    const row=folderRowFromEvent(e);
    if(row){e.preventDefault();run(()=>descend(row.dataset.folderKind,row.dataset.folderId))}
  });
  document.addEventListener('click',e=>{
    if(e.target.closest('[data-login]')){run(login);return}
    const go=e.target.closest('[data-go]');if(go){page(go.dataset.go);return}
    const reload=e.target.closest('[data-reload]');if(reload){run(()=>loadFiles(reload.dataset.reload));return}
    if(e.target.closest('[data-clear-search]')){resetSearchControl();$('drive-search-toggle').focus();run(searchDrive);return}
    const sort=e.target.closest('[data-sort]');if(sort){const kind=sort.closest('#page-drive')?'drive':'share',s=state[kind];s.direction=s.sort===sort.dataset.sort?-s.direction:1;s.sort=sort.dataset.sort;renderFiles(kind);return}
    const bread=e.target.closest('[data-crumb]');if(bread){run(()=>crumb(bread.dataset.crumb,Number(bread.dataset.pos)));return}
    const dismiss=e.target.closest('[data-receive-dismiss]');if(dismiss){const id=dismiss.dataset.receiveDismiss;state.ingesting=state.ingesting.filter(t=>t.id!==id);state.tasks=state.tasks.filter(t=>t.id!==id);renderTasks();return}
    const retry=e.target.closest('[data-receive-retry]');if(retry){if(uploadBusy)return;const t=state.ingesting.find(t=>t.id===retry.dataset.receiveRetry);if(!t)return;
      askConfirmation('请先核对任务列表，确认该文件尚未送达 NAS，再重新传送。继续？',async()=>{uploadBusy=true;t.status='RECEIVING';t.message='';renderTasks();try{const out=await uploadOne(t.file,t.target,n=>{t.downloaded=n;renderTasks()});state.ingesting=state.ingesting.filter(x=>x.id!==t.id);state.tasks=state.tasks.filter(x=>x.id!==t.id);state.tasks.push(out.task);toast('文件已送达 NAS，已创建后台上传任务')}catch(e){t.status='FAILED';t.message=e.message;t.downloaded=0}finally{uploadBusy=false;renderTasks();renderFiles('drive')}});return}
    const detail=e.target.closest('[data-detail]');if(detail){openDetail(detail.dataset.detail);return}
    const button=e.target.closest('[data-task-action]');if(button){if(state.taskBatchBusy)return;run(async()=>{button.disabled=true;try{await api(`tasks/${encodeURIComponent(button.dataset.id)}/${encodeURIComponent(button.dataset.taskAction)}`,'POST');await refreshTasks()}finally{button.disabled=false}})}
  });
  document.addEventListener('change',e=>{const input=e.target;if(!input.dataset.select)return;const s=state[input.dataset.select];const f=s.files.find(v=>v.id===input.dataset.id);if(input.checked&&f)s.selected.set(f.id,f);else s.selected.delete(input.dataset.id);renderFiles(input.dataset.select)});
  async function account(){
    try{
      const out=await api('auth/account');state.account=out;
      $('account-mini').textContent=out.nickname||'夸克已登录';$('account-hint').textContent='已连接 · 点击查看';
      $('account-name').textContent=out.nickname||'夸克已登录';$('account-description').textContent=out.uid?'UID：'+out.uid:'已登录夸克网盘';
      updateAccountControls();
      return out;
    }catch{
      state.account=null;$('account-mini').textContent='未登录夸克';$('account-hint').textContent='点击扫码登录';
      $('account-name').textContent='未登录';$('account-description').textContent='登录后可访问个人网盘和分享下载';updateAccountControls();
      return null;
    }
  }
  function updateAccountControls(){
    $('logout-btn').classList.toggle('hidden',!state.account);
    $('account-login').classList.toggle('hidden',!!state.account);
    $('account-modal-login').textContent=state.account?'退出登录':'扫码登录';
    renderFiles('drive');
  }
  $('account-login').addEventListener('click',()=>run(login));
  let membershipRequest=0;
  function renderAccountInfo(info,membership,loading=false){
    const names={NORMAL:'普通用户',VIP:'VIP 会员',EXP_VIP:'VIP 会员',SUPER_VIP:'SVIP 超级会员',EXP_SVIP:'SVIP 超级会员',Z_VIP:'SVIP+ 超级会员 Plus'};
    const badges={VIP:'vip',EXP_VIP:'vip',SUPER_VIP:'svip',EXP_SVIP:'svip',Z_VIP:'zvip'};
    const kind=membership?.type||'',label=(Object.hasOwn(names,kind)?names[kind]:'')||(kind?`会员（${kind}）`:loading?'正在读取会员信息…':'会员信息暂不可用');
    const badge=Object.hasOwn(badges,kind)?badges[kind]:null;
    const marker=badge?`<img class="membership-icon member-${badge}" src="${base}/assets/membership/${badge}.png" alt="${esc(label)}" title="${esc(label)}">`:`<span class="membership-badge">${esc(label)}</span>`;
    const format=value=>Number(value)>=1099511627776?(Number(value)/1099511627776).toFixed(2)+' TB':bytes(value);
    const capacity=membership?.total_bytes!=null?`总空间 ${format(membership.total_bytes)}`:'';
    const usage=membership?.used_bytes!=null?`已用 ${format(membership.used_bytes)}`:'';
    $('account-modal-content').innerHTML=`<div class="account-detail"><div class="account-name-row"><h3>${esc(info.nickname||'夸克用户')}</h3>${marker}</div>${capacity||usage?`<p class="account-capacity">${esc([usage,capacity].filter(Boolean).join(' / '))}</p>`:''}<small>${info.uid?'账号 ID：'+esc(info.uid):'已登录夸克'}</small></div>`;
  }
  async function accountOpen(){
    if(!state.account){await login();return}
    const info=state.account,request=++membershipRequest;
    renderAccountInfo(info,null,true);$('account-modal-login').textContent='退出登录';showModal('account-modal');
    let membership=null;try{membership=await api('auth/membership')}catch{ /* Membership failure never invalidates login. */ }
    if(request===membershipRequest&&state.account===info&&state.modal==='account-modal')renderAccountInfo(info,membership);
  }
  $('account-open').addEventListener('click',()=>run(accountOpen));
  $('account-modal-close').addEventListener('click',()=>hideModal('account-modal'));
  $('account-modal-login').addEventListener('click',()=>run(async()=>{
    if(!state.account){hideModal('account-modal');await login();return}
    if(await logout())hideModal('account-modal');
  }));
  function qrCanvas(url){
    const qr=new window.QuarkQRCode(0,1);qr.addData(url);qr.make();
    const cv=$('qr-canvas'),ctx=cv.getContext('2d'),N=qr.getModuleCount(),cell=cv.width/(N+8);
    ctx.fillStyle='white';ctx.fillRect(0,0,256,256);ctx.fillStyle='#1c2c47';
    for(let y=0;y<N;y++)for(let x=0;x<N;x++)if(qr.isDark(y,x))ctx.fillRect(Math.floor((x+4)*cell),Math.floor((y+4)*cell),Math.ceil(cell),Math.ceil(cell));
  }
  async function login(){
    closeLogin();const request=++state.loginRequest;showModal('login-modal');$('qr-canvas').getContext('2d').clearRect(0,0,256,256);$('qr-status').textContent='正在获取二维码…';
    let out;try{out=await api('auth/qr-sessions','POST',{})}catch(e){if(request===state.loginRequest)$('qr-status').textContent='获取失败：'+e.message;return}
    if(request!==state.loginRequest)return;state.qr=out;qrCanvas(out.url);$('qr-status').textContent='等待扫码（二维码约 5 分钟有效）';
    state.poll=setInterval(async()=>{
      try{
        if(!state.qr)return;
        const result=await api('auth/qr-sessions/'+encodeURIComponent(state.qr.id));
        if(request!==state.loginRequest)return;
        $('qr-status').textContent={WAITING:'等待扫码…',SCANNED:'已扫码，请在手机上确认',EXPIRED:'二维码已过期，请刷新',SUCCESS:'登录成功'}[result.status]||result.status;
        if(result.status==='SUCCESS'){closeLogin();await account();run(()=>loadFiles('drive'));toast('扫码登录成功')}
        else if(['EXPIRED','FAILED','CANCELLED'].includes(result.status)){clearInterval(state.poll);state.poll=null}
      }catch(e){if(request===state.loginRequest)$('qr-status').textContent=e.message}
    },2500);
  }
  function closeLogin(){state.loginRequest++;clearInterval(state.poll);state.poll=null;state.qr=null;hideModal('login-modal')}
  $('modal-close').addEventListener('click',closeLogin);$('qr-retry').addEventListener('click',()=>run(login));
  $('account-check').addEventListener('click',()=>run(async()=>{const out=await account();toast(out?'账号登录状态正常':'尚未登录或登录已过期')}));
  let logoutPending=false;
  async function logout(){
    if(logoutPending||!state.account)return false;
    if(!confirm('确定退出当前夸克账号？尚未完成的传输任务可能无法继续。'))return false;
    logoutPending=true;$('logout-btn').disabled=true;$('account-modal-login').disabled=true;
    try{
      await api('auth/account','DELETE');await account();state.drive.files=[];state.drive.selected.clear();renderFiles('drive');toast('已退出登录');return true;
    }finally{logoutPending=false;$('logout-btn').disabled=false;$('account-modal-login').disabled=false}
  }
  $('logout-btn').addEventListener('click',()=>run(logout));
  async function loadSettings(){
    if(state.settingsLoading||state.settingsDirty)return;state.settingsLoading=true;
    const fields=[...document.querySelectorAll('#downloads-section input,#setting-dir')];fields.forEach(el=>el.disabled=true);settingsStatus('正在加载下载设置…');
    try{
      const [settings,,runtime]=await Promise.all([api('settings'),loadLocations(),api('settings/runtime')]);state.runtimeConcurrent=runtime.concurrent;state.settings=settings;state.settingsReady=true;
      populateLocation($('setting-dir'),settings.download_dir);
      for(const key of ['concurrent','connections','chunk_mib','limit_mib','reserve_gib','retries'])$('setting-'+key).value=settings[key]??'';
      $('setting-cleanup').checked=!!settings.cleanup;syncThemeControls();settingsStatus(savedSettingsStatus());
    }catch(e){settingsStatus('设置加载失败，请重新进入设置页重试：'+(e.message||String(e)))}
    finally{state.settingsLoading=false;fields.forEach(el=>el.disabled=!state.settingsReady||(el.id==='setting-dir'&&!state.locations.length))}
  }
  function savedSettingsStatus(){return state.runtimeConcurrent!==state.settings?.concurrent?`已保存 · 并发待重启生效（当前 ${state.runtimeConcurrent??'未知'}，已保存 ${state.settings?.concurrent}）`:'下载设置已保存'}
  function settingsStatus(message){$('settings-status').textContent=message;$('setting-save').disabled=!state.settingsReady||!state.settingsDirty||state.settingsSaving}
  function markSettingsDirty(){if(!state.settingsReady)return;state.settingsDirty=true;settingsStatus('有未保存的下载设置')}
  for(const key of ['concurrent','connections','chunk_mib','limit_mib','reserve_gib','retries','cleanup','dir'])$('setting-'+key).addEventListener('change',markSettingsDirty);
  for(const key of ['concurrent','connections','chunk_mib','limit_mib','reserve_gib','retries'])$('setting-'+key).addEventListener('input',markSettingsDirty);
  async function saveSettings(){
    const settings={...state.settings};
    if(state.settingsSaving||!state.settingsReady)return;
    for(const key of ['concurrent','connections','chunk_mib','limit_mib','reserve_gib','retries']){
      const el=$('setting-'+key),value=Number(el.value);
      if(!el.checkValidity() || !Number.isInteger(value) || value<0){settingSection('downloads-section');if(el.closest('details'))el.closest('details').open=true;el.focus();el.reportValidity();settingsStatus('请检查 '+el.parentElement.querySelector('span').textContent);return}
      settings[key]=value;
    }
    settings.cleanup=$('setting-cleanup').checked;settings.download_dir=$('setting-dir').value;
    if(!state.locations.some(l=>l.path===settings.download_dir)){settingSection('storage-section');$('setting-dir').focus();settingsStatus('请先选择 NAS 已授权下载目录');return}
    state.settingsSaving=true;settingsStatus('正在保存…');$('setting-save').textContent='保存中…';
    // Keep form values stable while this snapshot is being saved.
    const fields=[...document.querySelectorAll('#downloads-section input,#setting-dir')];fields.forEach(el=>el.disabled=true);
    try{state.settings=await api('settings','PUT',settings);state.settingsDirty=false;settingsStatus(savedSettingsStatus());toast(savedSettingsStatus())}
    catch(e){settingsStatus('保存失败：'+(e.message||String(e)))}
    finally{fields.forEach(el=>el.disabled=el.id==='setting-dir'&&!state.locations.length);state.settingsSaving=false;settingsStatus($('settings-status').textContent);$('setting-save').textContent='保存下载设置'}
  }
  $('setting-save').addEventListener('click',()=>run(saveSettings));
  $('setting-dir-refresh').addEventListener('click',()=>run(async()=>{const current=$('setting-dir').value;await loadLocations();populateLocation($('setting-dir'),current);toast('已刷新授权目录')}));
  function settingSection(id){
    state.settingSection=id;
    document.querySelectorAll('.setting-panel').forEach(panel=>panel.classList.toggle('hidden',panel.id!==id));
    document.querySelectorAll('.setting-nav').forEach(button=>{const on=button.dataset.section===id;button.classList.toggle('active',on);button.setAttribute('aria-current',on?'page':'false')});
    $('settings-actions').classList.toggle('hidden',!['downloads-section','storage-section'].includes(id));
  }
  document.querySelectorAll('.setting-nav').forEach(btn=>btn.addEventListener('click',()=>settingSection(btn.dataset.section)));
  settingSection(state.settingSection);
  function syncThemeControls(){const preference=window.QuarkDriveTheme?.getPreference()||'auto';$('setting-theme').value=preference;document.querySelectorAll('input[name="theme-mode"]').forEach(i=>i.checked=i.value===preference);$('theme-source').textContent=preference==='auto'?(window.QuarkDriveTheme?.getSource()==='fnos'?'当前跟随 fnOS 主题':'未连接到 fnOS 主题，暂时跟随浏览器'):'手动主题，仅保存在当前浏览器'}
  window.addEventListener('quarkdrive:theme',syncThemeControls);
  document.querySelectorAll('input[name="theme-mode"]').forEach(el=>el.addEventListener('change',()=>{window.QuarkDriveTheme.setPreference(el.value);syncThemeControls()}));
  $('setting-theme').addEventListener('change',e=>{window.QuarkDriveTheme.setPreference(e.target.value);syncThemeControls()});
  document.addEventListener('keydown',e=>{
    if(!state.modal)return;
    if(e.key==='Escape'){e.preventDefault();if(state.modal==='login-modal')closeLogin();else hideModal(state.modal);return}
    if(e.key==='Tab'){
      const items=focusable($(state.modal)),first=items[0],last=items.at(-1);
      if(e.shiftKey&&document.activeElement===first){e.preventDefault();last?.focus()}
      else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus()}
    }
  });
  for(const name of ['login-modal','task-modal','account-modal','download-modal','cleanup-modal','upload-modal','drive-delete-modal','confirmation-modal'])$(name).addEventListener('click',e=>{if(e.target!==$(name))return;if(name==='login-modal')closeLogin();else hideModal(name)});
  syncThemeControls();renderFiles('drive');renderFiles('share');
  setInterval(()=>{if(!document.hidden&&state.page==='tasks'&&!state.taskBatchBusy&&!state.tasksRefreshing&&Date.now()>=(state.nextTaskPoll||0))refreshTasks().catch(()=>{})},1000);
  document.addEventListener('visibilitychange',()=>{if(!document.hidden&&state.page==='tasks')refreshTasks().catch(()=>{})});
  run(async()=>{ if(await account()) await loadFiles('drive'); });run(loadSettings);
})();
