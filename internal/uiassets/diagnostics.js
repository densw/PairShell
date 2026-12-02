/* Real connection evidence only. Testing a mode applies to the next session. */
(() => {
  'use strict';
  const token = new URLSearchParams(location.hash.slice(1)).get('token') || sessionStorage.getItem('pairshell-window-token');
  const entries = [...document.querySelectorAll('#route-status, #open-diagnostics')];
  if (!entries.length || !token) return;
  const modes = [
    ['auto', '自动 · tailcat → WebRTC', '默认策略；仅在 tailcat 建链失败时回退'],
    ['tailcat', 'tailcat · 独立测试', 'WireGuard / UDP 直连或 DERP 中继；失败不回退'],
    ['webrtc', 'WebRTC · 自动选路', '并行尝试直连与已配置的 TURN 中继'],
    ['webrtc-direct', 'WebRTC · 仅直连', '仅本机 / STUN 候选，不使用 TURN'],
    ['turn-udp', 'TURN · UDP', '仅测试配置中的 TURN / UDP 中继'],
    ['turn-tcp', 'TURN · TCP', '仅测试配置中的 TURN / TCP 中继'],
    ['turn-tls', 'TURN · TLS', '仅测试配置中的 TURN / TLS 中继']
  ];
  const labels = Object.fromEntries(modes.map(([id, name]) => [id, name]));
  const probeModes = [
    ['tailcat', 'tailcat', 'UDP 直连 / DERP 中继'],
    ['webrtc-direct', 'WebRTC 直连', '本机 / STUN 候选'],
    ['turn-udp', 'TURN · UDP', '独立 UDP 中继通道'],
    ['turn-tcp', 'TURN · TCP', '独立 TCP 中继通道'],
    ['turn-tls', 'TURN · TLS', '独立 TLS 中继通道'],
    ['easytier', 'EasyTier Core', 'No TUN · 独立测试网络']
  ];
  const dialog = document.createElement('dialog');
  dialog.id = 'connection-diagnostics';
  dialog.className = 'connection-diagnostics';
  dialog.setAttribute('aria-labelledby', 'diagnostics-title');
  dialog.innerHTML = `
    <header class="diag-heading"><div><p class="diag-eyebrow">PairShell / 连接诊断</p><h2 id="diagnostics-title">连接诊断</h2></div><button type="button" data-diag="close" aria-label="关闭连接诊断">关闭 <span aria-hidden="true">×</span></button></header>
    <div class="diag-content">
      <p class="diag-intro">完成配对、核验和授权后，各测试通道独立并行运行。测试仅收发校验数据，业务继续使用当前连接；关闭面板不会停止采样，结束协助会回收测试通道。</p>
      <section class="diag-live" aria-labelledby="diag-live-title" data-diag="live-channels">
        <div class="diag-section-heading"><div><p class="diag-eyebrow">当前会话 / 实时对比</p><h3 id="diag-live-title">并行连接通道</h3></div><span class="diag-live-status" data-diag="live-status" role="status" aria-live="polite">等待会话</span></div>
        <div class="diag-live-summary" data-diag="live-summary"></div>
        <div class="diag-table-wrap"><table class="diag-live-table"><thead><tr><th scope="col">测试通道</th><th scope="col">状态 / 路径</th><th scope="col">建连耗时</th><th scope="col">当前 RTT</th><th scope="col">RTT P50 / P95</th><th scope="col">校验块速率</th><th scope="col">探测响应</th><th scope="col">收 / 发数据</th></tr></thead><tbody data-diag="live-rows"></tbody></table></div>
        <p class="diag-muted diag-boundary">六条独立测试同时尝试建立，缺少配置或连接失败会单独显示。RTT 为本条通道的合成数据往返；校验块速率来自初始 64 KiB 测试，不代表持续带宽。响应次数 / 尝试次数不等于建连成功率。测试结果不会自动切换业务传输。</p>
      </section>
      <div class="diag-section-heading"><h3>历史连接方案与记录</h3></div>
      <div class="diag-toolbar"><label class="diag-mode-label">下次连接使用<select data-diag="mode" aria-describedby="diag-mode-help"></select></label><button type="button" data-diag="apply" class="diag-primary">应用到下次连接</button><button type="button" data-diag="refresh">刷新</button><button type="button" data-diag="copy-all">复制全部报告</button><button type="button" data-diag="download">导出 JSON</button></div>
      <p id="diag-mode-help" class="diag-muted" data-diag="mode-help"></p><p class="diag-feedback" data-diag="feedback" role="status" aria-live="polite"></p><p class="diag-error" data-diag="error" role="alert" hidden></p>
      <section aria-labelledby="diag-matrix-title"><div class="diag-section-heading"><h3 id="diag-matrix-title">全部连接方案</h3><span class="diag-muted" data-diag="updated">尚未读取</span></div><div class="diag-table-wrap"><table class="diag-matrix"><thead><tr><th scope="col">方案 / 测试范围</th><th scope="col">最近结果</th><th scope="col">后端 / 路径依据</th><th scope="col">建链耗时</th><th scope="col">最近 RTT</th><th scope="col">记录</th></tr></thead><tbody data-diag="matrix"></tbody></table></div><p class="diag-muted diag-boundary">“未测试”不代表失败。tailcat 建链成功可能走 DERP；只有实际路径为“直连”时才是直连证据。TURN TCP / TLS 指到中继服务器的传输方式。本机或同网结果不能证明跨公网 NAT 可穿透。</p></section>
      <section class="diag-run-section" aria-labelledby="diag-run-title"><div class="diag-section-heading"><h3 id="diag-run-title">连接明细</h3><label class="diag-run-picker">查看记录<select data-diag="run" aria-label="选择连接记录"></select></label><button type="button" data-diag="copy-run">复制本次报告</button></div><p data-diag="empty" class="diag-empty">还没有连接记录。应用一个方案后，重新配对并完成一次连接，这里会逐步显示阶段和测量数据。</p><div data-diag="detail" hidden>
        <div class="diag-summary" data-diag="summary"></div><p class="diag-run-meta" data-diag="meta"></p>
        <section class="diag-network" aria-labelledby="diag-network-title"><div class="diag-section-heading"><h4 id="diag-network-title">两端网络与直连诊断</h4><span class="diag-muted">仅展示已收到的真实遥测</span></div><div class="diag-network-cards" data-diag="network-cards"></div><p class="diag-muted diag-network-scope">网络检查使用独立 UDP 套接字；它不等同于当前隧道的打洞结果。“探测响应路径”与“隧道实际路径”分别展示。</p><div class="diag-network-evidence" data-diag="network-evidence"></div></section>
        <div class="diag-section-heading diag-ledger-heading"><h4>连接阶段与网络日志</h4><label class="diag-role-filter">记录来源<select data-diag="role-filter" aria-label="筛选记录来源"><option value="all">全部</option><option value="merchant">协助端</option><option value="customer">求助端</option></select></label></div><p class="diag-muted diag-retention" data-diag="retention" hidden></p><ol class="diag-ledger" data-diag="ledger" aria-label="连接阶段时间线"></ol><p class="diag-failure" data-diag="failure" hidden></p><p class="diag-next-step" data-diag="next-step" hidden></p>
        <div class="diag-detail-grid"><section><h4>RTT 与路径采样</h4><p class="diag-muted" data-diag="stats"></p><div class="diag-table-wrap diag-samples-wrap"><table><thead><tr><th scope="col">时间</th><th scope="col">上报路径</th><th scope="col">RTT</th><th scope="col">直连 RTT</th><th scope="col">中继 RTT</th><th scope="col">探测超时</th></tr></thead><tbody data-diag="samples"></tbody></table></div><p class="diag-muted">超时计数是链路探测失败次数，不等同于网络丢包率。tailcat 的路径采样是探测响应，隧道实际路径需看上方状态证据。未上报的数据以“—”显示。</p></section><section class="diag-notes"><h4>问题与跟进</h4><div data-diag="issues" class="diag-issues"></div><label for="diag-note">记录网络环境、复现步骤、现象或优化方向</label><textarea id="diag-note" data-diag="note" maxlength="4000" rows="4" placeholder="例如：两端运营商、是否跨网 / VPN、发生时间、是否回退、实际延迟…"></textarea><button type="button" data-diag="save-note">保存问题记录</button><p class="diag-muted">问题备注与连接日志保存在本机，复制报告时一并包含。</p></section></div>
        <details class="diag-raw"><summary>完整数据 · 可选择复制</summary><pre data-diag="raw" tabindex="0" aria-label="本次连接完整 JSON 数据"></pre></details>
      </div></section>
      <details class="diag-manual" data-diag="manual" hidden><summary>手动复制报告</summary><p>自动复制不可用。下方已选中报告，可按 Ctrl+C（Mac：⌘C）复制。</p><textarea data-diag="manual-text" readonly rows="8" aria-label="手动复制的报告"></textarea></details>
    </div>`;
  document.body.appendChild(dialog);
  const el = name => dialog.querySelector(`[data-diag="${name}"]`);
  let snapshot = {mode: 'auto', runs: []}, selectedID = '', openedBy = null, timer = null, loading = false, generation = 0, pending = null, modeDirty = false, roleFilter = 'all';
  for (const [id, name] of modes) { const option = document.createElement('option'); option.value = id; option.textContent = name; el('mode').append(option); }
  function text(node, value) { node.textContent = value == null ? '—' : String(value); }
  function date(value, full = false) { const d = new Date(value); return Number.isNaN(d.valueOf()) ? '—' : full ? d.toLocaleString() : d.toLocaleTimeString(); }
  function duration(ms) { return !Number.isFinite(ms) || ms < 0 ? '—' : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(2)} s`; }
  function rtt(value) { const number = Number(value); return Number.isFinite(number) && number > 0 ? `${number.toFixed(1)} ms` : '—'; }
  function routeName(value) { return ({direct:'直连', relay:'中继', connecting:'探测中'})[value] || '—'; }
  function events(run) { return Array.isArray(run?.events) ? run.events : []; }
  function samples(run) { return Array.isArray(run?.samples) ? run.samples : []; }
  function connected(run) { return events(run).some(e => e.stage === 'ssh.connected' || e.stage === 'transport.connected' || /(?:tailcat|webrtc)\.connected$/.test(e.stage)) || ['active','connected'].includes(run?.state); }
  function outcome(run) {
    if (!run) return ['未测试', 'untested'];
    if (connected(run) && (run.ended || ['ended','closed','canceled','cancelled'].includes(run.state))) return ['成功 · 已结束', 'success'];
    if (['canceled','cancelled'].includes(run.state)) return ['已取消', 'muted'];
    if (run.failure || ['failed','error'].includes(run.state)) return ['失败', 'failed'];
    if (connected(run)) return [run.ended ? '成功 · 已结束' : '已连接', 'success'];
    if (run.ended || ['ended','closed'].includes(run.state)) return ['已结束 · 未建链', 'muted'];
    return ['进行中', 'pending'];
  }
  function effectiveMode(run) { const negotiated=[...events(run)].reverse().find(event => event.stage==='diagnostic.negotiated'); return negotiated?.details?.negotiated_mode || negotiated?.mode || [...events(run)].reverse().find(event => labels[event.mode])?.mode || run?.mode || 'auto'; }
  function backend(run) { const source = [...events(run)].reverse().find(e => e.backend && !e.stage?.startsWith('network.') && !e.stage?.startsWith('probe.')); return source?.backend || [...networkEvents(run)].reverse().find(e=>e.backend)?.backend || '—'; }
  function connectionTime(run) { const ready = events(run).find(e => e.stage === 'transport.connected' || /(?:tailcat|webrtc)\.connected$/.test(e.stage)); const start = events(run).find(e => e.stage.startsWith('transport.') && e.stage.endsWith('.start')); return ready ? duration(new Date(ready.at) - new Date(start?.at || run.started)) : '—'; }
  function latest(run) { return samples(run).at(-1) || null; }
  function badge(label, tone) { const span = document.createElement('span'); span.className = `diag-badge diag-${tone}`; span.textContent = label; return span; }
  async function request(path = '', body, signal) {
    const response = await fetch('/diagnostics' + path, {method: body === undefined ? 'GET' : 'POST', headers: {'X-PairShell':token, 'Content-Type':'application/json'}, body: body === undefined ? undefined : JSON.stringify(body), cache:'no-store', signal});
    if (!response.ok) throw new Error((await response.text()).trim() || `请求失败 (${response.status})`);
    const raw = await response.text(); return raw ? JSON.parse(raw) : {};
  }
  function message(value, error = false) { text(el(error ? 'error' : 'feedback'), value); if (error) el('error').hidden = !value; }
  function modeHelp() { text(el('mode-help'), `${modes.find(m => m[0] === el('mode').value)?.[2] || ''}。当前会话不变；下次配对时生效，另一端需更新到支持诊断的客户端。测试完成后恢复“自动”。`); }
  function renderMatrix() {
    const body = el('matrix'); body.replaceChildren();
    for (const [id, name, help] of modes) {
      const runs = snapshot.runs.filter(run => effectiveMode(run) === id), run = runs[0], row = document.createElement('tr');
      const first = document.createElement('td'), strong = document.createElement('strong'), small = document.createElement('small'); strong.textContent = name; small.textContent = help; first.append(strong, small); row.append(first);
      const result = document.createElement('td'); result.append(badge(...outcome(run))); row.append(result);
      const route = document.createElement('td'); text(route, run ? `${backend(run)} / ${displayPath(run)}` : '—'); row.append(route);
      for (const value of [run ? connectionTime(run) : '—', rtt(latest(run)?.rtt_ms)]) { const cell = document.createElement('td'); cell.className = 'diag-number'; text(cell, value); row.append(cell); }
      const count = document.createElement('td'); if (run) { const button = document.createElement('button'); button.type = 'button'; button.className = 'diag-link'; button.textContent = `${runs.length} 次 · 查看`; button.onclick = () => {selectedID = run.id; el('note').value=''; renderRuns(); el('run').focus();}; count.append(button); } else text(count, '0 次'); row.append(count); body.append(row);
    }
  }
  function selectedRun() { return snapshot.runs.find(run => run.id === selectedID) || null; }
  function currentLiveRun() {
    const ongoing = snapshot.runs.filter(run => !run.ended && !['ended','closed','canceled','cancelled','error','failed'].includes(run.state));
    return ongoing.find(run => ['connected','active'].includes(run.state)) || ongoing[0] || snapshot.runs[0] || null;
  }
  function liveRecords(run) {
    const records = new Map();
    for (const event of [...events(run), ...(Array.isArray(run?.probes) ? run.probes : [])]) {
      if (['probe.state', 'probe.sample'].includes(event.stage) && event.details?.probe_mode) records.set(event.details.probe_mode, event);
    }
    return records;
  }
  function liveState(run, event) {
    if (!event) return 'waiting';
    const state = event.details?.state || 'waiting';
    if ((run?.ended || ['ended','closed','canceled','cancelled','error'].includes(run?.state)) && ['connected','connecting','testing'].includes(state)) return 'stopped';
    if (state === 'connected' && Date.now() - new Date(event.at).valueOf() > 12000) return 'stale';
    return state;
  }
  function measured(value, suffix, digits=1) {
    const number = Number(value);
    return value != null && Number.isFinite(number) && number >= 0 ? `${number.toFixed(digits)}${suffix}` : '—';
  }
  function byteCount(value) {
    const number=Number(value);
    if (value == null || !Number.isFinite(number) || number < 0) return '—';
    return number >= 1048576 ? `${(number/1048576).toFixed(2)} MiB` : number >= 1024 ? `${(number/1024).toFixed(1)} KiB` : `${number} B`;
  }
  function probeRTT(value) { return value != null && Number(value) === 0 ? '<1 ms' : rtt(value); }
  function renderLive(run) {
    const records=liveRecords(run), body=el('live-rows'); body.replaceChildren();
    const states=probeModes.map(([id])=>liveState(run,records.get(id)));
    const connectedCount=states.filter(state=>state==='connected').length;
    const pendingCount=states.filter(state=>['connecting','testing'].includes(state)).length;
    const stopped=!!run?.ended || ['ended','closed','canceled','cancelled','error'].includes(run?.state);
    text(el('live-status'),stopped ? '该次协助已结束 · 保留最后测量' : !records.size ? '等待已认证会话的测试数据' : !connectedCount && !pendingCount ? '当前无可用测试通道 · 查看各行状态' : '并行测试 · 每 2 秒刷新');
    const summary=el('live-summary'); summary.replaceChildren();
    const best=probeModes.map(([id,name])=>({name,event:records.get(id),state:liveState(run,records.get(id))})).filter(item=>item.state==='connected' && Number(item.event.details.rtt_ms)>0).sort((a,b)=>a.event.details.rtt_ms-b.event.details.rtt_ms)[0];
    const counts=[['已连接',`${connectedCount} / 6`],['建立中',String(pendingCount)],['当前最低 RTT',best ? `${best.name} · ${rtt(best.event.details.rtt_ms)}` : '等待有效采样']];
    for(const [label,value] of counts) {const card=document.createElement('div'),title=document.createElement('span'),number=document.createElement('strong');title.textContent=label;number.textContent=value;card.append(title,number);summary.append(card);}
    const stateLabels={waiting:['等待数据','untested'],connecting:['建立中','pending'],testing:['测量中','pending'],connected:['已连接','success'],unavailable:['不可用','muted'],error:['连接失败','failed'],failed:['连接失败','failed'],stopped:['已停止','muted'],stale:['采样过期','muted']};
    const reasons={turn_not_configured:'任一端未配置对应 TURN 地址或凭据',easytier_unavailable:'任一端缺少 EasyTier Core 或发现节点',easytier_not_configured:'任一端缺少 EasyTier Core 或发现节点',timeout:'连接或探测超时',setup_timeout:'建连等待超时',probe_setup_failed:'测试通道未能建立',probe_payload_failed:'校验数据传输失败',probe_read_failed:'测试数据超时或连接中断',peer_unsupported:'对端尚不支持并行测试',peer_probe_unavailable:'对端不支持或未开放本次测试',cancelled:'本次测试已取消'};
    for(const [id,name,help] of probeModes) {
      const event=records.get(id), details=event?.details || {}, state=liveState(run,event), row=document.createElement('tr'); row.dataset.probeMode=id;
      const title=document.createElement('td'),strong=document.createElement('strong'),small=document.createElement('small');strong.textContent=name;small.textContent=help;title.append(strong,small);row.append(title);
      const status=document.createElement('td');status.append(badge(...(stateLabels[state] || ['状态未知','muted'])));
      const path=document.createElement('small');
      path.textContent=details.path && details.path!=='unknown' ? routeName(details.path) : details.probe_path ? `${routeName(details.probe_path)}探测响应` : '路径待确认';
      if (['unavailable','error','failed'].includes(state)) path.textContent=details.reason || reasons[details.error_code] || event?.message || '尚无可用连接';
      status.append(path);row.append(status);
      const attempts=details.attempts == null ? Number(details.samples || 0)+Number(details.timeouts || 0) : Number(details.attempts);
      const values=[details.setup_ms == null ? '—' : duration(Number(details.setup_ms)),probeRTT(details.rtt_ms),`${probeRTT(details.rtt_p50_ms)} / ${probeRTT(details.rtt_p95_ms)}`,measured(details.echo_mib_s,' MiB/s',2),attempts ? `${Number(details.samples || 0)} / ${attempts}` : '—',`${byteCount(details.rx_bytes)} / ${byteCount(details.tx_bytes)}`];
      for(const value of values) {const cell=document.createElement('td');cell.className='diag-number';text(cell,value);row.append(cell);}
      body.append(row);
    }
  }
  const roles = {merchant:'协助端',customer:'求助端'};
  function networkEvents(run) {
    const source=[...(Array.isArray(run?.network_events)?run.network_events:[]),...events(run).filter(event=>event.stage?.startsWith('network.'))];
    const unique=new Map();
    for(const event of source)unique.set(`${eventRole(event,run)}|${event.stage}|${event.at}`,event);
    return [...unique.values()].sort((a,b)=>(new Date(a.at).valueOf()||0)-(new Date(b.at).valueOf()||0));
  }

  function eventRole(event, run) {
    if (roles[event.role]) return event.role;
    if (event.peer === true && roles[run.role]) return run.role === 'merchant' ? 'customer' : 'merchant';
    return roles[run.role] ? run.role : '';
  }
  function eventSource(event, run) { return event.peer === true ? '对端已认证上报' : eventRole(event, run) === run.role ? '本机记录' : '来源未标注'; }
  function flag(value, yes = '是', no = '否') { return value === true ? yes : value === false ? no : '未知'; }
  function dataText(value) { return value === undefined || value === null || value === '' ? '未知' : typeof value === 'object' ? JSON.stringify(value) : String(value); }
  function updateAge(value, peer) { if(peer===true)return `上报 ${date(value,true)}（对端时间）`; const age=Date.now()-new Date(value); return !Number.isFinite(age) ? '尚未上报' : age<0 ? `上报 ${date(value,true)}` : `上报 ${date(value,true)} · ${Math.floor(age/1000)<60 ? Math.floor(age/1000)+' 秒前' : Math.floor(age/60000)+' 分钟前'}`; }
  function displayPath(run) {
    const status=[...networkEvents(run)].reverse().find(event=>['network.path','network.path.status'].includes(event.stage) && event.details?.path_evidence==='server_status');
    const actual=currentPath(status);
    if(actual)return `${routeName(actual)}（隧道状态）`;
    const probe=[...networkEvents(run)].reverse().find(event=>event.stage==='network.probe');
    if(probe || backend(run)==='tailcat')return `${routeName(probe?.details?.probe_path || latest(run)?.selected)}（探测响应）`;
    return routeName(latest(run)?.selected);
  }
  function currentPath(event) {
    const details=event?.details;
    if (!details || details.path_evidence !== 'server_status') return null;
    if (typeof details.cur_addr === 'string' && details.cur_addr.trim()) return 'direct';
    if (details.relay !== undefined && details.relay !== null && details.relay !== '' && details.relay !== false && details.relay !== 0) return 'relay';
    return null;
  }
  function appendField(list, title, value) { const term=document.createElement('dt'), description=document.createElement('dd'); term.textContent=title;description.textContent=value;list.append(term,description); }
  function renderNetwork(run) {
    const cards=el('network-cards'), assessment=el('network-evidence');cards.replaceChildren();assessment.replaceChildren();
    const observations={};
    for(const role of Object.keys(roles)) {
      const roleEvents=networkEvents(run).filter(event=>eventRole(event,run)===role), network=roleEvents.filter(event=>event.stage?.startsWith('network.'));
      const result=[...network].reverse().find(event=>event.stage==='network.netcheck.result'), failure=[...network].reverse().find(event=>event.stage==='network.netcheck.failure'), start=[...network].reverse().find(event=>event.stage==='network.netcheck.start');
      const probe=[...network].reverse().find(event=>event.stage==='network.probe'), path=[...network].reverse().find(event=>['network.path','network.path.status'].includes(event.stage) && event.details?.path_evidence==='server_status');
      const logs=network.filter(event=>event.stage==='network.log'||event.stage?.startsWith('network.discovery.'));
      const coverage=[...network].reverse().find(event=>event.stage==='network.observation.coverage');
      const endpoints=[...network].reverse().find(event=>event.stage==='network.discovery.endpoints' && Number.isFinite(event.details?.endpoint_count));
      const relay=[...network].reverse().find(event=>event.stage==='network.relay.connected');
      observations[role]={result,probe,path,logs,network};
      const card=document.createElement('section');card.className='diag-network-card';card.dataset.role=role;
      const heading=document.createElement('div');heading.className='diag-network-card-heading';const title=document.createElement('h5');title.textContent=roles[role];
      const newest=network.at(-1), state=!network.length ? '等待上报' : result ? '已收到网络检查' : failure ? '检查未完成' : start ? '检查中' : '已收到网络日志';
      heading.append(title,badge(state,result?'success':network.length?'pending':'untested'));card.append(heading);
      const source=document.createElement('p');source.className='diag-muted';source.textContent=newest ? eventSource(newest,run)+' · '+updateAge(newest.at,newest.peer) : '尚未收到该端遥测，不能据此判断网络被阻断。';card.append(source);
      const list=document.createElement('dl');list.className='diag-network-fields';const details=result?.details || {};
      appendField(list,'UDP 响应',flag(details.udp,'收到（独立探测）','未收到（独立探测）'));
      appendField(list,'IPv4',`响应 ${flag(details.ipv4)} / 可发送 ${flag(details.ipv4_can_send)}`);
      appendField(list,'IPv6',`响应 ${flag(details.ipv6)} / 可发送 ${flag(details.ipv6_can_send)}`);
      appendField(list,'NAT 映射',flag(details.mapping_varies_by_dest_ip,'观察到随目标变化','未观察到随目标变化'));
      appendField(list,'端口映射服务',`UPnP ${flag(details.upnp)} · PMP ${flag(details.pmp)} · PCP ${flag(details.pcp)}`);
      appendField(list,'公网 IPv4 / IPv6',`${dataText(details.global_v4)} / ${dataText(details.global_v6)}`);
      appendField(list,'偏好 DERP 区域',dataText(details.preferred_derp));
      appendField(list,'DERP 连接记录',relay ? (relay.message || dataText(relay.details)) : '尚未上报');
      appendField(list,'已记录端点数',endpoints ? String(endpoints.details.endpoint_count)+'（来自端点日志）' : '未知 · 尚无明确计数');
      appendField(list,'日志观察覆盖',coverage ? (coverage.message || dataText(coverage.details)) : '尚未上报，缺少日志不等于没有端点交换');
      appendField(list,'探测响应路径',probe ? `${routeName(probe.details?.probe_path)} · ${rtt(probe.details?.rtt_ms)}（非业务路径证明）` : '未知 · 尚无响应记录');
      appendField(list,'直连探测响应端点',dataText(probe?.details?.direct_endpoint));
      appendField(list,'探测 DERP 区域',probe ? [probe.details?.derp_region_id,probe.details?.derp_region_code].filter(value=>value!==undefined&&value!==null&&value!=='').map(dataText).join(' / ') || '未知' : '未知');
      appendField(list,'隧道实际路径',path ? `${currentPath(path) ? routeName(currentPath(path)) : '未知'}（隧道状态）` : '未知 · 尚无隧道状态');
      appendField(list,'实际远端地址',dataText(path?.details?.cur_addr));
      appendField(list,'隧道中继 / 收发字节',path ? `${dataText(path.details?.relay)} / 接收 ${dataText(path.details?.rx_bytes)} · 发送 ${dataText(path.details?.tx_bytes)}` : '未知');
      appendField(list,'最近握手',dataText(path?.details?.last_handshake));
      appendField(list,'端点 / 打洞过程日志',logs.length ? `已记录 ${logs.length} 条；在下方按来源查看` : '尚无过程记录');
      card.append(list);
      if(failure && (!result || new Date(failure.at)>new Date(result.at))) { const message=document.createElement('p');message.className='diag-network-warning';message.textContent='最近网络检查未完成：'+(failure.error || failure.message || '原因未上报')+'。这不等同于 UDP 被阻断。';card.append(message); }
      cards.append(card);
    }
    const facts=[],leads=[],missing=[];
    let actualDirect=false;
    for(const role of Object.keys(roles)) {
      const observed=observations[role],details=observed.result?.details;
      if(!observed.result) missing.push(`${roles[role]}尚无完整网络检查结果；缺失遥测不等于网络被阻断。`);
      if(details?.udp===true) facts.push(`${roles[role]}独立网络检查收到了 UDP 响应。`);
      if(details?.udp===false) {facts.push(`${roles[role]}独立网络检查未收到 UDP 响应。`);leads.push(`${roles[role]}可重复网络检查并对照服务可达性；单次未响应不能定位防火墙或 NAT 原因。`);}
      if(details?.mapping_varies_by_dest_ip===true) leads.push(`${roles[role]}观察到映射随目标变化，可能增加直连难度；不能仅凭此认定对称 NAT。`);
      const actual=currentPath(observed.path);
      if(actual==='direct'){actualDirect=true;facts.push(`${roles[role]}隧道状态已确认直连${observed.path.details.cur_addr ? '，远端 '+observed.path.details.cur_addr : ''}；DERP 探测响应不会推翻这条证据。`);}
      if(actual==='relay')facts.push(`${roles[role]}本次隧道状态显示中继；探测响应路径单独列出。`);
      if(observed.logs.length)facts.push(`${roles[role]}已保留 ${observed.logs.length} 条端点 / 打洞过程日志。`);
    }
    if(!observations.customer.path)missing.push('尚无求助端隧道状态，不能只凭 DERP 探测响应判断业务流量经中继。');
    if(!observations.merchant.logs.length || !observations.customer.logs.length)missing.push('端点交换或打洞过程记录尚不完整；需对照两端时间线，不能由缺少日志推断未交换端点。');
    if(!actualDirect && observations.merchant.result?.details?.udp===true && observations.customer.result?.details?.udp===true)leads.push('两端 UDP 检查均有响应，但尚无实际直连证据；原因仍未确定，下一步对照端点交换、打洞日志与探测响应。');
    if(actualDirect)leads.push('已有隧道直连证据；若仍有性能问题，请对照实际链路采样，避免把 DERP 探测响应当作直连失败。');
    for(const [title,lines] of [['已确认事实',facts],['排查线索',leads],['尚缺信息',missing]]) {
      const group=document.createElement('section'),heading=document.createElement('h5'),list=document.createElement('ul');heading.textContent=title;
      for(const line of lines.length?lines:[title==='尚缺信息'?'当前没有上述额外缺失项。':title==='排查线索'?'暂无进一步线索。':'暂无足够证据。']) {const item=document.createElement('li');item.textContent=line;list.append(item);}group.append(heading,list);assessment.append(group);
    }
  }

  function renderRuns() {
    if (!snapshot.runs.some(run => run.id === selectedID)) selectedID = snapshot.runs[0]?.id || '';
    const picker = el('run'); picker.replaceChildren();
    for (const run of snapshot.runs) { const option = document.createElement('option'); option.value = run.id; option.textContent = `${date(run.started, true)} · ${labels[effectiveMode(run)] || effectiveMode(run)} · ${outcome(run)[0]}`; picker.append(option); }
    picker.value = selectedID; picker.disabled = !selectedID; el('copy-run').disabled = !selectedID;
    const run = selectedRun(); renderLive(currentLiveRun()); el('empty').hidden = !!run; el('detail').hidden = !run; if (!run) return;
    const last = latest(run), summary = el('summary'); summary.replaceChildren();
    for (const [label, value] of [['连接结果',outcome(run)[0]], ['后端 / 路径依据',`${backend(run)} / ${displayPath(run)}`], ['建链耗时',connectionTime(run)], ['最近 RTT',rtt(last?.rtt_ms)]]) { const item = document.createElement('div'), title = document.createElement('span'), number = document.createElement('strong'); title.textContent = label; number.textContent = value; item.append(title, number); summary.append(item); }
    text(el('meta'), `记录 ${run.id} · ${run.role || '—'} · 本机选择 ${labels[run.mode] || run.mode || '自动'} · 协商方案 ${labels[effectiveMode(run)] || effectiveMode(run)} · ${run.os || '—'} / ${run.arch || '—'} · ${run.go_version || 'Go 版本未上报'} · 开始 ${date(run.started,true)}${run.ended ? ' · 结束 ' + date(run.ended,true) : ''}`);
    renderNetwork(run);
    const retained=[];
    if(Number(run.events_dropped)>0)retained.push(`较早的 ${run.events_dropped} 条阶段日志已超出保留数量；当前显示最近 ${events(run).length} 条，网络检查与最新路径摘要仍单独保留。`);
    if(Number(run.samples_dropped)>0)retained.push(`较早的 ${run.samples_dropped} 条路径采样已超出保留数量。`);
    if(Number(run.issues_dropped)>0)retained.push(`较早的 ${run.issues_dropped} 条问题备注已超出保留数量。`);
    el('retention').hidden=!retained.length;text(el('retention'),retained.join(' '));
    const ledger = el('ledger'); ledger.replaceChildren();
    for (const event of events(run).filter(event=>roleFilter==='all'||eventRole(event,run)===roleFilter)) { const item = document.createElement('li'), time = document.createElement('time'), code = document.createElement('code'), content = document.createElement('span'); time.textContent = `${date(event.at)} · +${duration(new Date(event.at) - new Date(run.started))}`; time.dateTime = event.at; code.textContent = `${roles[eventRole(event,run)] || '来源未标注'} · ${eventSource(event,run)} / ${event.stage || '阶段'}`; content.textContent = [event.message,event.error,event.details ? JSON.stringify(event.details) : ''].filter(Boolean).join(' · ') || '—'; if (event.error) item.className = 'diag-event-error'; item.append(time,code,content); ledger.append(item); }
    if (!ledger.children.length) { const item = document.createElement('li'); item.textContent = roleFilter==='all' ? '等待连接阶段上报…' : '该端尚无记录；缺少遥测不表示网络被阻断。'; ledger.append(item); }
    el('failure').hidden = !run.failure; text(el('failure'), run.failure || '');
    const actions = {
      turn_not_configured:'配置对应传输方式的 TURN URL 和凭据后重试。',
      timeout:'核对两端 UDP / 防火墙设置，以及 DERP / TURN 服务是否可达，再对照其他方案测试。',
      mode_conflict:'将一端设为“自动”，或将两端设为相同的强制测试方案，再重新配对。',
      peer_upgrade_required:'更新两端客户端后，重新配对并测试。',
      tailcat_unavailable:'检查 DERP 服务可达性，再用 WebRTC 方案进行对照测试。',
      coordinator_rejected:'核对协调服务准入配置、创建凭据和配对服务状态。'
    };
    const failureEvent = [...events(run)].reverse().find(event => event.details?.error_code && (event.error || /failed|error|rejected|abort/.test(event.stage || '')));
    const code = failureEvent?.details?.error_code;
    const next = actions[code] ? [`${code}：${actions[code]}`] : [];
    if (last?.selected === 'relay' && Number(last.rtt_ms) >= 150) next.push(backend(run)==='tailcat' ? `该次中继探测 RTT 为 ${rtt(last.rtt_ms)}，不证明业务正经中继；性能排查请对照隧道实际路径。` : `该次中继 RTT 为 ${rtt(last.rtt_ms)}；可对照其他方案，或测试更近的中继节点。`);
    el('next-step').hidden = !next.length;
    text(el('next-step'), next.length ? '下一步排查 · ' + next.join(' ') : '');
    const values = samples(run).filter(s => ['direct','relay'].includes(s.selected) && Number(s.rtt_ms) > 0).map(s => Number(s.rtt_ms)).sort((a,b) => a-b);
    const middle = Math.floor(values.length/2), median = values.length % 2 ? values[middle] : (values[middle-1]+values[middle])/2;
    text(el('stats'), values.length ? `${values.length} 个有效样本 · 最低 ${rtt(values[0])} · 中位数 ${rtt(median)} · 最高 ${rtt(values.at(-1))}` : '暂无有效 RTT 样本。链路探测数据到达后显示。');
    const rows = el('samples'); rows.replaceChildren();
    for (const sample of [...samples(run)].reverse()) { const row = document.createElement('tr'); for (const value of [date(sample.at),routeName(sample.selected),rtt(sample.rtt_ms),sample.direct?.available ? rtt(sample.direct.rtt_ms) : '—',sample.relay?.available ? rtt(sample.relay.rtt_ms) : '—',`直 ${sample.direct?.timeouts ?? '—'} / 中 ${sample.relay?.timeouts ?? '—'}`]) { const cell=document.createElement('td'); text(cell,value); row.append(cell); } rows.append(row); }
    if (!rows.children.length) { const row = document.createElement('tr'), cell = document.createElement('td'); cell.colSpan=6; cell.textContent='尚无采样'; row.append(cell); rows.append(row); }
    const issues = el('issues'); issues.replaceChildren();
    for (const issue of run.issues || []) { const item = document.createElement('p'), time=document.createElement('time'), note=document.createElement('span'); time.textContent=date(issue.at,true); note.textContent=issue.note; item.append(time,note); issues.append(item); }
    if (!issues.children.length) text(issues,'暂无问题记录。可在下方添加本次测试的现象和跟进事项。');
    text(el('raw'),JSON.stringify(run,null,2));
  }
  async function refresh() {
    if (!dialog.open || loading) return; loading=true; const own=generation; pending=new AbortController();
    try { const value=await request('',undefined,pending.signal); if (own!==generation) return; snapshot={...value,runs:Array.isArray(value.runs)?value.runs:[]}; if (!modeDirty) el('mode').value=snapshot.mode||'auto'; modeHelp(); renderMatrix(); renderRuns(); text(el('updated'),`更新于 ${new Date().toLocaleTimeString()} · 每 2 秒刷新`); message(value.storage_error ? '记录保存异常：'+value.storage_error : '',true); }
    catch(error) { if (own===generation && error.name!=='AbortError') message('诊断数据读取失败：'+error.message,true); }
    finally { if (own===generation) {loading=false;pending=null;} }
  }
  function report(run) { return JSON.stringify({exported_at:new Date().toISOString(),scope:'真实协助连接记录及已上报的两端网络探测；独立网络检查、探测响应与隧道实际路径分别记录',...(run ? {run} : snapshot)},null,2); }
  async function copy(value) {
    try { if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable'); await navigator.clipboard.writeText(value); message('报告已复制'); return; } catch (_) {}
    const area=el('manual-text'); area.value=value; el('manual').hidden=false; el('manual').open=true; area.focus(); area.select();
    let copied=false; try {copied=document.execCommand('copy');} catch (_) {}
    if(copied) {el('manual').hidden=true;message('报告已复制');} else message('自动复制不可用，报告已选中，请按 Ctrl+C（Mac：⌘C）复制。');
  }
  function close() {dialog.close();}
  for (const entry of entries) { entry.setAttribute('aria-haspopup','dialog'); entry.setAttribute('aria-controls',dialog.id); entry.title='打开连接诊断与测试记录'; entry.addEventListener('click',() => {if(dialog.open)return;openedBy=entry;generation++;modeDirty=false;message('');message('',true);dialog.showModal();refresh();timer=setInterval(refresh,2000);}); }
  el('close').onclick=close;
  dialog.addEventListener('cancel',event=>{event.preventDefault();close();});
  dialog.addEventListener('close',()=>{generation++;clearInterval(timer);timer=null;pending?.abort();pending=null;loading=false;openedBy?.focus();});
  el('refresh').onclick=refresh;
  el('mode').onchange=()=>{modeDirty=true;modeHelp();};
  el('role-filter').onchange=()=>{roleFilter=el('role-filter').value;renderRuns();};
  el('run').onchange=()=>{selectedID=el('run').value;el('note').value='';renderRuns();};
  el('apply').onclick=async()=>{const button=el('apply');button.disabled=true;try{await request('/mode',{mode:el('mode').value});modeDirty=false;message('方案已应用到下次连接。当前会话保持不变；结束后使用新配对码测试。');await refresh();}catch(error){message(error.message,true);}finally{button.disabled=false;}};
  el('save-note').onclick=async()=>{const run=selectedRun(),note=el('note').value.trim();if(!run||!note){message('请选择连接记录并填写问题说明。',true);return;}const button=el('save-note');button.disabled=true;try{await request('/note',{id:run.id,note});el('note').value='';message('问题记录已保存');await refresh();}catch(error){message(error.message,true);}finally{button.disabled=false;}};
  el('copy-all').onclick=()=>copy(report());
  el('copy-run').onclick=()=>{const run=selectedRun();if(run)copy(report(run));};
  el('download').onclick=()=>{const blob=new Blob([report()],{type:'application/json;charset=utf-8'}),url=URL.createObjectURL(blob),anchor=document.createElement('a');anchor.href=url;anchor.download='PairShell-connection-diagnostics-'+new Date().toISOString().replace(/[:.]/g,'-')+'.json';document.body.append(anchor);anchor.click();anchor.remove();setTimeout(()=>URL.revokeObjectURL(url),1000);};
  modeHelp(); renderMatrix();renderRuns();
})();
