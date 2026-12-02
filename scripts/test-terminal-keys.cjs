const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {chromium}=require(process.env.PAIRSHELL_PLAYWRIGHT||'playwright');
const root=path.resolve(__dirname,'../internal/uiassets');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PAIRSHELL_CHROMIUM});
 try{
 const page=await browser.newPage();
 const cdp=await page.context().newCDPSession(page);
 const evaluate=async fn=>{const r=await cdp.send('Runtime.evaluate',{expression:`(${fn})()`,returnByValue:true,awaitPromise:true});if(r.exceptionDetails)throw Error(r.exceptionDetails.text+JSON.stringify(r.exceptionDetails.exception));return r.result.value};
 await page.addInitScript(()=>{
  window.sent=[];window.copied=[];
  Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.copied.push(text)},readText:()=>window.deferClipboard?new Promise(resolve=>window.resolveClipboard=resolve):Promise.resolve('paste-fixture')}});
  window.WebSocket=class{
   static OPEN=1;
   constructor(){this.readyState=0;setTimeout(()=>{this.readyState=1;this.onopen?.()},0)}
   send(value){const v=JSON.parse(value);if(v.token){setTimeout(()=>this.onmessage?.({data:JSON.stringify({ready:true,attempt_id:1})}),0)}else window.sent.push(v)}
   close(){this.readyState=3;this.onclose?.()}
  };
 });
 await page.route('http://127.0.0.1:41234/**',route=>{
  const name=new URL(route.request().url()).pathname.slice(1);
  if(name==='merchant/state')return route.fulfill({json:{Phase:'active',CanConnect:false,CanEnd:true,AttemptID:1}});
  if(name==='merchant/settings')return route.fulfill({json:{}});
  if(name==='merchant/terminal/terminal_list')return route.fulfill({json:[]});
  if(name==='history')return route.fulfill({json:[]});
  const file=path.join(root,name==='merchant'?'merchant.html':name);
  return route.fulfill({body:fs.readFileSync(file),contentType:file.endsWith('.js')?'text/javascript':file.endsWith('.css')?'text/css':file.endsWith('.svg')?'image/svg+xml':'text/html'});
 });
 await page.goto('http://127.0.0.1:41234/merchant#token=fixture');
 await page.waitForFunction(()=>document.querySelector('.workspace').dataset.stage==='active');
 async function key(input,expected){
  await evaluate(()=>{window.sent=[]});
  await page.keyboard.press(input);
  const v=await evaluate(()=>({data:sent.filter(v=>v.type==='input').map(v=>v.data).join(''),focused:document.activeElement===term.textarea}));
  assert.equal(v.data,expected,input+' must send the exact terminal sequence once');
  assert.equal(v.focused,true,input+' must retain terminal focus');
 }
 for(const [input,expected] of [['Tab','\t'],['Shift+Tab','\x1b[Z'],['ArrowUp','\x1b[A'],['ArrowDown','\x1b[B'],['ArrowLeft','\x1b[D'],['ArrowRight','\x1b[C'],['Home','\x1b[H'],['End','\x1b[F'],['Delete','\x1b[3~'],['Backspace','\x7f'],['Enter','\r'],['Escape','\x1b'],['Control+c','\x03'],['Control+a','\x01'],['Control+e','\x05'],['Control+u','\x15'],['Control+l','\x0c'],['Control+w','\x17']])await key(input,expected);
 console.log('Terminal key bytes and focus: PASS');
 await evaluate(()=>{window.sent=[]});
 await page.locator('#show-history').click();
 await page.locator('[data-history=search]').fill('fixture');
 await page.keyboard.press('Tab');
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'Tab in a dialog must not reach the shell');
 await page.keyboard.press('Escape');
 await key('Tab','\t');
 await page.locator('#show-history').click();
 await page.locator('[data-history=close]').click();
 await key('Shift+Tab','\x1b[Z');
 await page.locator('#toggle-connection').click();
 await page.locator('#show-history').click();
 await page.keyboard.press('Escape');
 await evaluate(()=>{window.sent=[]});
 await page.keyboard.press('Tab');
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'history must not steal focus from an open connection panel');
 await page.locator('#toggle-connection').click();
 await key('Tab','\t');
 // Returning false from a custom xterm handler must also cancel the browser shortcut.
 await evaluate(()=>{window.sent=[]});
 const canceled=await evaluate(()=>{
  const e=new KeyboardEvent('keydown',{key:'v',code:'KeyV',ctrlKey:true,shiftKey:true,bubbles:true,cancelable:true});
  term.textarea.dispatchEvent(e);return e.defaultPrevented;
 });
 assert.equal(canceled,true,'paste shortcut must prevent the browser default to avoid duplicate native paste');
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').map(v=>v.data).join('')),'paste-fixture','paste must arrive exactly once');
 await evaluate(()=>{
  window.sent=[];
  term.textarea.dispatchEvent(new KeyboardEvent('keydown',{key:'V',code:'',ctrlKey:true,shiftKey:true,bubbles:true,cancelable:true}));
 });
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').map(v=>v.data).join('')),'paste-fixture','virtual keys without code still paste once');
 await key('Shift+Insert','paste-fixture');
 await evaluate(()=>new Promise(resolve=>term.write('copy-fixture',resolve)));
 await evaluate(()=>{term.select(0,0,4);window.sent=[]});
 await page.keyboard.press('Control+Shift+c');
 assert.equal(await evaluate(()=>copied.at(-1)),'copy','copy uses the terminal selection');
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'copy never sends Ctrl+C');
 await evaluate(()=>term.textarea.dispatchEvent(new KeyboardEvent('keydown',{key:'C',code:'',ctrlKey:true,shiftKey:true,bubbles:true,cancelable:true})));
 assert.equal(await evaluate(()=>copied.length),2,'virtual copy keys without code use the same selection');
 await evaluate(()=>{window.sent=[];navigator.clipboard.readText=()=>Promise.reject(Error('fixture permission denied'))});
 await page.keyboard.press('Control+Shift+v');
 assert.match(await page.locator('#terminal-status').innerText(),/粘贴失败/,'clipboard failures must be visible');
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'failed clipboard read sends nothing');
 await evaluate(()=>{navigator.clipboard.readText=()=>new Promise(resolve=>window.resolveClipboard=resolve)});
 await evaluate(()=>{term.clearSelection();window.sent=[];window.deferClipboard=true});
 await page.keyboard.press('Control+Shift+v');
 await evaluate(()=>{currentAttempt++;window.resolveClipboard('previous-session-secret')});
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'late clipboard content never enters a replacement session');
 await evaluate(()=>{currentAttempt--});
 await evaluate(()=>{term.clearSelection();window.sent=[];window.deferClipboard=true});
 await page.keyboard.press('Control+Shift+v');
 await evaluate(()=>{socket.close();window.resolveClipboard('stale-secret')});
 assert.equal(await evaluate(()=>sent.filter(v=>v.type==='input').length),0,'late clipboard content never enters a closed session');
 console.log('Terminal shortcuts: PASS (real xterm bytes, Tab focus, single paste, Shift+Insert, copy, stale paste)');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
