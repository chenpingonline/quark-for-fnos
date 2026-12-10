const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const source=fs.readFileSync('frontend/assets/app.js','utf8');
test('stable task polling preserves existing DOM controls despite browser HTML normalization',()=>{
 const code=source.slice(source.indexOf('  function replaceContent('),source.indexOf('  function emptyMarkup('));
 let writes=0;let html='';
 const el={contains:()=>false,get innerHTML(){return html},set innerHTML(value){writes++;html=value.replace('<input checked>','<input checked="">')}};
 const render=vm.runInNewContext(`(()=>{${code};return replaceContent})()`,{document:{activeElement:null},state:{modal:null}});
 render(el,'<input checked>');render(el,'<input checked>');assert.equal(writes,1);
 render(el,'<input>');assert.equal(writes,2);
});
test('overlapping refresh requests fetch a fresh snapshot after the pending response',async()=>{
 const start=source.indexOf('  async function refreshTasks()');
 const code=source.slice(start,source.indexOf('  const canStartTask=',start));
 let resolveFirst,calls=0;const followups=[];
 const state={tasksRefreshing:false,ingesting:[{id:'receiving',client_upload:true}],detailId:null};
 const refresh=vm.runInNewContext(`(()=>{${code};return refreshTasks})()`,{
  state,active:()=>false,api:()=>++calls===1?new Promise(r=>resolveFirst=r):Promise.resolve({tasks:[{id:'durable'}]}),
  renderTasks:()=>{},run:fn=>{followups.push(fn())}
 });
 const first=refresh();await refresh();assert.equal(calls,1);
 resolveFirst({tasks:[]});await first;await Promise.all(followups);
 assert.equal(calls,2);assert.equal(state.tasks.map(t=>t.id).join(','),'durable,receiving');
});
test('failed polling preserves tasks, marks them stale and backs off; success recovers',async()=>{
 const start=source.indexOf('  async function refreshTasks()');
 const code=source.slice(start,source.indexOf('  const canStartTask=',start));
 const old={id:'old',status:'PAUSED'},local={id:'local',status:'FAILED',client_upload:true};
 const state={tasks:[old,local],ingesting:[local],detailId:null};let fail=true;
 const refresh=vm.runInNewContext(`(()=>{${code};return refreshTasks})()`,{state,Date:{now:()=>10000},active:()=>false,renderTasks:()=>{},run:fn=>fn(),api:async()=>{if(fail)throw Error('offline');return {tasks:[old]}}});
 await assert.rejects(refresh(),/offline/);assert.equal(state.taskFresh,false);assert.equal(state.tasks.length,2);assert.equal(state.nextTaskPoll,12000);
 await assert.rejects(refresh(),/offline/);assert.equal(state.nextTaskPoll,14000);
 fail=false;await refresh();assert.equal(state.taskFresh,true);assert.equal(state.taskError,'');assert.equal(state.taskPollFailures,0);assert.equal(state.tasks[1],local);
});
