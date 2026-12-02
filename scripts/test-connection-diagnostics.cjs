// Local DOM regression for connection diagnostics; fixtures never exercise a peer.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {chromium}=require(process.env.PAIRSHELL_PLAYWRIGHT||'playwright');
const assets=path.resolve(__dirname,'../internal/uiassets');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PAIRSHELL_CHROMIUM});
 try{
  const page=await browser.newPage({viewport:{width:1440,height:900}}),errors=[],writes=[];let reads=0,failRead=false;
  page.setDefaultTimeout(10000);page.on('pageerror',error=>errors.push(error.message));
  await page.addInitScript(()=>{
   window.copied=[];window.copyFails=false;
   Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{if(window.copyFails)throw Error('denied');window.copied.push(text);}},configurable:true});
   document.execCommand=()=>false;
  });
  const started='2026-11-29T12:00:00Z';
  const run={id:'diag-fixture',started,mode:'auto',role:'merchant',state:'connected',os:'windows',arch:'amd64',go_version:'go1.27.4',events:[{at:started,stage:'transport.tailcat.start',backend:'tailcat',mode:'auto',message:'开始 tailcat 建链'},{at:'2026-11-29T12:00:02Z',stage:'transport.tailcat.failed',backend:'tailcat',mode:'auto',message:'建链失败',error:'fixture unavailable',details:{error_code:'tailcat_unavailable'}},{at:'2026-11-29T12:00:03Z',stage:'transport.fallback.start',backend:'webrtc',mode:'auto',message:'回退 WebRTC'},{at:'2026-11-29T12:00:04Z',stage:'transport.connected',backend:'webrtc',mode:'auto',message:'已建立连接'}],samples:[{at:'2026-11-29T12:00:05Z',selected:'relay',rtt_ms:222,direct:{available:false,rtt_ms:0,timeouts:3},relay:{available:true,rtt_ms:222,timeouts:0}}],issues:[]};
  let snapshot={mode:'auto',runs:[run]};
  await page.route('http://127.0.0.1:41236/**',async route=>{
   const req=route.request(),url=new URL(req.url()),name=url.pathname.slice(1);
   if(name==='diagnostics'&&req.method()==='GET'){reads++;return failRead?route.fulfill({status:503,body:'fixture unavailable'}):route.fulfill({json:snapshot});}
   if(name==='diagnostics/mode'){const body=req.postDataJSON();writes.push({name,body});snapshot.mode=body.mode;return route.fulfill({json:{}});}
   if(name==='diagnostics/note'){const body=req.postDataJSON();writes.push({name,body});run.issues.push({at:'2026-11-29T12:01:00Z',note:body.note});return route.fulfill({json:{}});}
   if(name==='')return route.fulfill({contentType:'text/html',body:'<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/ui.css"><link rel="stylesheet" href="/diagnostics.css"></head><body><header class="appbar"><span>已连接</span><button id="route-status">中继 · 222.0 ms · 高延迟</button></header><script src="/diagnostics.js"></script></body></html>'});
   if(['ui.css','diagnostics.css','diagnostics.js'].includes(name))return route.fulfill({path:path.join(assets,name),contentType:name.endsWith('.js')?'application/javascript':'text/css'});
   return route.fulfill({status:404,body:'missing fixture route'});
  });
  await page.goto('http://127.0.0.1:41236/#token=fixture');
  await page.waitForTimeout(150);assert.equal(reads,0,'closed dialog must not poll');
  await page.locator('#route-status').click();
  await page.locator('.diag-matrix tbody tr').last().waitFor();
  await page.waitForFunction(()=>document.querySelector('[data-diag="raw"]').textContent.includes('diag-fixture'));
  assert.equal(await page.locator('.diag-matrix tbody tr').count(),7);
  assert.equal(await page.locator('[data-diag="matrix"] .diag-untested').count(),6);
  assert.match(await page.locator('[data-diag="summary"]').textContent(),/webrtc \/ 中继/);
  assert.match(await page.locator('[data-diag="summary"]').textContent(),/4\.00 s/);
  assert.match(await page.locator('[data-diag="stats"]').textContent(),/222\.0 ms/);
  assert.match(await page.locator('[data-diag="next-step"]').textContent(),/tailcat_unavailable.*DERP.*222\.0 ms/);
  assert.match(await page.locator('[data-diag="mode-help"]').textContent(),/测试完成后恢复/);
  if(process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT)await page.screenshot({path:process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT.replace('.png','-top.png'),fullPage:true});
  await page.locator('[data-diag="mode"]').selectOption('turn-tls');
  await page.locator('[data-diag="apply"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="feedback"]').textContent.includes('已应用'));
  assert.deepEqual(writes[0],{name:'diagnostics/mode',body:{mode:'turn-tls'}});
  assert.equal(run.mode,'auto','test preference must not mutate active run');
  await page.locator('[data-diag="note"]').fill('<img src=x onerror=alert(1)> 公网延迟较高，跟进 TURN 区域。');
  await page.locator('[data-diag="save-note"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="issues"]').textContent.includes('公网延迟'));
  assert.equal(await page.locator('[data-diag="issues"] img').count(),0,'notes must render as text');
  await page.locator('[data-diag="copy-all"]').click();
  const copied=await page.evaluate(()=>window.copied[0]);assert.equal(JSON.parse(copied).runs[0].issues.length,1);
  await page.evaluate(()=>window.copyFails=true);
  await page.locator('[data-diag="copy-run"]').click();
  assert.equal(await page.locator('[data-diag="manual"]').isVisible(),true);
  assert.equal(JSON.parse(await page.locator('[data-diag="manual-text"]').inputValue()).run.id,'diag-fixture');
  await page.locator('[data-diag="raw"]').evaluate(node=>node.parentElement.open=true);
  if(process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT)await page.screenshot({path:process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT,fullPage:true});
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('dialog').isVisible(),false);
  assert.equal(await page.locator('#route-status').evaluate(node=>node===document.activeElement),true);
  const stopped=reads;await page.waitForTimeout(2200);assert.equal(reads,stopped,'polling must stop after closing');
  await page.setViewportSize({width:375,height:812});
  await page.locator('#route-status').click();
  await page.waitForFunction(()=>document.querySelector('dialog').open);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'page must fit mobile width');
  const bounds=await page.locator('dialog').boundingBox();assert(bounds.width<=375&&bounds.x>=0);
  if(process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT)await page.screenshot({path:process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT.replace('.png','-mobile.png'),fullPage:true});
  const negotiated={...run,id:'diag-peer-requested',mode:'auto',state:'canceled',ended:'2026-11-29T12:02:00Z',events:[{at:started,stage:'diagnostic.negotiated',mode:'turn-udp',details:{requested_mode:'auto',negotiated_mode:'turn-udp'}},{at:'2026-11-29T12:00:04Z',stage:'ssh.connected',backend:'webrtc',mode:'turn-udp',message:'SSH authenticated'}]};
  snapshot.runs=[negotiated,run];
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="matrix"]').textContent.includes('成功 · 已结束'));
  const udpRow=page.locator('[data-diag="matrix"] tr').nth(4);
  assert.match(await udpRow.textContent(),/成功 · 已结束/,'a completed peer-requested scheme belongs in its negotiated group');
  await page.locator('[data-diag="run"]').selectOption('diag-peer-requested');
  assert.match(await page.locator('[data-diag="meta"]').textContent(),/本机选择.*自动.*协商方案 TURN · UDP/);
  assert.match(await page.locator('[data-diag="ledger"]').textContent(),/negotiated_mode/);
  run.events.push({at:'2026-11-29T12:00:06Z',stage:'network.netcheck.result',backend:'tailcat',mode:'auto',role:'merchant',details:{udp:true,independent_socket:true}});
  snapshot.runs=[run,negotiated];
  await page.locator('[data-diag="refresh"]').click();
  await page.locator('[data-diag="run"]').selectOption('diag-fixture');
  assert.match(await page.locator('[data-diag="summary"]').textContent(),/webrtc \/ 中继/,'late independent tailcat check must not relabel successful WebRTC fallback');
  const networkRun={...run,id:'diag-network',mode:'tailcat',role:'merchant',events:[
   {at:started,stage:'network.netcheck.start',backend:'tailcat',mode:'tailcat',role:'merchant',message:'独立网络检查开始'},
   {at:'2026-11-29T12:00:01Z',stage:'network.netcheck.result',backend:'tailcat',mode:'tailcat',role:'merchant',details:{udp:true,ipv4:true,ipv4_can_send:true,ipv6:null,ipv6_can_send:null,mapping_varies_by_dest_ip:true,upnp:null,pmp:false,pcp:true,global_v4:'203.0.113.10:54321',global_v6:null,preferred_derp:1,independent_socket:true}},
   {at:'2026-11-29T12:00:01Z',stage:'network.netcheck.result',backend:'tailcat',mode:'tailcat',role:'customer',peer:true,details:{udp:false,ipv4:false,ipv4_can_send:true,ipv6:false,ipv6_can_send:false,mapping_varies_by_dest_ip:null,upnp:false,pmp:null,pcp:null,global_v4:'203.0.113.20:41641',global_v6:'<img src=x onerror=alert(1)>',preferred_derp:1,independent_socket:true}},
   {at:'2026-11-29T12:00:02Z',stage:'network.observation.coverage',backend:'tailcat',mode:'tailcat',role:'merchant',message:'已启用端点与打洞过程观察',details:{kind:'discovery_debug'}},
   {at:'2026-11-29T12:00:02Z',stage:'network.discovery.endpoints',backend:'tailcat',mode:'tailcat',role:'merchant',message:'端点记录',details:{kind:'endpoints',endpoint_count:2}},
   {at:'2026-11-29T12:00:02Z',stage:'network.discovery.udp_ping',backend:'tailcat',mode:'tailcat',role:'customer',peer:true,message:'UDP 探测发送',details:{kind:'udp_ping'}},
   {at:'2026-11-29T12:00:03Z',stage:'network.discovery.udp_pong',backend:'tailcat',mode:'tailcat',role:'customer',peer:true,message:'UDP 探测响应',details:{kind:'udp_pong'}},
   {at:'2026-11-29T12:00:04Z',stage:'ssh.connected',backend:'tailcat',mode:'tailcat',role:'merchant',message:'SSH 已核验'},
   {at:'2026-11-29T12:00:05Z',stage:'network.probe',backend:'tailcat',mode:'tailcat',role:'merchant',details:{probe_path:'relay',derp_region_id:1,derp_region_code:'fixture',rtt_ms:222,path_evidence:'probe_response',actual_path_confirmed:false,probe_first_response:true}},
   {at:'2026-11-29T12:00:06Z',stage:'network.path.status',backend:'tailcat',mode:'tailcat',role:'customer',peer:true,details:{cur_addr:'203.0.113.10:54321',relay:'fixture-1',rx_bytes:2048,tx_bytes:1024,last_handshake:'2026-11-29T12:00:04Z',path_evidence:'server_status'}}
  ]};
  snapshot.runs=[networkRun,negotiated,run];
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="run"]').options.length===3);
  await page.locator('[data-diag="run"]').selectOption('diag-network');
  const merchantNetwork=page.locator('.diag-network-card[data-role="merchant"]'),customerNetwork=page.locator('.diag-network-card[data-role="customer"]');
  assert.match(await merchantNetwork.textContent(),/收到（独立探测）.*响应 未知 \/ 可发送 未知/);
  assert.match(await customerNetwork.textContent(),/未收到（独立探测）.*对端已认证上报|对端已认证上报.*未收到（独立探测）/);
  assert.match(await merchantNetwork.textContent(),/中继.*非业务路径证明/);
  assert.match(await customerNetwork.textContent(),/直连（隧道状态）/);
  assert.match(await page.locator('[data-diag="summary"]').textContent(),/tailcat \/ 直连（隧道状态）/,'server status must outrank relay probe');
  assert.match(await page.locator('[data-diag="network-evidence"]').textContent(),/隧道状态已确认直连/);
  assert.doesNotMatch(await page.locator('[data-diag="network-evidence"]').textContent(),/原因仍未确定/);
  assert.equal(await customerNetwork.locator('img').count(),0,'endpoint text must be escaped');
  await page.locator('[data-diag="role-filter"]').selectOption('customer');
  assert.doesNotMatch(await page.locator('[data-diag="ledger"]').textContent(),/协助端/);
  assert.match(await page.locator('[data-diag="raw"]').textContent(),/merchant/,'filter must not drop raw telemetry');
  await page.locator('[data-diag="role-filter"]').selectOption('all');
  assert.match(await page.locator('[data-diag="ledger"]').textContent(),/协助端/);
  if(process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT){
   await page.setViewportSize({width:1440,height:900});
   await page.locator('.diag-network').evaluate(node=>{const scroll=node.closest('.diag-content');scroll.scrollTop+=node.getBoundingClientRect().top-scroll.getBoundingClientRect().top;});
   await page.screenshot({path:process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT.replace('.png','-network.png'),fullPage:true});
   await page.setViewportSize({width:375,height:812});
   await merchantNetwork.scrollIntoViewIfNeeded();
   await page.screenshot({path:process.env.PAIRSHELL_DIAGNOSTICS_SCREENSHOT.replace('.png','-network-mobile.png'),fullPage:true});
  }
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'network cards must fit mobile width');
  networkRun.events=networkRun.events.filter(event=>event.role==='merchant');
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('.diag-network-card[data-role="customer"]').textContent.includes('等待上报'));
  assert.match(await customerNetwork.textContent(),/尚未收到该端遥测，不能据此判断网络被阻断/);
  networkRun.events.push({at:'2026-11-29T12:00:07Z',stage:'network.netcheck.result',role:'customer',peer:true,backend:'tailcat',mode:'tailcat',details:{udp:true,independent_socket:true,mapping_varies_by_dest_ip:null}});
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>document.querySelector('[data-diag="network-evidence"]').textContent.includes('原因仍未确定'));
  assert.match(await page.locator('[data-diag="network-evidence"]').textContent(),/不能仅凭此认定对称 NAT/);
  assert.match(await page.locator('[data-diag="network-evidence"]').textContent(),/不能由缺少日志推断未交换端点/);
  networkRun.network_events=networkRun.events.filter(event=>event.stage.startsWith('network.'));
  networkRun.events=networkRun.events.filter(event=>!event.stage.startsWith('network.'));
  networkRun.events_dropped=256;networkRun.samples_dropped=32;networkRun.issues_dropped=1;
  await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>!document.querySelector('[data-diag="retention"]').hidden);
  assert.match(await merchantNetwork.textContent(),/收到（独立探测）/,'retained network summary must preserve critical UDP evidence');
  assert.match(await customerNetwork.textContent(),/收到（独立探测）/);
  assert.match(await page.locator('[data-diag="retention"]').textContent(),/256.*32.*1/);
  assert.match(await page.locator('[data-diag="raw"]').textContent(),/network_events/);

  failRead=true;await page.locator('[data-diag="refresh"]').click();
  await page.waitForFunction(()=>!document.querySelector('[data-diag="error"]').hidden);
  assert.match(await page.locator('[data-diag="error"]').textContent(),/读取失败/);
  assert.deepEqual(errors,[]);
  console.log('Connection diagnostics: 7 schemes, actual-run rendering, mode isolation, notes, copy fallback, polling lifecycle, mobile fit and error feedback passed.');
 }finally{await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});
