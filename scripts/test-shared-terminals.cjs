// Browser regression for the shared-terminal UI; uses an existing browser runtime.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {chromium}=require(process.env.PAIRSHELL_PLAYWRIGHT||'playwright');
const root=path.resolve(__dirname,'../internal/uiassets');
const encode=text=>Buffer.from(text).toString('base64');
const sessionsByPage=new WeakMap();
async function evaluate(page,fn,arg){let cdp=sessionsByPage.get(page);if(!cdp){cdp=await page.context().newCDPSession(page);sessionsByPage.set(page,cdp);}const result=await cdp.send('Runtime.evaluate',{expression:`(${fn})(${arg===undefined?'undefined':JSON.stringify(arg)})`,returnByValue:true,awaitPromise:true});if(result.exceptionDetails)throw Error(result.exceptionDetails.text+JSON.stringify(result.exceptionDetails.exception));return result.result.value;}
const source=(id,text)=>({terminal_id:id,shell:'powershell.exe',cwd:'C:\\fixture\\'+id,state:'RUNNING',cols:80,rows:24,events:[{sequence:1,type:'start',width:80,height:24},{sequence:2,type:'output',data:encode(text+'\r\n')}],cursor:2});
const screenText=async(page,index)=>evaluate(page,index=>{
 const buffer=window.testTerminals[index].buffer.active;let text='';for(let i=0;i<buffer.length;i++)text+=buffer.getLine(i)?.translateToString()+'\n';return text;
},index);
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PAIRSHELL_CHROMIUM});
 try{
  let sessions=[],attempt=1,customerState='ACTIVE';const requests=[],errors=[];
  const context=await browser.newContext({viewport:{width:1280,height:800}});
  context.setDefaultTimeout(10000);
  await context.addInitScript(()=>{
   window.WebSocket=class{static OPEN=1;constructor(){this.readyState=0;setTimeout(()=>{this.readyState=1;this.onopen?.()},0)}send(raw){const value=JSON.parse(raw);if(value.token)setTimeout(()=>this.onmessage?.({data:JSON.stringify({ready:true,attempt_id:value.attempt_id})}),0)}close(){this.readyState=3;this.onclose?.()}};
  });
  await context.route('http://127.0.0.1:41235/**',async route=>{
   const request=route.request(),url=new URL(request.url()),name=url.pathname.slice(1);
   const json=value=>route.fulfill({json:value});
   if(name==='merchant/state')return json({Phase:'active',CanConnect:false,CanEnd:true,AttemptID:attempt});
   if(name==='merchant/settings')return json({});
   if(name==='history')return json([]);
   if(name==='api/bootstrap')return json({token:'fixture'});
   if(name==='api/heartbeat')return json({});
   if(name==='api/session')return json({session:{state:customerState},verification_code:'0123456789abcdef01234567'});
   if(name==='api/tasks'||name==='api/events')return json([]);
   if(name==='api/terminals')return json(sessions);
   if(name==='api/terminal'){
    const terminal=sessions.find(s=>s.terminal_id===url.searchParams.get('terminal_id'));
    const after=Number(url.searchParams.get('after')||0);
    return json(terminal?{events:terminal.events.filter(e=>e.sequence>after),cursor:terminal.cursor,width:80,height:24}:{events:[],cursor:0,width:80,height:24});
   }
   if(name.startsWith('merchant/terminal/')){
    const args=request.postDataJSON();requests.push({name,args});
    if(args.attempt_id!==attempt)return route.fulfill({status:409,body:'stale attempt'});
    const action=name.slice('merchant/terminal/'.length),terminal=sessions.find(s=>s.terminal_id===args.terminal_id);
    if(action==='terminal_list')return json(sessions);
    if(action==='terminal_open'){const value=source('terminal-new3','NEW_SHELL');sessions.push(value);return json(value);}
    if(!terminal)return route.fulfill({status:404,body:'unknown terminal'});
    if(action==='terminal_read')return json({events:terminal.events.filter(e=>e.sequence>args.after),cursor:terminal.cursor,width:80,height:24});
    if(action==='terminal_write'){terminal.events.push({sequence:++terminal.cursor,type:'output',data:encode(args.data)});return json({written:true});}
    if(action==='terminal_close'){terminal.state='CLOSED';terminal.events.push({sequence:++terminal.cursor,type:'end'});return json({closed:true});}
    if(action==='terminal_resize')return json({resized:true});
    return route.fulfill({status:404,body:'unknown operation'});
   }
   let file=path.join(root,name==='merchant'?'merchant.html':name==='customer'?'control.html':name==='app.js'?'control.js':name);
   if(!fs.existsSync(file))return route.fulfill({status:404,body:'missing fixture asset'});
   let body=fs.readFileSync(file);
   if(name==='terminal-assets/xterm.js')body=Buffer.concat([body,Buffer.from('\n{const Original=window.Terminal;window.Terminal=class extends Original{constructor(...args){super(...args);(window.testTerminals ||= []).push(this)}};}')]);
   return route.fulfill({body,contentType:file.endsWith('.js')?'text/javascript':file.endsWith('.css')?'text/css':'text/html'});
  });
  const merchant=await context.newPage();merchant.on('pageerror',error=>errors.push(error.message));
  await merchant.goto('http://127.0.0.1:41235/merchant#token=fixture');
  await merchant.waitForFunction(()=>document.querySelector('.workspace').dataset.stage==='active');
  sessions=[source('terminal-alpha1','AGENT_ALPHA'),source('terminal-beta2','AGENT_BETA')];
  await merchant.getByRole('tab',{name:'终端 pha1'}).waitFor();
  await merchant.waitForFunction(()=>window.testTerminals.length===3);
  await merchant.waitForFunction(()=>window.testTerminals[1].buffer.active.getLine(0)?.translateToString().includes('AGENT_ALPHA'));
  assert.match(await screenText(merchant,1),/AGENT_ALPHA/);
  await merchant.locator('#managed-terminals .shared-terminal-screen:not([hidden]) .xterm-helper-textarea').focus();
  await merchant.keyboard.type('cd alpha');await merchant.keyboard.press('Enter');
  await merchant.waitForFunction(()=>window.testTerminals[1].buffer.active.getLine(1)?.translateToString().includes('cd alpha'));
  await merchant.getByRole('tab',{name:'终端 eta2'}).click();
  await merchant.keyboard.type('whoami');await merchant.keyboard.press('Enter');
  await merchant.waitForFunction(()=>window.testTerminals[2].buffer.active.getLine(1)?.translateToString().includes('whoami'));
  assert.ok(requests.some(r=>r.name.endsWith('terminal_write')&&r.args.terminal_id==='terminal-alpha1'));
  assert.ok(requests.some(r=>r.name.endsWith('terminal_write')&&r.args.terminal_id==='terminal-beta2'));
  assert.doesNotMatch(await screenText(merchant,2),/AGENT_ALPHA|cd alpha/,'terminal buffers must remain separate');
  await merchant.getByRole('button',{name:'关闭当前终端'}).click();
  await merchant.getByRole('tab',{name:'终端 eta2 · 已关闭'}).waitFor();
  await merchant.getByRole('button',{name:'新建终端'}).click();
  await merchant.getByRole('tab',{name:'终端 new3'}).waitFor();
  await merchant.waitForFunction(()=>window.testTerminals.length===4);
  await merchant.waitForFunction(()=>window.testTerminals[3].buffer.active.getLine(0)?.translateToString().includes('NEW_SHELL'));
  const resizeCalls=requests.filter(r=>r.name.endsWith('terminal_resize')&&r.args.terminal_id==='terminal-new3').length;
  const resized=sessions[2];resized.events.push({sequence:++resized.cursor,type:'resize',width:57,height:18});
  await merchant.waitForFunction(()=>window.testTerminals[3].cols===57&&window.testTerminals[3].rows===18);
  assert.equal(requests.filter(r=>r.name.endsWith('terminal_resize')&&r.args.terminal_id==='terminal-new3').length,resizeCalls,'Agent resize updates merchant grid without echoing resize RPC');
  for(const viewport of [{width:1280,height:800},{width:640,height:700}]){
   await merchant.setViewportSize(viewport);
   assert.ok(await merchant.locator('#terminal-new').isVisible());
   assert.ok(await merchant.locator('#terminal-close').isVisible());
   assert.ok(await evaluate(merchant,()=>document.documentElement.scrollWidth<=innerWidth),'terminal tabs must not expand the page width');
  }
  await merchant.setViewportSize({width:1280,height:800});
  await merchant.screenshot({path:path.resolve(__dirname,'../.tools/shared-terminals-merchant.png')});
  const customer=await context.newPage();customer.on('pageerror',error=>errors.push(error.message));
  await customer.goto('http://127.0.0.1:41235/customer#bootstrap=fixture');
  await customer.getByRole('tab',{name:'终端 pha1'}).waitFor();
  await customer.getByRole('tab',{name:'终端 pha1'}).click();
  await customer.waitForFunction(()=>window.testTerminals.some(t=>t.buffer.active.getLine(0)?.translateToString().includes('AGENT_ALPHA')));
  const selectedAlpha=await evaluate(customer,()=>window.testTerminals.findIndex(t=>t.buffer.active.getLine(0)?.translateToString().includes('AGENT_ALPHA')));
  assert.equal(await evaluate(customer,index=>window.testTerminals[index].options.disableStdin,selectedAlpha),true,'customer screens stay read-only');
  await customer.waitForFunction(()=>window.testTerminals.some(t=>t.buffer.active.getLine(1)?.translateToString().includes('cd alpha')));
  assert.match(await screenText(customer,selectedAlpha),/cd alpha/,'customer sees the same echoed input');
  await customer.getByRole('tab',{name:'终端 eta2 · 已关闭'}).click();
  await customer.waitForFunction(()=>window.testTerminals.some(t=>t.buffer.active.getLine(0)?.translateToString().includes('AGENT_BETA')));
  const selectedBeta=await evaluate(customer,()=>window.testTerminals.findIndex(t=>t.buffer.active.getLine(0)?.translateToString().includes('AGENT_BETA')));
  assert.doesNotMatch(await screenText(customer,selectedBeta),/AGENT_ALPHA|cd alpha/);
  // xterm acknowledges writes asynchronously. Switching away and back before acknowledgement must not replay bytes.
  await customer.getByRole('tab',{name:'终端 pha1'}).click();
  await evaluate(customer,index=>{
   const terminal=window.testTerminals[index],write=terminal.write.bind(terminal);let delay=true;
   terminal.write=(data,done)=>write(data,()=>{if(delay){delay=false;window.releaseTerminalWrite=done;}else done?.();});
  },selectedAlpha);
  const alpha=sessions[0];alpha.events.push({sequence:++alpha.cursor,type:'output',data:encode('WRITE_RACE_MARKER\r\n')});
  await customer.waitForFunction(()=>!!window.releaseTerminalWrite);
  await customer.getByRole('tab',{name:'终端 eta2 · 已关闭'}).click();
  await customer.getByRole('tab',{name:'终端 pha1'}).click();
  await evaluate(customer,()=>window.releaseTerminalWrite());
  await customer.waitForTimeout(650);
  assert.equal((await screenText(customer,selectedAlpha)).match(/WRITE_RACE_MARKER/g)?.length,1,'tab switches during xterm writes must not duplicate output');
  customerState='PAUSED';await customer.waitForFunction(()=>document.body.dataset.session==='PAUSED');
  assert.match(await customer.locator('#mirror-status').innerText(),/暂停/);
  await customer.screenshot({path:path.resolve(__dirname,'../.tools/shared-terminals-customer.png')});
  assert.deepEqual(errors,[]);
  console.log('Shared terminal tabs: PASS (Agent discovery, isolated screens/input IDs, close/open, remote resize without RPC loop, readonly customer mirror, async-write tab switching, pause, responsive layout)');
 }finally{await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1});
