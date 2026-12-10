const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const source=fs.readFileSync('frontend/assets/fnos-host.js','utf8').replace(/^import .*;\n/,'').replaceAll('export ','');
function fixture(standalone=false){
 const calls=[];
 class TrimApp {isStandaloneWeb=standalone;async ready(){calls.push('ready')}async openAppSetting(){calls.push('settings')}}
 const host=vm.runInNewContext(`(()=>{${source};return {openAuthorization,getHost}})()`,{TrimApp,setTimeout,clearTimeout});
 return {host,calls};
}
test('authorization opens the same official app settings API used by nginx-web',async()=>{
 const {host,calls}=fixture();const sdk=host.getHost();await host.openAuthorization();
 assert.equal(host.getHost(),sdk);assert.deepEqual(calls,['ready','settings']);
});
test('standalone browser gets actionable guidance without trying host settings',async()=>{
 const {host,calls}=fixture(true);await assert.rejects(host.openAuthorization(),/访问权限/);
 assert.deepEqual(calls,['ready']);
});
