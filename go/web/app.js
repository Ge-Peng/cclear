'use strict';

const TOKEN = new URLSearchParams(location.search).get('token') || '';

const $ = (s, r = document) => r.querySelector(s);
const el = (tag, cls, text) => {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text != null) n.textContent = text;
  return n;
};

const state = {
  cats: [],
  nodes: new Map(),
  selected: new Set(),
  scanning: false,
  busy: false,
  bigRows: [],
};

function fmtBytes(n) {
  n = Number(n) || 0;
  if (n <= 0) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let f = n;
  while (f >= 1024 && i < u.length - 1) { f /= 1024; i++; }
  return (i === 0 ? Math.round(f) : f.toFixed(f >= 100 ? 0 : f >= 10 ? 1 : 2)) + ' ' + u[i];
}

function fmtTime(ts) {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  const p = (x) => String(x).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function log(text, level = '') {
  const box = $('#log');
  const line = el('div', 'log-line ' + level);
  const now = new Date();
  const p = (x) => String(x).padStart(2, '0');
  line.appendChild(el('span', 't', `${p(now.getHours())}:${p(now.getMinutes())}:${p(now.getSeconds())}`));
  line.appendChild(el('span', null, text));
  box.appendChild(line);
  while (box.childElementCount > 600) box.removeChild(box.firstChild);
  box.scrollTop = box.scrollHeight;
}

async function api(path, opts = {}) {
  const url = path + (path.includes('?') ? '&' : '?') + 'token=' + encodeURIComponent(TOKEN);
  const res = await fetch(url, opts);
  if (!res.ok) throw new Error('HTTP ' + res.status);
  return res.json();
}

async function stream(path, body, onMsg) {
  const url = path + (path.includes('?') ? '&' : '?') + 'token=' + encodeURIComponent(TOKEN);
  const res = await fetch(url, body === null ? {} : {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    let msg = 'HTTP ' + res.status;
    try { const j = await res.json(); if (j.error) msg = j.error; } catch (_) {}
    throw new Error(msg);
  }
  const reader = res.body.getReader();
  const dec = new TextDecoder();
  let buf = '';
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += dec.decode(value, { stream: true });
    let idx;
    while ((idx = buf.indexOf('\n\n')) >= 0) {
      const chunk = buf.slice(0, idx);
      buf = buf.slice(idx + 2);
      for (const line of chunk.split('\n')) {
        if (!line.startsWith('data: ')) continue;
        try { onMsg(JSON.parse(line.slice(6))); } catch (_) {}
      }
    }
  }
}

/* ---------------- 顶栏 ---------------- */

function paintDisk(disk) {
  if (!disk || !disk.total) return;
  const used = disk.total - disk.free;
  const pct = Math.max(0, Math.min(100, (used / disk.total) * 100));
  $('#diskText').innerHTML =
    `C 盘 已用 <b>${fmtBytes(used)}</b> / ${fmtBytes(disk.total)} · 可用 <b>${fmtBytes(disk.free)}</b>`;
  $('#diskPct').textContent = pct.toFixed(0) + '%';
  const fill = $('#diskFill');
  fill.style.width = pct + '%';
  fill.className = pct > 92 ? 'crit' : pct > 82 ? 'warn' : '';
}

async function loadState() {
  try {
    const s = await api('/api/state');
    paintDisk(s.disk);
    $('#ver').textContent = 'v' + s.version;
    const b = $('#adminBadge');
    if (s.admin) {
      b.className = 'badge ok';
      b.textContent = '管理员权限';
      $('#btnElevate').classList.add('hide');
    } else {
      b.className = 'badge bad';
      b.textContent = '普通权限';
      $('#btnElevate').classList.remove('hide');
    }
  } catch (e) {
    log('读取状态失败：' + e.message, 'err');
  }
}

/* ---------------- 分类渲染 ---------------- */

const GROUP_TITLE = {
  safe: ['安全清理', '默认勾选，删的都是可以再生成的缓存'],
  adv: ['进阶清理', '占用大但可能有副作用，请看清说明再勾'],
  view: ['仅查看', '个人数据或虚拟磁盘，只统计不删除'],
};

function renderGroups() {
  const wrap = $('#groups');
  wrap.textContent = '';
  const onlySafe = $('#chkOnlySafe').checked;
  for (const g of ['safe', 'adv', 'view']) {
    const list = state.cats.filter((c) => c.group === g);
    if (!list.length) continue;
    if (onlySafe && g === 'adv') continue;
    const sec = el('div', 'group');
    const head = el('div', 'group-head');
    head.appendChild(el('b', null, GROUP_TITLE[g][0]));
    head.appendChild(el('span', null, GROUP_TITLE[g][1]));
    head.appendChild(el('span', 'line'));
    sec.appendChild(head);

    for (const c of list) {
      const card = el('div', 'card');
      const chkBox = el('label', 'chk');
      let input = null;
      if (c.kind !== 'report') {
        input = document.createElement('input');
        input.type = 'checkbox';
        input.checked = !!c.default;
        input.addEventListener('change', () => {
          if (input.checked) state.selected.add(c.id); else state.selected.delete(c.id);
          card.classList.toggle('off', !input.checked);
          updateCleanButton();
        });
        chkBox.appendChild(input);
        if (c.default) state.selected.add(c.id);
        if (!c.default) card.classList.add('off');
      }
      card.appendChild(chkBox);

      const info = el('div', 'info');
      const name = el('div', 'name', c.name);
      if (c.risk === 1) name.appendChild(el('span', 'tag r1', '注意'));
      if (c.risk === 2) name.appendChild(el('span', 'tag r2', '谨慎'));
      if (c.admin) name.appendChild(el('span', 'tag adm', '管理员'));
      if (c.kind === 'report') name.appendChild(el('span', 'tag view', '只读'));
      info.appendChild(name);
      info.appendChild(el('div', 'desc', c.desc));
      card.appendChild(info);

      const size = el('div', 'size scanning', '未扫描');
      card.appendChild(size);

      const acts = el('div', 'acts');
      if (c.kind !== 'report') {
        const btn = el('button', 'mini', '清理此项');
        btn.addEventListener('click', () => doClean([c.id]));
        acts.appendChild(btn);
      }
      const rev = el('button', 'mini', '定位');
      rev.addEventListener('click', () => revealFirst(c));
      acts.appendChild(rev);
      card.appendChild(acts);

      sec.appendChild(card);
      state.nodes.set(c.id, { card, input, size, cat: c });
    }
    wrap.appendChild(sec);
  }
  updateCleanButton();
}

function updateCleanButton() {
  const n = state.selected.size;
  const btn = $('#btnClean');
  btn.textContent = `清理选中 (${n})`;
  btn.disabled = n === 0 || state.busy;
  $('#btnOneKey').disabled = state.busy;
  $('#btnScan').disabled = state.busy;
}

function setSize(id, text, cls) {
  const n = state.nodes.get(id);
  if (!n) return;
  n.size.textContent = text;
  if (cls !== undefined) n.size.className = 'size ' + cls;
}

async function revealFirst(c) {
  try {
    await api('/api/reveal', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: c.id }),
    });
  } catch (e) {
    log('定位失败：' + (e.message || '目录不存在'), 'warn');
  }
}

/* ---------------- 扫描 ---------------- */

async function doScan() {
  if (state.busy) return;
  state.busy = true;
  updateCleanButton();
  $('#scanStat').textContent = '扫描中…';
  for (const [, n] of state.nodes) {
    n.card.classList.remove('done');
    if (n.size.textContent === '未扫描' || n.size.textContent === '未发现') continue;
    n.size.textContent = '扫描中…';
    n.size.className = 'size scanning';
  }
  let found = 0;
  let scanned = 0;
  try {
    await stream('/api/scan', null, (m) => {
      if (m.type === 'begin') log(`开始扫描，共 ${m.total} 个分类`, 'info');
      if (m.type === 'cat') {
        scanned++;
        const n = state.nodes.get(m.id);
        if (n) {
          if (!m.available && !m.unknown) {
            setSize(m.id, '未发现', 'zero');
          } else if (m.unknown) {
            setSize(m.id, '按实际释放', 'zero');
          } else {
            setSize(m.id, fmtBytes(m.size), m.size > 0 ? '' : 'zero');
          }
          if (m.size > 0) {
            n.card.title = `共 ${m.count.toLocaleString()} 个文件`;
          }
        }
        found += m.size || 0;
        $('#scanStat').textContent = `已扫描 ${scanned} 项，累计 ${fmtBytes(found)}`;
      }
      if (m.type === 'done') {
        paintDisk(m.disk);
        $('#scanStat').textContent = `扫描完成：可清理约 ${fmtBytes(m.totalSize)}`;
        log(`扫描完成，可清理约 ${fmtBytes(m.totalSize)}`, 'ok');
      }
      if (m.type === 'error') log('扫描出错：' + m.error, 'err');
    });
  } catch (e) {
    log('扫描失败：' + e.message, 'err');
    $('#scanStat').textContent = '扫描失败';
  }
  state.busy = false;
  updateCleanButton();
}

/* ---------------- 清理 ---------------- */

function namesOf(ids) {
  return ids.map((id) => (state.cats.find((c) => c.id === id) || {}).name).filter(Boolean);
}

async function doClean(ids) {
  if (state.busy) return;
  if (!ids.length) return;
  const list = namesOf(ids);
  const risky = ids.some((id) => {
    const c = state.cats.find((x) => x.id === id);
    return c && c.risk === 2;
  });
  const tip = `将清理以下 ${list.length} 项：\n\n${list.join('\n')}\n\n` +
    (risky ? '⚠ 其中包含「谨慎」级别项目，删除后不可恢复。\n\n' : '') +
    '继续？';
  if (!window.confirm(tip)) return;

  state.busy = true;
  updateCleanButton();
  log(`开始清理：${list.join('、')}`, 'info');
  let freed = 0;
  try {
    await stream('/api/clean', { ids }, (m) => {
      if (m.type === 'log') log(m.text, m.level || '');
      if (m.type === 'cat') {
        const n = state.nodes.get(m.id);
        if (m.error) {
          log(`${m.name} 失败：${m.error}`, 'err');
          if (n) n.size.textContent = '失败';
          return;
        }
        freed += m.freed || 0;
        if (n) {
          n.card.classList.add('done');
          n.size.textContent = m.freed > 0 ? '已释放 ' + fmtBytes(m.freed) : '已完成';
          n.size.className = 'size';
        }
      }
      if (m.type === 'done') {
        paintDisk(m.disk);
        log(`清理完成：释放 ${fmtBytes(m.freed)}，跳过 ${m.skipped} 个被占用文件`, 'ok');
        $('#scanStat').textContent = `本次释放 ${fmtBytes(m.freed)} · 当前可用 ${fmtBytes(m.disk.free)}`;
      }
    });
  } catch (e) {
    log('清理失败：' + e.message, 'err');
  }
  state.busy = false;
  updateCleanButton();
  // 清理后再扫一遍，刷新剩余量
  setTimeout(() => { if (!state.busy) doScan(); }, 300);
}

/* ---------------- 空间分析 ---------------- */

let ana = { root: [], top: [], big: [] };
let drillStack = [];
const drillCache = new Map();
const drillTook = new Map();

function rowFor(path, size, max, opts = {}) {
  const row = el('div', 'row');
  if (opts.check) {
    const c = document.createElement('input');
    c.type = 'checkbox';
    c.dataset.path = path;
    c.dataset.size = size;
    c.addEventListener('change', updateBigButton);
    row.appendChild(c);
  }
  const p = el('div', 'path', path);
  if (opts.drill) {
    p.classList.add('link');
    p.title = '点击查看下一级';
    p.addEventListener('click', (ev) => {
      ev.stopPropagation();
      drill(path);
    });
    row.classList.add('clickable');
    row.addEventListener('click', (ev) => {
      if (ev.target.closest('input,button')) return;
      drill(path);
    });
  }
  row.appendChild(p);
  const bar = el('div', 'bar');
  const fill = el('i');
  fill.style.width = Math.max(2, Math.min(100, (size / (max || 1)) * 100)) + '%';
  bar.appendChild(fill);
  row.appendChild(bar);
  row.appendChild(el('div', 'val', fmtBytes(size)));
  if (opts.actions) {
    const rev = el('button', 'mini', '定位');
    rev.addEventListener('click', () => api('/api/reveal', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    }).catch(() => {}));
    row.appendChild(rev);
  }
  return row;
}

function renderTopRows() {
  const box = $('#anaTop');
  box.textContent = '';
  $('#btnDrillBack').classList.toggle('hide', drillStack.length === 0);

  const cur = drillStack.length ? drillStack[drillStack.length - 1] : '';
  const title = $('#anaTopTitle');
  title.textContent = cur ? cur : '占用最大的子目录 ';
  if (!cur) {
    const hint = el('span', 'hint', '（前 40，点路径可下钻）');
    title.appendChild(hint);
  } else {
    const items = drillCache.get(cur) || [];
    const took = drillTook.get(cur);
    const total = items.reduce((s, x) => s + (x.size || 0), 0);
    const hint = el('span', 'hint',
      `${items.length} 项 · 合计 ${fmtBytes(total)}` + (took == null ? '' : ` · 统计耗时 ${(took / 1000).toFixed(2)}s`));
    title.appendChild(hint);
  }

  const list = cur ? (drillCache.get(cur) || []) : ana.top.slice(0, 40);
  if (!list.length) {
    box.appendChild(el('div', 'empty', '这个目录下没有可统计的内容'));
    return;
  }
  const max = Math.max(1, ...list.map((x) => x.size));
  for (const d of list) {
    box.appendChild(rowFor(d.path, d.size, max, { actions: true, drill: !!d.dir }));
  }
}

async function drill(path) {
  if (state.busy) return;
  const cached = drillCache.get(path);
  if (cached) {
    drillStack.push(path);
    renderTopRows();
    log(`下钻 ${path}（命中缓存，${cached.length} 项）`, 'info');
    return;
  }
  state.busy = true;
  updateCleanButton();
  const box = $('#anaTop');
  box.textContent = '';
  const tip = el('div', 'empty', `正在统计 ${path} …`);
  box.appendChild(tip);
  log(`下钻 ${path}`, 'info');

  const t0 = Date.now();
  const started = new Date();
  const timer = setInterval(() => {
    tip.textContent = `正在统计 ${path} …  已用 ${((Date.now() - t0) / 1000).toFixed(1)}s`;
  }, 100);
  tip.textContent = `正在统计 ${path} …  已用 0.0s`;

  try {
    const r = await api('/api/ls', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    });
    clearInterval(timer);
    const items = (r.items || []).filter((x) => x.dir || x.size > 0);
    const tookMs = typeof r.took === 'number' ? r.took : Date.now() - t0;
    drillCache.set(r.path, items);
    drillTook.set(r.path, tookMs);
    drillStack.push(r.path);
    renderTopRows();
    const secs = (tookMs / 1000).toFixed(2);
    $('#anaStat').textContent =
      `下钻完成：${r.path} · ${items.length} 项 · 统计耗时 ${secs}s（${started.toTimeString().slice(0, 8)} 发起）`;
    log(`统计完成：${r.path}，${items.length} 项，合计 ${fmtBytes(r.total || 0)}，耗时 ${secs}s`, 'ok');
  } catch (e) {
    clearInterval(timer);
    log('统计失败：' + e.message, 'err');
    renderTopRows();
  }
  state.busy = false;
  updateCleanButton();
}

function drillBack() {
  if (!drillStack.length) return;
  drillStack.pop();
  renderTopRows();
}

function renderAnalysis() {
  drillStack = [];
  drillCache.clear();
  drillTook.clear();
  const maxRoot = Math.max(1, ...ana.root.map((x) => x.size));
  const boxRoot = $('#anaRoot');
  boxRoot.textContent = '';
  for (const d of ana.root.slice(0, 12)) {
    boxRoot.appendChild(rowFor(d.path, d.size, maxRoot, { actions: !!d.dir, drill: !!d.dir }));
  }
  renderTopRows();
  renderBig();
}

function renderBig() {
  const box = $('#bigList');
  box.textContent = '';
  if (!ana.big.length) {
    box.appendChild(el('div', 'empty', '没有发现 100MB 以上的文件。'));
    updateBigButton();
    return;
  }
  for (const f of ana.big) {
    const row = rowFor(f.path, f.size, ana.big[0].size, { check: true, actions: true });
    const meta = el('div', 'meta', fmtTime(f.mtime));
    row.querySelector('.path').appendChild(meta);
    box.appendChild(row);
  }
  updateBigButton();
}

function updateBigButton() {
  const n = document.querySelectorAll('#bigList input[type=checkbox]:checked').length;
  const btn = $('#btnDelBig');
  btn.textContent = `删除选中 (${n})`;
  btn.disabled = n === 0 || state.busy;
}

async function doAnalyze() {
  if (state.busy) return;
  state.busy = true;
  updateCleanButton();
  updateBigButton();
  const bars = [$('#anaProgress')];
  bars.forEach((b) => (b.style.width = '0%'));
  document.querySelector('.progress').classList.remove('hide');
  $('#anaStat').textContent = '正在遍历 C 盘…';
  $('#bigStat').textContent = '正在遍历 C 盘…';
  const t0 = Date.now();
  try {
    await stream('/api/analyze', null, (m) => {
      if (m.type === 'progress') {
        const pct = Math.min(96, (1 - Math.exp(-m.files / 500000)) * 100);
        $('#anaProgress').style.width = pct.toFixed(1) + '%';
        $('#anaStat').textContent =
          `已扫描 ${m.files.toLocaleString()} 个文件 · ${fmtBytes(m.bytes)} · ${(m.took / 1000).toFixed(1)}s`;
      }
      if (m.type === 'error') log('分析失败：' + m.error, 'err');
      if (m.type === 'done') {
        ana = { root: m.root || [], top: m.top || [], big: m.big || [] };
        renderAnalysis();
        paintDisk(m.disk);
        $('#anaProgress').style.width = '100%';
        setTimeout(() => document.querySelector('.progress').classList.add('hide'), 700);
        $('#anaStat').textContent =
          `完成：${m.files.toLocaleString()} 个文件，共 ${fmtBytes(m.bytes)}，用时 ${(m.took / 1000).toFixed(1)}s`;
        $('#bigStat').textContent = `共 ${ana.big.length} 个 100MB 以上文件，合计 ${fmtBytes(ana.big.reduce((s, f) => s + f.size, 0))}`;
        log(`空间分析完成，用时 ${((Date.now() - t0) / 1000).toFixed(1)}s`, 'ok');
      }
    });
  } catch (e) {
    log('分析失败：' + e.message, 'err');
    $('#anaStat').textContent = '分析失败';
  }
  state.busy = false;
  updateCleanButton();
  updateBigButton();
}

async function doDeleteBig() {
  const boxes = [...document.querySelectorAll('#bigList input[type=checkbox]:checked')];
  if (!boxes.length) return;
  const paths = boxes.map((b) => b.dataset.path);
  const total = boxes.reduce((s, b) => s + Number(b.dataset.size), 0);
  if (!window.confirm(`确认永久删除这 ${paths.length} 个文件？\n共 ${fmtBytes(total)}\n\n此操作不可恢复，不会进回收站。`)) return;
  state.busy = true;
  updateBigButton();
  try {
    const r = await api('/api/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ paths }),
    });
    log(`删除 ${r.deleted} 个文件，释放 ${fmtBytes(r.freed)}`, 'ok');
    if (r.failed && r.failed.length) {
      log(`${r.failed.length} 个文件未能删除（被占用或无权限）`, 'warn');
      r.failed.slice(0, 5).forEach((f) => log('  ' + f.path + ' → ' + f.error, 'warn'));
    }
    ana.big = ana.big.filter((f) => !paths.includes(f.path));
    renderBig();
    await loadState();
    $('#bigStat').textContent = `共 ${ana.big.length} 个 100MB 以上文件`;
  } catch (e) {
    log('删除失败：' + e.message, 'err');
  }
  state.busy = false;
  updateBigButton();
}

/* ---------------- 设置 ---------------- */

async function openSettings() {
  $('#modal').classList.remove('hide');
  $('#modalTitle').textContent = '排除目录';
  try {
    const s = await api('/api/settings');
    $('#modalText').value = (s.exclusions || []).join('\n');
  } catch (e) {
    $('#modalText').value = '';
  }
}

async function saveSettings() {
  const lines = $('#modalText').value.split('\n').map((x) => x.trim()).filter(Boolean);
  try {
    await api('/api/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ exclusions: lines }),
    });
    log(`已保存 ${lines.length} 个排除目录`, 'ok');
  } catch (e) {
    log('保存失败：' + e.message, 'err');
  }
  $('#modal').classList.add('hide');
}

/* ---------------- 辅助功能 ---------------- */

const assist = { menu: [], apps: [], menuLoaded: false, appsLoaded: false, classic: false, backupDir: '' };

function assistRow(item) {
  const row = el('div', 'assist-item');
  const main = el('div', 'main');
  const lbl = el('div', 'lbl', item.label || '(未命名)');

  if (item.kind === 'app') {
    lbl.appendChild(el('span', 'tag adm', item.hive));
    if (item.publisher) {
      const pub = item.publisher.length > 18 ? item.publisher.slice(0, 18) + '…' : item.publisher;
      lbl.appendChild(el('span', 'tag view', pub));
    }
  } else {
    lbl.appendChild(el('span', 'tag adm', item.category || ''));
    if (item.system) lbl.appendChild(el('span', 'tag view', '系统自带'));
  }
  if (item.status === 'missing') lbl.appendChild(el('span', 'tag r2', '失效'));
  if (item.status === 'warn') lbl.appendChild(el('span', 'tag r1', '可疑'));
  if (item.version) lbl.appendChild(el('span', 'hint', 'v' + item.version));

  main.appendChild(lbl);
  const detail = (item.detail || '').trim();
  const extra = (item.extra || '').trim();
  if (detail) main.appendChild(el('div', 'meta', detail));
  // 解析出来的路径若已包含在上面的命令行里，就不再重复一行
  if (extra && !detail.toLowerCase().includes(extra.toLowerCase())) {
    main.appendChild(el('div', 'meta dim', extra));
  }
  row.appendChild(main);

  const del = el('button', 'mini del', '删除');
  del.addEventListener('click', () => deleteAssist([item]));
  row.appendChild(del);
  return row;
}

function renderMenu() {
  const box = $('#menuList');
  box.textContent = '';
  const only = $('#chkMenuBroken').checked;
  const list = assist.menu.filter((i) => !only || i.status === 'missing');
  if (!list.length) {
    box.appendChild(el('div', 'empty', only ? '没有失效的菜单项，右键菜单很干净' : '没有找到菜单项'));
    return;
  }
  for (const it of list) box.appendChild(assistRow(it));
}

function renderApps() {
  const box = $('#appList');
  box.textContent = '';
  const only = $('#chkAppBroken').checked;
  const list = assist.apps.filter((i) => !only || i.status === 'missing');
  if (!list.length) {
    box.appendChild(el('div', 'empty', only ? '没有失效条目，应用列表是干净的' : '没有找到条目'));
    return;
  }
  for (const it of list) box.appendChild(assistRow(it));
}

function brokenItems() {
  return [...assist.menu, ...assist.apps].filter((i) => i.status === 'missing');
}

function updatePurge() {
  const n = brokenItems().length;
  const btn = $('#btnPurgeBroken');
  btn.textContent = `清理全部失效项 (${n})`;
  btn.disabled = n === 0 || state.busy;
}

async function loadMenu() {
  log('扫描右键菜单…', 'info');
  try {
    const r = await api('/api/assist/menu');
    assist.menu = r.items || [];
    assist.menuLoaded = true;
    $('#menuHint').textContent = `${assist.menu.length} 项，失效 ${r.missing} 项`;
    renderMenu();
    updatePurge();
    log(`右键菜单共 ${assist.menu.length} 项，失效 ${r.missing} 项`, r.missing ? 'warn' : 'ok');
  } catch (e) {
    log('扫描右键菜单失败：' + e.message, 'err');
  }
}

async function loadApps() {
  log('扫描应用列表…', 'info');
  try {
    const r = await api('/api/assist/apps');
    assist.apps = r.items || [];
    assist.appsLoaded = true;
    $('#appHint').textContent = `${assist.apps.length} 项，失效 ${r.missing} 项`;
    renderApps();
    updatePurge();
    log(`应用列表共 ${assist.apps.length} 项，失效 ${r.missing} 项`, r.missing ? 'warn' : 'ok');
  } catch (e) {
    log('扫描应用列表失败：' + e.message, 'err');
  }
}

async function deleteAssist(items) {
  if (!items.length || state.busy) return;
  const preview = items.slice(0, 10).map((i) => '· ' + (i.label || i.key)).join('\n');
  const tip = `将从注册表删除 ${items.length} 个条目：\n\n${preview}${items.length > 10 ? '\n…' : ''}\n\n` +
    `会先自动导出 .reg 备份（可在「注册表备份」里还原），程序文件本身不会被删除。\n\n继续？`;
  if (!window.confirm(tip)) return;

  state.busy = true;
  updatePurge();
  try {
    const r = await api('/api/assist/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items: items.map((i) => ({ hive: i.hive, key: i.key, label: i.label })) }),
    });
    log(`已删除 ${r.ok}/${r.total} 个条目，备份在 ${assist.backupDir || 'CClearGo\\backup'}`, r.ok ? 'ok' : 'warn');
    for (const x of (r.results || []).filter((x) => !x.ok)) {
      log(`  ${x.label} → ${x.error}`, 'warn');
    }
    await Promise.all([
      assist.menuLoaded ? loadMenu() : null,
      assist.appsLoaded ? loadApps() : null,
    ]);
  } catch (e) {
    log('删除失败：' + e.message, 'err');
  }
  state.busy = false;
  updatePurge();
}

async function loadClassic() {
  try {
    const r = await api('/api/assist/classic');
    assist.classic = !!r.enabled;
    $('#classicState').textContent = r.enabled
      ? '当前：经典（Win10 风格）右键菜单，展开更快'
      : '当前：Windows 11 新版右键菜单';
    $('#btnClassicToggle').textContent = r.enabled ? '恢复 Win11 新菜单' : '切换为经典菜单';
  } catch (e) {
    $('#classicState').textContent = '读取失败';
  }
}

async function toggleClassic() {
  const target = !assist.classic;
  if (!window.confirm(target
    ? '切换为经典右键菜单？切换后需重启资源管理器生效，任务栏会闪一下。'
    : '恢复 Windows 11 新版右键菜单？切换后需重启资源管理器生效。')) return;
  try {
    const r = await api('/api/assist/classic', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled: target }),
    });
    assist.classic = !!r.enabled;
    await loadClassic();
    log(target ? '已切换为经典右键菜单，重启资源管理器后生效' : '已恢复 Win11 新菜单，重启资源管理器后生效', 'ok');
  } catch (e) {
    log('切换失败：' + e.message, 'err');
  }
}

async function restartExplorer() {
  if (!window.confirm('重启资源管理器？桌面和任务栏会短暂消失再恢复，不影响已打开的窗口。')) return;
  try {
    await api('/api/assist/explorer', { method: 'POST' });
    log('已重启资源管理器', 'ok');
  } catch (e) {
    log('重启资源管理器失败：' + e.message, 'err');
  }
}

async function loadBackups() {
  const box = $('#backupList');
  box.classList.remove('hide');
  try {
    const r = await api('/api/assist/backups');
    assist.backupDir = r.dir;
    $('#backupHint').textContent = r.dir;
    box.textContent = '';
    if (!r.files.length) {
      box.appendChild(el('div', 'empty', '还没有备份，删除条目时会自动生成'));
      return;
    }
    for (const f of r.files) {
      const row = el('div', 'assist-item');
      const main = el('div', 'main');
      main.appendChild(el('div', 'lbl', f.name));
      main.appendChild(el('div', 'meta dim', `${(f.size / 1024).toFixed(1)} KB · ${fmtTime(f.time)}`));
      row.appendChild(main);
      const btn = el('button', 'mini', '还原');
      btn.addEventListener('click', async () => {
        if (!window.confirm(`导入备份 ${f.name}？会把对应注册表项写回去。`)) return;
        try {
          await api('/api/assist/restore', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name: f.name }),
          });
          log('已还原 ' + f.name, 'ok');
        } catch (e) {
          log('还原失败：' + e.message, 'err');
        }
      });
      row.appendChild(btn);
      box.appendChild(row);
    }
  } catch (e) {
    box.textContent = '';
    box.appendChild(el('div', 'empty', '读取备份失败：' + e.message));
  }
}

/* ---------------- 启动 ---------------- */

function bind() {
  document.querySelectorAll('.tab').forEach((t) => {
    t.addEventListener('click', () => {
      document.querySelectorAll('.tab').forEach((x) => x.classList.remove('on'));
      document.querySelectorAll('.pane').forEach((x) => x.classList.remove('on'));
      t.classList.add('on');
      $('#tab-' + t.dataset.tab).classList.add('on');
      if (t.dataset.tab === 'assist' && !assist.loaded) {
        assist.loaded = true;
        loadMenu();
        loadApps();
        loadClassic();
      }
    });
  });

  $('#btnMenuScan').addEventListener('click', loadMenu);
  $('#btnAppScan').addEventListener('click', loadApps);
  $('#btnPurgeBroken').addEventListener('click', () => deleteAssist(brokenItems()));
  $('#chkMenuBroken').addEventListener('change', renderMenu);
  $('#chkAppBroken').addEventListener('change', renderApps);
  $('#btnClassicToggle').addEventListener('click', toggleClassic);
  $('#btnRestartExplorer').addEventListener('click', restartExplorer);
  $('#btnBackups').addEventListener('click', loadBackups);

  $('#btnScan').addEventListener('click', doScan);
  $('#btnClean').addEventListener('click', () => doClean([...state.selected]));
  $('#btnOneKey').addEventListener('click', () => {
    const ids = state.cats.filter((c) => c.group === 'safe' && c.kind !== 'report').map((c) => c.id);
    doClean(ids);
  });
  $('#chkOnlySafe').addEventListener('change', renderGroups);
  $('#btnAnalyze').addEventListener('click', doAnalyze);
  $('#btnAnalyze2').addEventListener('click', doAnalyze);
  $('#btnDrillBack').addEventListener('click', drillBack);
  $('#btnDelBig').addEventListener('click', doDeleteBig);
  $('#btnClearLog').addEventListener('click', () => ($('#log').textContent = ''));
  $('#btnSettings').addEventListener('click', openSettings);
  $('#modalCancel').addEventListener('click', () => $('#modal').classList.add('hide'));
  $('#modalOk').addEventListener('click', saveSettings);
  $('#btnElevate').addEventListener('click', async () => {
    try {
      const r = await api('/api/elevate', { method: 'POST' });
      if (r.ok) log('已请求管理员权限，同意 UAC 后会打开新窗口', 'info');
      else log('提权被取消', 'warn');
    } catch (e) { log('提权失败：' + e.message, 'err'); }
  });
  $('#btnExit').addEventListener('click', async () => {
    if (!window.confirm('退出清理工具？')) return;
    try { await api('/api/exit', { method: 'POST' }); } catch (_) {}
    document.body.innerHTML =
      '<div style="display:grid;place-items:center;height:100vh;color:#8b97a6;font:15px system-ui">' +
      '已退出，可以关闭这个页面了。</div>';
  });
}

async function boot() {
  bind();
  await loadState();
  try {
    const r = await api('/api/categories');
    state.cats = r.categories;
    renderGroups();
  } catch (e) {
    log('加载分类失败：' + e.message, 'err');
  }
  setInterval(() => { fetch('/api/ping').catch(() => {}); }, 15000);
  log('就绪，点「扫描垃圾」开始', 'info');

  const want = (location.hash || '').replace('#', '');
  if (want) {
    const btn = document.querySelector(`.tab[data-tab="${want}"]`);
    if (btn) btn.click();
  }

  // 关窗口即退出程序（刷新页面不算，服务端会等 6 秒看有没有新心跳）
  window.addEventListener('beforeunload', () => {
    try {
      navigator.sendBeacon(`/api/bye?token=${encodeURIComponent(TOKEN)}`);
    } catch (e) { /* 忽略 */ }
  });
}

boot();
