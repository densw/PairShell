// The customer observes the existing PTY; it never opens a second shell.
var PairShellMirror = (() => {
  let terminal, cursor = 0, state = '', timer, polling = false, stopped = false, terminalRunning = false, endPolls = 0;
  const status = () => document.querySelector('#mirror-status');
  let remoteCols=80, remoteRows=24;
  let activeID = '', selection = 0, discoveryTimer, discoveryPolls = 0;
  const views = new Map(), sources = new Map();
  function createTerminal() {
    const view = new Terminal({disableStdin:true,cursorBlink:false,fontSize:13,lineHeight:1.2,cols:80,rows:24,scrollback:5000,fontFamily:'"Cascadia Mono", "SFMono-Regular", Consolas, monospace',theme:{background:'#10151d',foreground:'#d7e2f1'}});
    view.open(document.querySelector('#customer-terminal'));
    if(view.textarea){view.textarea.readOnly=true;view.textarea.setAttribute('aria-label','只读终端，可选择和复制输出');}
    return view;
  }
  function selectTerminal(id) {
    if (id === activeID) return;
    views.set(activeID, {terminal,cursor,remoteCols,remoteRows,terminalRunning,endPolls,stopped});
    if (terminal.element) terminal.element.style.display = 'none';
    activeID = id; selection++;
    const saved = views.get(id);
    terminal = saved?.terminal || createTerminal();
    cursor = saved?.cursor || 0; remoteCols = saved?.remoteCols || 80; remoteRows = saved?.remoteRows || 24;
    terminalRunning = saved?.terminalRunning || false; endPolls = 0; stopped = false;
    if (terminal.element) terminal.element.style.display = '';
    fitMirror(); renderTabs();
    status().textContent = state === 'PAUSED' ? '已暂停新输入 · 已运行程序的输出仍同步' : '正在同步终端 · 只读';
    clearTimeout(timer); timer = setTimeout(poll, 0);
  }
  function renderTabs() {
    const bar = document.querySelector('#customer-terminal-tabs');
    if (!bar?.replaceChildren || !document.createElement) return;
    const buttons = [];
    for (const [id, source] of [['', {shell:'人工终端'}], ...sources]) {
      const button = document.createElement('button');
      button.type='button';button.role='tab';button.setAttribute('aria-selected', String(activeID === id));
      button.textContent = id ? '终端 ' + id.slice(-4) + (['CLOSING','CLOSED','FAILED','EXITED'].includes(source.state) ? ' · 已关闭' : '') : '人工终端';
      button.title = id ? source.shell + ' · ' + source.cwd + ' · ' + id : 'SSH 交互终端';
      button.onclick = () => selectTerminal(id);
      buttons.push(button);
    }
    bar.replaceChildren(...buttons);
  }
  async function discover() {
    try {
      const response = await controlFetch('/api/terminals');
      if (!response.ok) throw Error('terminal list unavailable');
      const list = await response.json();
      if (!Array.isArray(list)) throw Error('invalid terminal list');
      const retained = new Set(list.map(source => source.terminal_id));
      for (const [id, saved] of views) if (id && id !== activeID && !retained.has(id)) {saved.terminal.dispose();views.delete(id);}
      for (const id of sources.keys()) if (id !== activeID && !retained.has(id)) sources.delete(id);
      let newest;
      for (const source of list) {
        if (!source.terminal_id) continue;
        if (!sources.has(source.terminal_id)) newest = source.terminal_id;
        sources.set(source.terminal_id, source);
      }
      renderTabs();
      // The customer follows the first Agent terminal automatically, then chooses freely.
      if (newest && activeID === '' && views.size === 0) selectTerminal(newest);
    } catch (_) { /* The existing screen remains visible during connection recovery. */ }
    finally {
      discoveryPolls = state === 'ENDED' ? discoveryPolls + 1 : 0;
      if (discoveryPolls < 40) discoveryTimer = setTimeout(discover, 750);
    }
  }
  function fitMirror(fromRemote = false) {
    const host=document.querySelector('#customer-terminal');
    const rect=host.getBoundingClientRect?.();
    if (!rect || rect.width<20 || rect.height<20) { if(fromRemote)terminal.resize(remoteCols,remoteRows); return; }
    // Preserve the PTY grid so full-screen applications keep their cursor positions.
    terminal.resize(remoteCols,remoteRows);
    const screen=terminal.element?.querySelector('.xterm-screen');
    if (!screen?.clientWidth || !screen.clientHeight) return;
    const scale=Math.min(1,(rect.width-8)/screen.clientWidth,(rect.height-2)/screen.clientHeight);
    terminal.element.style.width=(rect.width/scale)+'px';
    terminal.element.style.height=screen.clientHeight+'px';
    terminal.element.style.transformOrigin='top left';
    terminal.element.style.transform='scale('+scale+')';
  }
  function resize(width, height) {
    if (Number.isInteger(width) && width >= 2 && width <= 1000 && Number.isInteger(height) && height >= 1 && height <= 1000) {remoteCols=width;remoteRows=height;fitMirror(true);}
  }
  function write(data, target = terminal) {
    const bytes = Uint8Array.from(atob(data), char => char.charCodeAt(0));
    return new Promise(resolve => target.write(bytes, resolve));
  }
  async function poll() {
    if (polling || stopped) return;
    polling = true;
    const ownSelection = selection;
    const ownID = activeID, ownTerminal = terminal;
    try {
      const response = await controlFetch('/api/terminal?after=' + cursor + (activeID ? '&terminal_id=' + encodeURIComponent(activeID) : ''));
      if (!response.ok) throw Error('view unavailable');
      const view = await response.json();
      if (ownSelection !== selection) return;
      if (view.truncated) {
        cursor = 0;
        terminal.reset();
        resize(view.width, view.height);
        document.querySelector('#mirror-note').textContent = '当前显示最近的终端内容；较早画面已移出实时缓冲，可在操作记录中查看。';
      }
      for (const event of view.events) {
        if (event.sequence <= cursor) continue;
        if (event.type === 'start') {
          terminalRunning = true;
          terminal.reset(); resize(event.width, event.height);
          document.querySelector('#mirror-note').textContent = '与协助方同一终端画面，按窗口缩放；仅供观看和复制，不能输入命令。';
        } else if (event.type === 'resize') resize(event.width, event.height);
        else if (event.type === 'output' && event.data) {
          terminalRunning = true;
          await write(event.data, ownTerminal);
          // The bytes belong to this PTY even if the user switched tabs while xterm rendered them.
          const saved = views.get(ownID);
          if (saved?.terminal === ownTerminal) saved.cursor = Math.max(saved.cursor, event.sequence);
          if (terminal === ownTerminal) cursor = Math.max(cursor, event.sequence);
          if (ownSelection !== selection) return;
        }
        else if (event.type === 'end') { terminalRunning = false; if (state !== 'ENDED') status().textContent = '此终端已关闭 · 等待协助方重新打开'; }
        cursor = event.sequence;
      }
      cursor = Math.max(cursor, view.cursor || 0);
      if (state === 'ACTIVE' && view.events.some(event => event.type === 'output') && !view.events.some(event => event.type === 'end')) status().textContent = '实时同步 · 只读';
      if (state === 'ENDED') {
        endPolls++;
        if ((!terminalRunning && view.events.length === 0) || endPolls >= 40) stopped = true;
        status().textContent = stopped ? '协助已结束 · 画面已保留' : '协助已结束 · 正在同步最后画面';
      }
    } catch (_) {
      if (ownSelection !== selection) return;
      status().textContent = state === 'ENDED' ? '协助已结束 · 画面已保留' : '画面同步中断 · 正在重试';
      if (state === 'ENDED') {
        stopped = true;
        document.querySelector('#mirror-note').textContent = '协助已结束，保留已同步画面；最后一段输出可能尚未同步，完整内容以本机操作记录为准。';
      }
    } finally {
      polling = false;
      if (!stopped) timer = setTimeout(poll, 150);
    }
  }
  return {
    setState(next) {
      if (!terminal && ['ACTIVE', 'PAUSED', 'ENDED'].includes(next)) {
        terminal = createTerminal();
        if(typeof ResizeObserver!=='undefined')new ResizeObserver(()=>fitMirror()).observe(document.querySelector('#customer-terminal'));
        timer = setTimeout(poll, 0);
        renderTabs();
        if (document.createElement) discoveryTimer = setTimeout(discover, 0);
      }
      const changed = state !== next;
      state = next;
      document.querySelector('#terminal-mirror').hidden = !terminal;
      if(terminal)fitMirror();
      if (next === 'PAUSED') status().textContent = '已暂停新输入 · 已运行程序的输出仍同步';
      else if (next === 'ENDED') { status().textContent = stopped ? '协助已结束 · 画面已保留' : '协助已结束 · 正在同步最后画面'; if(changed && !polling){clearTimeout(timer);timer=setTimeout(poll,0);} }
      else if (next === 'ACTIVE' && terminal) status().textContent = terminalRunning ? '实时同步 · 只读' : (cursor ? '此终端已关闭 · 等待协助方重新打开' : '等待协助方打开终端 · 只读');
    }
  };
})();
