'use strict';
try { window.ksu?.enableEdgeToEdge?.(true) } catch { /* Older managers retain native padding. */ }
const header=document.querySelector('header');
const main=document.querySelector('main');
main.addEventListener('scroll',()=>header.classList.toggle('scrolled',main.scrollTop>1),{passive:true});
// Hold the bar at its original screen coordinates throughout the IME animation.
// KSU resizes the WebView, while some other hosts only resize visualViewport.
const root=document.documentElement;
const nav=document.querySelector('nav');
const editable=()=>document.activeElement?.matches('input:not([type=checkbox]),textarea');
let anchor=null,releaseTimer;
function pinBar(){
 if(anchor)return;
 const box=nav.getBoundingClientRect();
 anchor={width:innerWidth,height:innerHeight,visual:window.visualViewport?.height||innerHeight};
 root.style.setProperty('--bar-y',box.top+'px');
 root.style.setProperty('--bar-size',box.height+'px');
 root.classList.add('bar-pinned');
}
function releaseBar(){
 clearTimeout(releaseTimer);
 anchor=null;
 root.classList.remove('bar-pinned','ime');
 root.style.removeProperty('--bar-y');
 root.style.removeProperty('--bar-size');
 root.style.removeProperty('--ime-overlap');
}
function updateViewport(){
 if(!anchor)return;
 clearTimeout(releaseTimer);
 if(Math.abs(innerWidth-anchor.width)>32||innerHeight>anchor.height+1){
  releaseBar();
  if(editable())pinBar();
  return;
 }
 const vv=window.visualViewport;
 const height=Math.min(innerHeight,vv?.height||innerHeight);
 const edge=height+(vv?.offsetTop||0);
 const covered=innerHeight<anchor.height-1||height<anchor.visual-1;
 root.classList.toggle('ime',covered);
 root.style.setProperty('--ime-overlap',Math.max(0,innerHeight-edge)+'px');
 if(!covered&&!editable())releaseTimer=setTimeout(releaseBar,180);
 if(covered&&editable())requestAnimationFrame(()=>{
  if(!anchor||!editable())return;
  const rect=document.activeElement.getBoundingClientRect();
  const visible=Math.min(main.getBoundingClientRect().bottom,edge)-14;
  if(rect.bottom>visible)main.scrollTop+=rect.bottom-visible;
 });
}
document.addEventListener('focusin',()=>{if(editable()){pinBar();updateViewport()}});
document.addEventListener('focusout',()=>requestAnimationFrame(updateViewport));
window.addEventListener('resize',updateViewport);
window.visualViewport?.addEventListener('resize',updateViewport);
const $ = id => document.getElementById(id);
const text = (id,value) => { $(id).textContent=value };
const icons = {
 refresh:'M20 5v6h-6M20 11a8 8 0 1 0-2 6',
 fork:'M6 21V13Q6 9 10 9H20M16 5l4 4-4 4M6 4V2M14 18h6',
 globe:'M22 12A10 10 0 1 1 2 12a10 10 0 0 1 20 0M2 12h20M12 2q-9 10 0 20 9-10 0-20',
 cell:'M4 19v-2m5 2v-6m5 6V9m5 10V5',
 wifi:'M2 8q10-8 20 0M5 12q7-6 14 0M8 16q4-4 8 0M12 20h.01',
 shield:'M12 2l8 3v6q0 7-8 11-8-4-8-11V5zM8 12l3 3 5-6',
 home:'M3 10l9-7 9 7v10H15v-7H9v7H3z',
 db:'M3 6a9 3 0 1 0 18 0 9 3 0 1 0-18 0M3 6v12a9 3 0 0 0 18 0V6M3 12a9 3 0 0 0 18 0',
 pulse:'M2 13h5l3-9 4 16 3-7h5',
 settings:'M3 7h3m6 0h9M3 17h9m6 0h3M6 7a3 3 0 1 0 6 0 3 3 0 1 0-6 0M12 17a3 3 0 1 0 6 0 3 3 0 1 0-6 0'
};
function icon(name){
 return '<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="'+icons[name]+'"/></svg>';
}
document.querySelectorAll('[data-icon]').forEach(el=>el.innerHTML=icon(el.dataset.icon));
const script='/data/adb/modules/warp_split/bin/warp-split.sh', conf='/data/adb/warp_split/warp_split.conf';
let pending=0,toastTimer,kv={},stats={},page='home',loading=false,editing=false,writing=false,geoBusy=false;
function toast(msg){
 clearTimeout(toastTimer);text('toast',msg);$('toast').hidden=false;
 toastTimer=setTimeout(()=>$('toast').hidden=true,4300);
}
function exec(cmd){
 return new Promise((resolve,reject)=>{
  if(typeof window.ksu?.exec!=='function')return reject(Error('请从 KernelSU 管理器打开模块页面'));
  const key='ws_'+Date.now()+'_'+(++pending);
  const timer=setTimeout(()=>{delete window[key];reject(Error('命令超时，请刷新状态'))},20000);
  const finish=(code,out,err)=>{
   clearTimeout(timer);delete window[key];
   if(Number(code)===0)resolve((out||'').replace(/\r/g,''));
   else reject(Error(err||'操作失败，请检查模块日志'));
  };
  // exec blocks the WebView until the root shell exits. Stream asynchronous
  // stdout lines when supported, preserving the same join semantics as exec.
  try{
   if(typeof window.ksu.spawn==='function'){
    const out=[],err=[];
    const sink=lines=>({emit:(event,line)=>{if(event==='data')lines.push(line)}});
    window[key]={stdout:sink(out),stderr:sink(err),emit(event,code){
     if(event==='exit')finish(code,out.join('\n'),err.join('\n'));
     else if(event==='error')finish(1,'',code?.message);
    }};
    window.ksu.spawn(cmd,'[]','{}',key);
   }else{
    window[key]=finish;
    window.ksu.exec(cmd,'{}',key);
   }
  }catch(e){clearTimeout(timer);delete window[key];reject(e)}
 });
}
const run = args=>exec('/system/bin/sh '+script+' '+args);
// Prefer Android's active Material palette. A missing role keeps the built-in theme.
const darkMode=matchMedia('(prefers-color-scheme: dark)');
async function applyPalette(){
 const scheme=darkMode.matches?'dark':'light';
 const roles={accent:'primary',onAccent:'on_primary',hero:'primary_container',deep:'on_primary_container'};
 const root=document.documentElement.style;
 for(const key of Object.keys(roles))root.removeProperty('--'+key);
 if(typeof window.ksu?.enableEdgeToEdge!=='function')return;
 try{
  const colors=await exec('for role in '+Object.values(roles).join(' ')+'; do cmd overlay lookup android android:color/system_${role}_'+scheme+' 2>/dev/null || echo unavailable; done');
  if(darkMode.matches!==(scheme==='dark'))return;
  const list=colors.trim().split('\n').map(x=>x.match(/#ff([a-f0-9]{6})$/i)?.[1]);
  if(list.length!==4||list.some(x=>!x)||new Set(list).size<4)return;
  Object.keys(roles).forEach((key,i)=>root.setProperty('--'+key,'#'+list[i]));
 }catch{ /* System palette unavailable. */ }
}
darkMode.addEventListener('change',applyPalette);
applyPalette();
const count=n=>Number(n||0).toLocaleString('zh-CN');
const size=n=>(Number(n||0)/1048576).toFixed(2)+' MB';
const fmt=(x,time=false)=>{
 if(!x)return '—';
 const d=new Date(x);
 if(!Number.isFinite(+d)||d.getFullYear()<2000)return '—';
 const dd=n=>String(n).padStart(2,'0');
 return d.getFullYear()+'-'+dd(d.getMonth()+1)+'-'+dd(d.getDate())+(time?' '+dd(d.getHours())+':'+dd(d.getMinutes()):'');
};
function label(tag,str,cls){
 const e=document.createElement(tag);e.textContent=str;if(cls)e.className=cls;return e;
}
// Presets never add a server until the user selects its address.
const dnsGroups=[
 {key:'CN_DNS',mode:'AUTO_DIRECT',pool:'Direct',title:'大陆直连',icon:'fork',providers:[
 ['阿里','223.5.5.5','223.6.6.6'],['腾讯 DNSPod','119.29.29.29'],['百度','180.76.76.76'],['114 DNS','114.114.114.114','114.114.115.115']]},
 {key:'PROXY_DNS',mode:'AUTO_PROXY',pool:'Tunnel',title:'Zero Trust 隧道',icon:'shield',providers:[
 ['Cloudflare','1.1.1.1','1.0.0.1'],['Google','8.8.8.8','8.8.4.4'],['Quad9 · 安全过滤','9.9.9.9','149.112.112.112'],['AdGuard · 广告过滤','94.140.14.14','94.140.15.15']]}
];
let dnsReport=null,readingDNS=false,dnsTimer,dnsTest=false;
const dnsModes={};
function addresses(group){
 return $(group.key).value.split(/[,\s]+/).filter(Boolean).map(a=>a.includes(':')?a:a+':53');
}
function changedDNS(){
 return dnsGroups.some(g=>dnsModes[g.mode]!==kv[g.mode]||addresses(g).join(',')!==(kv[g.key]||'').split(',').map(v=>v.trim()).filter(Boolean).map(a=>a.includes(':')?a:a+':53').join(','));
}
function dnsView(){
 for(const g of dnsGroups){
  const auto=dnsModes[g.mode]==='1',pool=dnsReport?.[g.pool];
  const selected=addresses(g);
  const container=$(g.pool);
  for(const b of container.querySelectorAll('[data-auto]'))b.setAttribute('aria-pressed',String(b.dataset.auto===dnsModes[g.mode]));
  for(const button of container.querySelectorAll('[data-address]'))button.setAttribute('aria-pressed',String(selected.includes(button.dataset.address)));
  text(g.pool+'Note',auto?'按延迟和失败率选优，响应过慢时再试同组备用。':'按填写顺序使用，失败后尝试下一项。只填一个即可固定。');
  const rows=$(g.pool+'List');
  rows.replaceChildren();
  if(!pool)continue;
  const now=Date.now()/1000;
  let rank=0;
  for(const v of pool.Servers){
   const row=label('div','','resolver'),info=label('div','',''),metrics=label('div','','');
   const name=g.providers.find(p=>p.slice(1).some(ip=>ip+':53'===v.Address))?.[0]||'自定义';
   const cooling=pool.Auto&&v.Until>now;
   const lead=!cooling&&rank++===0;
   info.append(label('strong',name),label('small',v.Address.replace(/^([0-9.]+):53$/,'$1')));
   metrics.append(label('b',cooling?'冷却 '+Math.ceil(v.Until-now)+'s':v.OK?Math.round(v.Latency)+' ms':v.Failed?'无响应':'待测速',lead?'tag ok':'tag'));
   const n=v.OK+v.Failed;
   metrics.append(label('small',(lead?'首选 · ':'')+(n?Math.round(100*v.OK/n)+'%':'—')));
   row.append(info,metrics);
   if(n){
    const detail=label('details','','resolverDetails');
    detail.append(label('summary','查看统计'),label('small','样本 '+n+' · 成功 '+v.OK+' · 失败 '+v.Failed+(v.LastFailure?' · 最近失败 '+new Date(v.LastFailure*1000).toLocaleString('zh-CN'):'')));
    detail.open=openedDNS.has(g.pool+v.Address);
    detail.ontoggle=()=>{if(detail.isConnected)openedDNS[detail.open?'add':'delete'](g.pool+v.Address)};
    row.append(detail);
   }
   rows.append(row);
  }
 }
 const dirty=changedDNS(),busy=dnsReport?.Testing;
 $('dnsTest').disabled=writing||dirty||busy||kv.CORE!=='running'||!dnsReport;
 text('dnsTest',busy?'测速中…':'重新测速');
 const link=kv.DIRECT_IFACE||'';
 const net=/^wlan/.test(link)?'Wi-Fi':/^(rmnet|ccmni|wwan|pdp)/.test(link)?(kv.SIM_SLOT?'SIM '+kv.SIM_SLOT:'移动数据'):link||'未连接';
 text('dnsNet',net+' · '+(dnsReport?.SaveError?'记忆保存失败':dnsReport?.Remembered?'已读取网络记忆':dnsReport?.Persistent?'独立网络记忆':'当前会话'));
 text('dnsState',dirty?'上方数据为已生效配置，保存后再测速。':kv.CORE!=='running'?'核心待机，可先保存配置。':!dnsReport?'等待核心返回测速结果':busy?'正在测试已启用的地址…':dnsReport.LastProbe?'上次测速 '+new Date(dnsReport.LastProbe*1000).toLocaleTimeString('zh-CN',{hour12:false})+' · 成功率包含测速和实际查询':'暂无测速结果');
}
const openedDNS=new Set();
function initDNS(){
 for(const g of dnsGroups){
  const card=label('div','','card dnsGroup');card.id=g.pool;
  card.innerHTML='<div class="line"><i class="tile">'+icon(g.icon)+'</i><strong>'+g.title+'</strong></div>'+
   '<div class="segments" role="group" aria-label="'+g.title+'"><button data-auto="1">自动选优</button><button data-auto="0">手动指定</button></div>'+
   '<small id="'+g.pool+'Note"></small><div id="'+g.pool+'List"></div>'+
   '<details><summary>选择服务商预设</summary><div class="presets"></div></details>'+
   '<label>已选地址与自定义 DNS<input id="'+g.key+'" spellcheck="false" autocomplete="off" placeholder="IP:端口，多个用逗号分隔"></label>';
  $('dnsGroups').append(card);
  for(const b of card.querySelectorAll('[data-auto]'))b.onclick=()=>{dnsModes[g.mode]=b.dataset.auto;editing=true;dnsView()};
  const list=card.querySelector('.presets');
  for(const [name,...ips] of g.providers){
   list.append(label('small',name));
   for(const ip of ips){
    const b=label('button',ip);b.dataset.address=ip+':53';
    b.onclick=()=>{
     const a=b.dataset.address,prev=addresses(g);
     $(g.key).value=(prev.includes(a)?prev.filter(v=>v!==a):[...prev,a]).join(',');
     editing=true;dnsView();
    };
    list.append(b);
   }
  }
  $(g.key).addEventListener('input',dnsView);
 }
}
async function readDNS(){
 if(document.hidden||page!=='prefs'||readingDNS||writing)return;
 clearTimeout(dnsTimer);
 if(kv.CORE!=='running'){dnsReport=null;dnsView();return}
 readingDNS=true;
 try{
  const data=JSON.parse(await run('dns-status'));
  if(!data.Direct||!data.Tunnel)throw Error('尚未启动 DNS 管理');
  dnsReport=data;
  if(dnsTest&&!data.Testing){dnsTest=false;toast('DNS 测速完成')}
 }catch{dnsReport=null;dnsTest=false}
 finally{
  readingDNS=false;
  if(page==='prefs'&&!document.hidden){
   dnsView();
   dnsTimer=setTimeout(readDNS,dnsReport?.Testing?650:6000);
  }
 }
}
$('dnsTest').onclick=async()=>{
 if(writing||dnsTest||readingDNS||changedDNS())return;
 $('dnsTest').disabled=true;
 try{await run('dns-test');dnsTest=true}
 catch(e){toast(e.message)}
 await readDNS();
};
initDNS();


const fields=['CN_DNS','PROXY_DNS','CUSTOM_DIRECT_DOMAINS','CUSTOM_PROXY_DOMAINS'];
fields.forEach(k=>$(k).oninput=()=>editing=true);
const modes=[...document.querySelectorAll('[data-mode]')];
let sample=null,lastFull=0,sampling=false,revision=0;
function volume(n){
 let u=0;
 while(n>=1024&&u<4){n/=1024;u++}
 return n.toFixed(n>=100||!u?0:1)+' '+['B','KB','MB','GB','TB'][u];
}
function telemetry(){
 const live=kv.CORE==='running'&&!!stats.pid,now=performance.now();
 const elapsed=sample?(now-sample.at)/1000:0;
 const same=live&&sample?.pid===stats.pid&&elapsed>=.4&&elapsed<8;
 for(const kind of ['direct','proxy']){
  const n=stats[kind+'_bytes'],old=sample?.[kind+'_bytes'];
  text(kind+'Rate',same&&n>=old?volume((n-old)/elapsed)+'/s':'—');
  text(kind+'Total',live?'累计 '+volume(n):kv.CORE==='running'?'状态不可用':'核心待机');
 }
 if(!live||!sample||sample.pid!==stats.pid||elapsed>=.4)sample=live?{pid:stats.pid,at:now,direct_bytes:stats.direct_bytes,proxy_bytes:stats.proxy_bytes}:null;
 const t=stats.uptime||0;
 text('uptime',live?[Math.floor(t/3600),Math.floor(t/60)%60,t%60].map(x=>String(x).padStart(2,'0')).join(':'):'—');
 text('memory',live&&stats.rss?volume(stats.rss):'—');
 text('cacheSize',live?count(stats.cache_size)+' 条':'—');
 const udp=live&&stats.udp;
 const pair=(a,b)=>count(a)+' / '+count(b);
 text('udpLive',udp?count(udp.active):'—');
 text('udpFamily',udp?pair(udp.active-udp.v6,udp.v6):'—');
 text('udpPackets',udp?pair(udp.sent,udp.received):'—');
 text('udpRecovered',udp?count(udp.recovered):'—');
 text('udpExpired',udp?count(udp.expired):'—');
 text('udpFaults',udp?pair(udp.dropped,udp.errors):'—');
 const compat=kv.QUIC_COMPAT==='1';
 if(!writing)$('quicCompat').checked=compat;
 text('quicState',!compat?'已关闭 · 保留 QUIC':kv.QUIC_ACTIVE==='1'?'已生效 · Chrome 优先使用 TCP':'已开启 · 尚未生效');
 for(const id of ['flush','resetStats','erase'])$(id).disabled=!live||writing;
 $('logging').checked=live?stats.logging!==false:kv.ACCESS_LOG!=='0';
 $('logging').disabled=writing||!kv.MODE;
}
async function tick(){
 if(document.hidden||loading||writing||sampling)return;
 if(page==='prefs'&&Date.now()-lastFull>15000&&!editing)return refresh();
 if(!['home','log'].includes(page))return;
 if(Date.now()-lastFull>9500)return refresh();
 if(kv.CORE!=='running'||(page==='log'&&kv.ACCESS_LOG==='0'))return;
 sampling=true;
 const token=lastFull,requested=page,epoch=revision;
 try{
  const next=JSON.parse(await run(requested==='log'?'records':'sample'));
  if(document.hidden||page!==requested||writing||loading||lastFull!==token||epoch!==revision)return;
  if(!next.pid||(stats.pid&&next.pid!==stats.pid))return refresh();
  stats=next;render();
 }catch{sample=null;await refresh()}finally{sampling=false}
}
async function maintain(op,msg){
 if(writing)return;
 revision++;writing=true;controls();
 try{await run(op);if(op==='reset-stats')sample=null;if(op==='reload-geo')await pollGeo();toast(msg)}
 catch(e){toast(e.message)}
 finally{writing=false;controls();await refresh()}
}
$('flush').onclick=()=>maintain('clear-cache','DNS 映射已清空');
$('erase').onclick=()=>maintain('clear-logs','访问记录已清空');
$('resetStats').onclick=()=>maintain('reset-stats','流量、命中和 UDP 统计已重置');
$('quicCompat').onchange=()=>save({QUIC_COMPAT:$('quicCompat').checked?'1':'0'});
$('logging').onchange=()=>save({ACCESS_LOG:$('logging').checked?'1':'0'});
$('reloadGeo').onclick=()=>maintain('reload-geo','本地规则已重新加载');
function controls(){
 for(const e of [...modes,$('quicCompat'),$('logging'),$('toggle'),$('save'),$('saveDNS'),$('clear')])e.disabled=writing||!kv.MODE;
}
function render(){
 const enabled=kv.ENABLED==='1',connected=kv.VPN_TABLE&&kv.VPN_TABLE!=='disconnected',global=kv.MODE==='global';
 const active=enabled&&connected&&kv.DAEMON==='running'&&(global||kv.CORE==='running');
 const physical=kv.DIRECT_TABLE&&kv.DIRECT_TABLE!=='none';
 const title=!enabled?'已停用':kv.DAEMON!=='running'?'守护进程未运行':!connected?'等待连接':!global&&!physical?'等待默认网络':!active?'核心未就绪':global?'全局模式':'分流运行中';
 text('health',title);$('hero').classList.toggle('active',!!active);
 text('detail',active?(global?'使用官方隧道':'大陆直连 · 其他走隧道'):!enabled?'已停止接管流量':!connected?'连接 Cloudflare One 后自动生效':!physical?'出口切换中，暂停直连':'请查看守护进程日志');
 $('toggle').setAttribute('aria-checked',String(enabled));
 modes.forEach(e=>e.setAttribute('aria-pressed',String(kv.MODE===e.dataset.mode)));
 text('version',kv.VERSION||'v0.5.1');
 $('iface').parentElement.querySelector('i').innerHTML=icon(/^rmnet|^ccmni/.test(kv.DIRECT_IFACE)?'cell':'wifi');
 text('iface',kv.DIRECT_IFACE||'—');text('direct',physical?'路由表 '+kv.DIRECT_TABLE:'未识别默认网络');
 const mobile=/^(rmnet|ccmni|pdp|wwan)/.test(kv.DIRECT_IFACE);
 text('linkType',!physical?'等待网络':/^wlan/.test(kv.DIRECT_IFACE)?'Wi-Fi':mobile?(kv.RADIO||'移动数据'):'有线网络');
 text('simName',kv.SIM_SLOT?'默认 SIM '+kv.SIM_SLOT+' · '+(kv.CARRIER||'未知运营商'):'默认数据卡未知');
 text('tun',connected?(kv.VPN_IFACE||'tun0'):'—');text('vpn',connected?'路由表 '+kv.VPN_TABLE:'未接管');
 const d=stats.direct_conns||0,p=stats.proxy_conns||0;
 text('dc',stats.pid?count(d):'—');text('pc',stats.pid?count(p):'—');
 text('dnsNum',stats.pid?count(stats.dns_direct_hits)+' / '+count(stats.dns_proxy_hits):'—');
 $('bar').classList.toggle('empty',!(d+p));$('bar').firstElementChild.style.width=(100*d/(d+p||1))+'%';
 text('foot',(kv.CORE==='running'?'核心 '+(kv.CORE_VERSION||'运行中'):'核心待机')+'  ·  '+(kv.DAEMON==='running'?'守护进程运行中':'守护进程未运行')+'  ·  '+new Date().toLocaleTimeString('zh-CN',{hour12:false}));
 if(!editing)fields.forEach(k=>{if(document.activeElement!==$(k))$(k).value=kv[k]||''});
 if(!editing)for(const g of dnsGroups)dnsModes[g.mode]=kv[g.mode]||'0';
 if(page==='prefs')dnsView();
 controls();telemetry();
 const box=$('traffic');box.replaceChildren();
 if(stats.logging===false||kv.ACCESS_LOG==='0'){box.textContent='访问记录已关闭';return}
 if(page!=='log')return;
 if(kv.CORE==='running'&&!stats.pid){box.textContent='暂时无法连接核心管理接口';return}
 for(const row of (stats.recent_logs||[]).slice(0,20)){
  const item=label('div','','logItem'),line=label('div','','line'),direct=row.action==='DIRECT';
  line.append(label('strong',row.domain||row.target),label('span',direct?'直连':'隧道',direct?'tag ok':'tag new'));
  item.append(line,label('small',[row.time,row.proto,row.target,row.reason].join(' · ')));
  box.append(item);
 }
 if(!box.childElementCount)box.textContent=global?'全局模式下不记录分流命中':'暂无连接记录';
}
async function refresh(manual=false){
 if(loading||writing)return;
 loading=true;
 try{
  const requested=page,epoch=revision;
  const [head,tail='']=(await run(page==='log'?'status':'summary')).split('---CORE_JSON---\n');
  const [json,rest='']=tail.split(/^---RULES_V4---$/m),[rules,logs='']=rest.split(/^---LOGS---$/m);
  const next={};for(const line of head.split('\n')){const i=line.indexOf('=');if(i>0)next[line.slice(0,i)]=line.slice(i+1).trim()}
  if(!next.MODE)throw Error('未能读取模块状态');
  if(writing)return;
  if(document.hidden)return;
  if(requested!==page||epoch!==revision){setTimeout(()=>refresh(),0);return}
  let report;
  try{report=JSON.parse(json.trim())}catch{report={}}
  if(next.CORE==='running'&&!report.pid){
   try{report=JSON.parse(await run(requested==='log'?'records':'sample'))}catch{report={}}
   if(epoch!==revision||requested!==page||document.hidden)return;
  }
  lastFull=Date.now();kv=next;stats=report;
  if(page==='db'&&progressState.Files&&!job)renderDB(progressState,geoBusy);
  text('rules',rules.trim()||'暂无策略');text('daemonLogs',logs.trim()||'暂无日志');render();
  if(page==='prefs')readDNS();
  if(manual)toast('状态已刷新');
 }catch(e){if(!kv.MODE){text('health','无法读取状态');text('detail',e.message)}if(manual)toast(e.message)}
 finally{loading=false}
}
async function save(changes){
 if(writing||!kv.MODE)return;
 revision++;writing=true;controls();
 try{
  // Values are validated against a restricted alphabet, never interpolated from logs.
  const edits=Object.entries(changes).map(([key,value])=>{
   if(![...fields,'MODE','ENABLED','QUIC_COMPAT','ACCESS_LOG','AUTO_DIRECT','AUTO_PROXY'].includes(key)||!/^[a-zA-Z0-9.,:_\[\] -]*$/.test(value))throw Error('配置含不支持的字符');
   return "-e 's|^"+key+"=.*|"+key+'="'+value+'"|' + "'";
  });
  if(Object.values(changes).some(v=>v.length>8192))throw Error('单项配置不能超过 8192 个字符');
  if(changes.CN_DNS){
   const c=changes;
   await exec("/data/adb/modules/warp_split/bin/warp-split-core -ctl validate -cn-dns '"+c.CN_DNS+"' -proxy-dns '"+c.PROXY_DNS+"' -custom-direct '"+c.CUSTOM_DIRECT_DOMAINS+"' -custom-proxy '"+c.CUSTOM_PROXY_DOMAINS+"'");
  }
  const add=['QUIC_COMPAT','ACCESS_LOG','AUTO_DIRECT','AUTO_PROXY'].filter(k=>changes[k]!==undefined)
    .map(k=>"grep -q '^"+k+"=' \"$t\" || printf '\\n"+k+"="+changes[k]+"\\n' >> \"$t\"; ").join('');
  await exec('set -e; umask 077; f='+conf+'; t=$(mktemp "$f.XXXXXX"); sed '+edits.join(' ')+' "$f" > "$t"; '+add+'mv "$t" "$f"; /system/bin/sh '+script+' reload');
  if(changes.CN_DNS)editing=false;
  toast(changes.ACCESS_LOG==='0'?'已关闭记录并清除历史':kv.CORE!=='running'&&changes.CN_DNS?'已保存，下次启动核心时生效':'配置已应用');
 }catch(e){toast(e.message)}
 finally{writing=false;controls();await refresh()}
}
$('refresh').onclick=()=>refresh(true);
$('toggle').onclick=()=>save({ENABLED:kv.ENABLED==='1'?'0':'1'});
$('clear').onclick=()=>save({ENABLED:'0'});
modes.forEach(el=>el.onclick=()=>{if(el.dataset.mode!==kv.MODE)save({MODE:el.dataset.mode})});
$('saveDNS').onclick=$('save').onclick=()=>{
 const out={...dnsModes};
 for(const k of fields){
  const dns=k.endsWith('_DNS'),items=$(k).value.split(/[,\s]+/).filter(Boolean);
  const valid=dns?/^[0-9A-Fa-f.:\[\]]+$/:/^[a-zA-Z0-9.:_-]+$/;
  if((dns&&!items.length)||items.some(x=>!valid.test(x)))return toast(dns?'请检查 DNS 地址':'请检查域名格式');
  out[k]=items.join(dns?',':' ');
 }
 save(out);
};
let job=null,polling=false,checkedOnce=false,progressState={};
function renderDB(p,busy){
 const names={'geoip.dat':'GeoIP','geosite.dat':'GeoSite'};
 const cards=$('dbCards');
 for(const [i,name] of Object.keys(names).entries()){
  const e=(p.Files||[]).find(x=>x.Name===name),k=names[name].toUpperCase();
  if(!cards.children[i]){
   const card=label('div','','card dbcard');
   card.innerHTML='<div class="line"><i class="tile">'+icon(i?'globe':'db')+'</i><strong>'+names[name]+'</strong><span class="tag"></span></div>';
   for(const title of ['最新发布','本地文件','已加载规则']){
    const row=label('div','','line');row.append(label('small',title),label('span','—'));card.append(row);
   }
   cards.append(card);
  }
  const card=cards.children[i],tag=card.querySelector('.tag');
  tag.className='tag '+(e?(e.Current?'ok':'new'):'');
  tag.textContent=e?(e.Current?'已是最新':'可更新'):'待检查';
  card.children[1].lastChild.textContent=e?fmt(e.Latest):'—';
  card.children[2].lastChild.textContent=(e?.Current?fmt(e.Latest):fmt(Number(kv[k+'_MTIME'])*1000))+' · '+size(e?.Current?e.Size:kv[k+'_SIZE']);
  const n=i?stats.geosite_count:stats.geoip_count;
  card.children[3].lastChild.textContent=n?count(n)+' 条':'核心待机';
 }
 const phase=p.Phase||'';
 const labels={checking:'正在检查版本',available:'发现规则更新',current:'规则库已是最新',updated:'更新完成',downloading:'正在下载 '+(names[p.File]||''),verifying:'正在校验 '+(names[p.File]||''),error:'检查或更新失败'};
 const pct=Math.min(100,Math.floor((p.Done||0)*100/(p.Total||1)));
 const show=busy||phase==='updated';
 $('progress').hidden=!show;
 if(p.Total)$('progress').value=pct;else $('progress').removeAttribute('value');
 text('percent',show&&p.Total?pct+'%':'');
 text('phase',busy&&phase==='updated'?'正在重载规则':labels[phase]||'尚未检查');
 text('bytes',p.Message||(phase==='available'?'待下载 '+size(p.Total):phase==='current'?'内容一致，无需下载':show&&p.Total?size(p.Done)+' / '+size(p.Total):''));
 text('lastCheck',p.Checked?'检查时间  '+fmt(p.Checked,true):'');
 $('check').disabled=busy;$('update').disabled=busy||phase==='current'||phase==='updated';
 $('update').textContent=busy?'处理中…':(phase==='current'||phase==='updated')?'已是最新':'更新规则库';
}
async function pollGeo(){
 if(polling)return;
 polling=true;
 try{
  const [lock,raw,warning]=(await run('geo-status')).split('\n');
  const p=JSON.parse(raw||'{}'),busy=lock==='BUSY';
  if(job&&!busy&&p.Checked===job.prev&&Date.now()-job.start<3500)return;
  if(job&&!busy&&p.Checked===job.prev){p.Phase='error';p.Message='任务未启动，请检查模块日志'}
  if(!busy&&['downloading','checking','verifying'].includes(p.Phase)){
   p.Phase='error';p.Message='上次任务中断，请重新检查';
  }
  if(!busy&&warning)p.Message=warning;
  if(busy&&!p.Files)p.Files=progressState.Files;
  $('reloadGeo').hidden=!warning||kv.CORE!=='running';
  progressState=p;geoBusy=busy;renderDB(p,busy);
  if(!busy&&job){
   const action=job.action;job=null;
   if(p.Phase==='error'||warning)toast(p.Message||'更新失败');
   else if(p.Phase==='updated'){toast('更新完成 · 已更新 '+p.Changed+' 个规则库');refresh()}
   else if(action!=='auto')toast(p.Phase==='current'?'已是最新，未重复下载':'发现可用更新');
  }
  if(busy&&!job)job={action:'resume',prev:null,start:Date.now()};
 }catch(e){job=null;geoBusy=false;renderDB({Phase:'error',Message:e.message},false)}
 finally{polling=false}
}
async function startGeo(action){
 if(geoBusy||job)return;
 job={action,prev:progressState.Checked,start:Date.now()};geoBusy=true;
 renderDB({...progressState,Phase:'checking',Message:'',Total:0},true);
 try{await run('geo-start '+(action==='update'?'update':'check'))}
 catch(e){job=null;geoBusy=false;renderDB({Phase:'error',Message:e.message},false)}
}
$('check').onclick=()=>startGeo('check');
$('update').onclick=()=>startGeo('update');
const positions=new Map();
let switchId=0;
for(const button of document.querySelectorAll('nav button')){
 button.onclick=async()=>{
  if(page===button.dataset.page){main.scrollTop=0;return}
  positions.set(page,main.scrollTop);
  const id=++switchId;
  page=button.dataset.page;
  for(const s of document.querySelectorAll('main>section'))s.hidden=s.id!==page;
  document.querySelector('nav [aria-current]')?.removeAttribute('aria-current');
  button.setAttribute('aria-current','page');
  main.scrollTop=positions.get(page)||0;
  if(page!=='log'){$('traffic').replaceChildren();delete stats.recent_logs}
  // Paint the destination and indicator before invoking the native bridge.
  await new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done)));
  if(id!==switchId||document.hidden)return;
  if(page==='prefs'){dnsView();if(kv.MODE&&Date.now()-lastFull<=5000)readDNS()}
  if(page==='log'||!kv.MODE||Date.now()-lastFull>5000)refresh();
  if(page==='db'){
   await pollGeo();
   if(!checkedOnce&&!geoBusy&&(!progressState.Checked||Date.now()-Date.parse(progressState.Checked)>21600000))startGeo('auto');
   checkedOnce=true;
  }
 };
}
setInterval(()=>{if(!document.hidden&&(job||geoBusy))pollGeo()},500);
setInterval(tick,2000);
document.addEventListener('visibilitychange',()=>{sample=null;if(document.hidden){$('traffic').replaceChildren();delete stats.recent_logs}else{refresh();if(page==='db'||job)pollGeo()}});
refresh();
