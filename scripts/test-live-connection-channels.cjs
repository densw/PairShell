// Browser fixtures verify rendering only; live transport integration is tested in Go.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {chromium}=require(process.env.PAIRSHELL_PLAYWRIGHT||'playwright');
const assets=path.resolve(__dirname,'../internal/uiassets');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PAIRSHELL_CHROMIUM});
 try{
  const page=await browser.newPage({viewport:{width:1440,height:1000}}),errors=[],history=[];
  page.on('pageerror',e=>errors.push(e.message));
  const run={id:'live-fixture',role:'merchant',mode:'auto',state:'connected',started:new Date().toISOString(),events:[{stage:'ssh.connected',backend:'tailcat',at:new Date().toISOString()}],samples:[],issues:[],probes:[]};
  const probe=(mode,state,details={})=>({at:new Date().toISOString(),stage:'probe.sample',backend:mode,details:{probe_mode:mode,state,...details}});
  run.probes=[probe('tailcat','connected',{path:'relay',setup_ms:340,rtt_ms:222,rtt_p50_ms:210,rtt_p95_ms:230,echo_mib_s:3.2,samples:8,timeouts:2,rx_bytes:66000,tx_bytes:66000}),probe('webrtc-direct','connecting'),probe('turn-udp','connected',{path:'relay',setup_ms:120,rtt_ms:45.5,rtt_p50_ms:47,rtt_p95_ms:60,echo_mib_s:4,samples:10,timeouts:0}),probe('turn-tcp','unavailable',{error_code:'turn_not_configured'}),probe('turn-tls','error',{error_code:'timeout'}),probe('easytier','unavailable',{error_code:'easytier_unavailable',reason:'<img src=x onerror=alert(1)> Core 未配置'})];
  await page.route('http://127.0.0.1:41237/**',async route=>{
   const name=new URL(route.request().url()).pathname.slice(1);
   if(name==='diagnostics')return route.fulfill({json:{mode:'auto',runs:[run,...history]}});
   if(name==='')return route.fulfill({contentType:'text/html',body:'<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/ui.css"><link rel="stylesheet" href="/diagnostics.css"></head><body><header class="appbar"><span>已连接</span><button id="route-status">中继 · 222.0 ms · 高延迟</button></header><script src="/diagnostics.js"></script></body></html>'});
   if(['ui.css','diagnostics.css','diagnostics.js'].includes(name))return route.fulfill({path:path.join(assets,name),contentType:name.endsWith('.js')?'application/javascript':'text/css'});
   return route.fulfill({status:404});
  });
  await page.goto('http://127.0.0.1:41237/#token=fixture');
  await page.locator('#route-status').click();
  await page.locator('[data-probe-mode="easytier"]').waitFor();
  await page.waitForFunction(()=>document.querySelector('[data-probe-mode="tailcat"]').textContent.includes('222.0 ms'));
  assert.equal(await page.locator('[data-diag="live-channels"] tbody tr').count(),6);
  const tailcat=page.locator('[data-probe-mode="tailcat"]');
  assert.match(await tailcat.textContent(),/222\.0 ms/);
  assert.match(await tailcat.textContent(),/210\.0.*230\.0/);
  assert.match(await tailcat.textContent(),/8 \/ 10/);
  assert.match(await page.locator('[data-diag="live-summary"]').textContent(),/2.*1/);
  assert.match(await page.locator('[data-probe-mode="easytier"]').textContent(),/未配置|不可用/);
  assert.equal(await page.locator('[data-diag="live-channels"] img').count(),0);
  run.events.push({...probe('easytier','unavailable'),stage:'probe.state',backend:'easytier'});
  run.probes[5].details.reason='尚未配置 EasyTier Core 与发现节点';
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-probe-mode="easytier"]').textContent.includes('尚未配置'));
  assert.match(await page.locator('[data-diag="summary"]').textContent(),/tailcat/,'probe events must not relabel the business backend');
  run.probes[4]=probe('turn-tls','error',{samples:0,timeouts:0,attempts:1,error_code:'probe_read_failed'});
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-probe-mode="turn-tls"]').textContent.includes('0 / 1'));
  history.push({...run,id:'old-fixture',state:'ended',ended:new Date().toISOString(),probes:[probe('tailcat','stopped',{rtt_ms:999})]});
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="run"]').options.length===2);
  await page.locator('[data-diag="run"]').selectOption('old-fixture');
  assert.match(await tailcat.textContent(),/222\.0 ms/,'history picker must not replace current live measurements');
  await page.locator('[data-diag="run"]').selectOption('live-fixture');
  const file=process.env.PAIRSHELL_LIVE_SCREENSHOT;
  if(file){
   await page.locator('.diag-content').evaluate(n=>n.scrollTop=0);
   await page.screenshot({path:file,fullPage:true});
   await page.setViewportSize({width:375,height:812});
   await page.locator('.diag-content').evaluate(n=>n.scrollTop=0);
   await page.screenshot({path:file.replace('.png','-mobile.png'),fullPage:true});
   await page.setViewportSize({width:1440,height:1000});
  }
  // Continuous refresh replaces only measured values, never invents availability.
  run.probes[1]=probe('webrtc-direct','connected',{path:'direct',rtt_ms:20,samples:1,timeouts:0});
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-probe-mode="webrtc-direct"]').textContent.includes('20.0 ms'));
  // Stale telemetry may not keep claiming a channel is currently connected.
  run.probes[0].at=new Date(Date.now()-60000).toISOString();
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-probe-mode="tailcat"]').textContent.includes('采样过期'));
  run.ended=new Date().toISOString();run.state='ended';
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="live-status"]').textContent.includes('已结束'));
  assert.doesNotMatch(await page.locator('[data-probe-mode="webrtc-direct"] .diag-badge').textContent(),/已连接/);
  run.probes=[];run.events=run.events.filter(event=>!event.stage.startsWith('probe.'));delete run.ended;run.state='connected';
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="live-status"]').textContent.includes('等待'));
  assert.match(await page.locator('[data-probe-mode="tailcat"]').textContent(),/等待/);
  await page.setViewportSize({width:375,height:812});
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('#route-status').evaluate(n=>document.activeElement===n),true);
  assert.deepEqual(errors,[]);
  console.log('Live channel comparison: six paths, real metrics, unavailable/error states, refresh, stale/ended state, escaping and mobile passed.');
 }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
