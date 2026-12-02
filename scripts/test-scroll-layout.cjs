// Uses the existing browser runtime; no product dependency is required.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {chromium}=require(process.env.PAIRSHELL_PLAYWRIGHT||'playwright');
const root=path.resolve(__dirname,'../internal/uiassets');
(async()=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PAIRSHELL_CHROMIUM});
 try{
  const page=await browser.newPage();
  await page.route('http://pairshell.test/**',route=>{
   const name=new URL(route.request().url()).pathname.slice(1)||'merchant.html';
   const file=path.join(root,name);
   let body=fs.readFileSync(file);
   if(name.endsWith('.html'))body=body.toString().replace(/<script[\s\S]*?<\/script>/g,'');
   return route.fulfill({body,contentType:name.endsWith('.css')?'text/css':'text/html'});
  });
  for(const width of [640,850,1298,1587]){
   await page.setViewportSize({width,height:550});
   await page.goto('http://pairshell.test/merchant.html');
   await page.evaluate(()=>{
    document.querySelector('#verify-section').hidden=false;
    document.querySelector('#peer-code').textContent='4d18f04d34daccfed8654ff7';
   });
   const code=await page.locator('#peer-code').evaluate(e=>{
    const r=document.createRange();r.selectNodeContents(e);
    return {lines:r.getClientRects().length,fits:e.scrollWidth<=e.clientWidth,whiteSpace:getComputedStyle(e).whiteSpace};
   });
   assert.equal(code.lines,1,`verification wraps at ${width}`);assert.ok(code.fits,`verification clipped at ${width}`);
   const rail=await page.locator('.connection-pane').evaluate(e=>{
    e.append(Object.assign(document.createElement('div'),{style:'height:1500px'}));e.scrollTop=100;
    return {scroll:e.scrollTop,bar:getComputedStyle(e).scrollbarWidth};
   });
   assert.ok(rail.scroll>0);assert.equal(rail.bar,'none');
  }
  for(const width of [320,640,850,1587]){
   await page.setViewportSize({width,height:550});
   await page.goto('http://pairshell.test/control.html');
   const code=await page.locator('#verification').evaluate(e=>{
    document.body.dataset.session='AWAITING_CONSENT';
    e.textContent='4d18f04d34daccfed8654ff7';
    const r=document.createRange();r.selectNodeContents(e);
    return {lines:r.getClientRects().length,fits:e.scrollWidth<=e.clientWidth};
   });
   assert.equal(code.lines,1,`customer verification wraps at ${width}`);assert.ok(code.fits,`customer verification clipped at ${width}`);
  }
  await page.setViewportSize({width:1298,height:650});
  await page.goto('http://pairshell.test/merchant.html');
  await page.evaluate(()=>sessionStorage.setItem('pairshell-window-token','test'));
  await page.addScriptTag({content:fs.readFileSync(path.join(root,'history.js'),'utf8')});
  await page.evaluate(()=>{
   const d=document.querySelector('.history-dialog');d.showModal();
   d.querySelector('[data-history=placeholder]').hidden=true;d.querySelector('[data-history=detail]').hidden=false;
   d.querySelector('.history-events').textContent='connection.started\n'.repeat(150);
   d.querySelector('.history-list').innerHTML='<button class="history-entry">发起协助\n2026/11/23 19:57:24 · 已结束</button>'.repeat(30);
   d.querySelector('[data-history=title]').value='发起协助';
   d.querySelector('[data-history=note]').value='备注';
   d.querySelector('[data-history=info]').textContent='session-merchant-'+ 'a'.repeat(64);
   d.querySelector('[data-history=loading]').textContent='已显示全部记录';
  });
  for(const selector of ['.history-list','.history-events']){
   const v=await page.locator(selector).evaluate(e=>{e.scrollTop=80;return {scroll:e.scrollTop,bar:getComputedStyle(e).scrollbarWidth}});
   assert.equal(v.bar,'none',selector);assert.ok(v.scroll>0,selector+' still scrolls');
  }
  for(const viewport of [{width:1298,height:996},{width:866,height:664},{width:850,height:550},{width:640,height:550},{width:320,height:550}]){
   await page.setViewportSize(viewport);
   const dialog=page.locator('.history-dialog');
   await dialog.evaluate(e=>{e.scrollTop=0});
   const heading=await page.locator('.history-dialog .dialog-heading').boundingBox();
   // Wheel over the outer shell must never move the title or close button.
   await page.mouse.move(heading.x+20,heading.y+10);
   await page.mouse.wheel(0,800);
   await page.waitForTimeout(100);
   const layout=await dialog.evaluate(e=>{
    e.scrollTop=200;
    const rect=e.getBoundingClientRect(),heading=e.querySelector('.dialog-heading').getBoundingClientRect();
    const footer=e.lastElementChild.getBoundingClientRect(),detail=e.querySelector('.history-detail');
    return {scroll:e.scrollTop,overflow:e.scrollHeight-e.clientHeight,width:e.scrollWidth-e.clientWidth,
     heading:heading.top,footer:footer.bottom,bottom:rect.bottom,top:rect.top,
     detailScrollable:detail.scrollHeight>detail.clientHeight};
   });
   if(process.env.PAIRSHELL_SCREENSHOT)await page.screenshot({path:process.env.PAIRSHELL_SCREENSHOT});
   assert.equal(layout.scroll,0,`history shell must not scroll at ${viewport.width}`);
   assert.ok(layout.overflow<=1,`history contents must fit the shell at ${viewport.width}`);
   assert.ok(layout.width<=1,`history must not overflow horizontally at ${viewport.width}`);
   assert.equal(layout.heading,heading.y,'title and close button must remain fixed');
   assert.ok(layout.footer<layout.bottom&&layout.top>=0,'footer must stay inside the visible dialog');
   const alignment=await page.locator('.history-dialog').evaluate(d=>{
    const title=d.querySelector('.dialog-heading h2').getBoundingClientRect();
    const close=d.querySelector('[data-history=close]').getBoundingClientRect();
    const tools=d.querySelector('.history-tools').getBoundingClientRect();
    return {centerDelta:Math.abs((title.top+title.bottom-close.top-close.bottom)/2),rightDelta:Math.abs(tools.right-close.right)};
   });
   assert.ok(alignment.centerDelta<=1,'close must align vertically with the dialog title');
   assert.ok(alignment.rightDelta<=1,'close must align with the right edge of the toolbar');
   for(const selector of ['.history-list','.history-events']){
    const v=await page.locator(selector).evaluate(e=>{e.scrollTop=80;return {scroll:e.scrollTop,height:e.clientHeight}});
    assert.ok(v.height>0&&v.scroll>0,selector+' remains usable');
   }
   const detail=await page.locator('.history-detail').evaluate(e=>{
    e.scrollTop=e.scrollHeight;
    return {bottom:e.querySelector('[data-history=loading]').getBoundingClientRect().bottom,
     edge:e.getBoundingClientRect().bottom};
   });
   assert.ok(detail.bottom<=detail.edge+1,'detail status must remain reachable on short screens');
   if(viewport.width>=850){
    const space=await page.locator('.history-detail').evaluate(e=>{
     const log=e.querySelector('.history-events').getBoundingClientRect();
     const title=e.querySelector('[data-history=title]').getBoundingClientRect();
     const save=e.querySelector('[data-history=save]').getBoundingClientRect();
     return {ratio:log.height/e.clientHeight,sameRow:Math.abs(title.top-save.top)<8};
    });
    assert.ok(space.ratio>=0.5,`logs should occupy at least half the detail at ${viewport.width}`);
    assert.ok(space.sameRow,'title and actions should share a row');
   }
  }
  await page.setViewportSize({width:1298,height:996});
  await page.locator('.history-dialog').evaluate(d=>{
   for(const e of d.querySelectorAll('.history-list,.history-detail,.history-events'))e.scrollTop=0;
  });
  const close=page.locator('[data-history=close]');
  assert.match(await close.innerText(),/关闭/,'close action needs a visible label');
  const colors=await page.locator('.history-dialog').evaluate(d=>{
   const bg=id=>getComputedStyle(d.querySelector(`[data-history=${id}]`)).backgroundColor;
   return {save:bg('save'),create:bg('new'),remove:bg('delete'),close:bg('close')};
  });
  assert.equal(new Set(Object.values(colors)).size,4,'special actions need distinct visual treatments');
  for(const id of ['save','new','delete','close']){
   const button=page.locator(`[data-history=${id}]`);
   for(const hover of [false,true]){
    if(hover)await button.hover();
    const contrast=await button.evaluate(e=>{
     const luminance=color=>{
      const c=color.match(/[\d.]+/g).slice(0,3).map(v=>Number(v)/255).map(v=>v<=0.04045?v/12.92:((v+0.055)/1.055)**2.4);
      return c[0]*0.2126+c[1]*0.7152+c[2]*0.0722;
     };
     const s=getComputedStyle(e),a=luminance(s.color),b=luminance(s.backgroundColor);
     return (Math.max(a,b)+0.05)/(Math.min(a,b)+0.05);
    });
    assert.ok(contrast>=4.5,`${id} contrast must reach 4.5:1 (hover=${hover})`);
   }
   await page.mouse.move(0,0);
  }
  const note=page.locator('[data-history=note]');
  await note.fill('检查后的备注，稍后跟进');
  assert.equal(await note.getAttribute('type'),'text','note uses a single-line input');
  assert.equal(await note.inputValue(),'检查后的备注，稍后跟进');
  assert.ok(await note.getAttribute('placeholder'),'empty notes should explain the field');
  if(process.env.PAIRSHELL_SCREENSHOT)await page.screenshot({path:process.env.PAIRSHELL_SCREENSHOT});
  await close.click();
  assert.equal(await page.locator('.history-dialog').evaluate(d=>d.open),false,'close returns to the client');
  await page.locator('.history-dialog').evaluate(d=>d.showModal());
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('.history-dialog').evaluate(d=>d.open),false,'Escape still closes history');
  console.log('Scroll layout: PASS (5 sizes, compact editor, logs use at least half the detail, fixed shell, independent scrolling)');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
