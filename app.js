/* MikroTik AIOPS — dashboard logic (vanilla JS, no external deps) */
'use strict';

const COLORS = ['#22d3ee', '#a78bfa', '#fbbf24', '#34d399', '#fb7185', '#60a5fa'];
const PAGE_META = {
  overview: ['نظرة عامة', 'حالة الشبكة والخطوط في الوقت الحقيقي'],
  wans: ['خطوط الإنترنت', 'إدارة وتشخيص روابط WAN'],
  balance: ['موازنة الحمل', 'توزيع ذكي للحركة بين الخطوط'],
  assistant: ['المساعد الذكي', 'تشخيص تفاعلي مدعوم ببيانات الشبكة'],
  diagnostics: ['التشخيص', 'فحص الاتصال والمسارات والموارد'],
  events: ['السجلات', 'أحداث المنصة وتنبيهاتها'],
  settings: ['الإعدادات', 'اتصال RouterOS والخطوط والذكاء الاصطناعي'],
};
const STATUS_AR = { up: 'يعمل', degraded: 'متدهور', down: 'متوقف', unknown: 'غير معروف' };
const SEV_AR = { critical: 'حرِج', warning: 'تحذير', info: 'معلومات', ok: 'سليم' };

let S = null;
let page = 'overview';
let chat = [];
let chatBusy = false;
let settingsLoaded = false;
let modalOnClose = null;

/* ---------------- utilities ---------------- */
const $ = (id) => document.getElementById(id);
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const num = (v, d = 1) => (v === null || v === undefined || isNaN(v)) ? '—' : Number(v).toFixed(d);
const int = (v) => (v === null || v === undefined || isNaN(v)) ? '—' : Math.round(v).toLocaleString('en-US');
const pad2 = (n) => String(n).padStart(2, '0');
function hhmmss(ts) { const d = new Date(ts * 1000); return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`; }
function hhmm(ts) { const d = new Date(ts * 1000); return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`; }
function ago(ts) {
  const s = Math.max(0, Math.floor(Date.now() / 1000 - ts));
  if (s < 60) return 'الآن';
  if (s < 3600) return `قبل ${Math.floor(s / 60)} د`;
  if (s < 86400) return `قبل ${Math.floor(s / 3600)} س`;
  return `قبل ${Math.floor(s / 86400)} يوم`;
}
function statusPill(st) { return `<span class="pill ${esc(st)}"><span class="dot ${esc(st)}"></span>${STATUS_AR[st] || esc(st)}</span>`; }
function sevPill(sev) { return `<span class="pill ${esc(sev)}">${SEV_AR[sev] || esc(sev)}</span>`; }
function toast(msg, kind = '') {
  const t = $('toast');
  t.textContent = msg;
  t.className = 'toast show ' + kind;
  clearTimeout(t._tm);
  t._tm = setTimeout(() => t.className = 'toast ' + kind, 4200);
}
function showLogin() {
  $('loginScreen').classList.remove('hidden');
  $('app').classList.add('hidden');
  setTimeout(() => $('loginPass').focus(), 100);
}
function hideLogin() {
  $('loginScreen').classList.add('hidden');
  $('app').classList.remove('hidden');
}
function banner(msg, kind = 'err') {
  const b = $('banner');
  if (!msg) { b.classList.add('hidden'); return; }
  b.className = 'banner ' + kind;
  b.innerHTML = `<svg width="16" height="16"><use href="#i-warn"/></svg><span>${esc(msg)}</span>`;
}
async function api(path, opts = {}) {
  const r = await fetch(path, {
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json' },
    ...opts,
  });
  if (r.status === 401) { showLogin(); throw new Error('unauthorized'); }
  const d = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(d.error || ('HTTP ' + r.status));
  return d;
}
async function post(path, body) { return api(path, { method: 'POST', body: JSON.stringify(body || {}) }); }

/* ---------------- init ---------------- */
document.addEventListener('DOMContentLoaded', () => {
  document.querySelectorAll('.nav-item').forEach(b => b.addEventListener('click', () => go(b.dataset.page)));
  document.querySelectorAll('[data-page-link]').forEach(b => b.addEventListener('click', () => go(b.dataset.pageLink)));
  $('loginBtn').addEventListener('click', doLogin);
  $('loginPass').addEventListener('keydown', e => { if (e.key === 'Enter') doLogin(); });
  $('refreshBtn').addEventListener('click', () => refresh(false, true));
  $('autopilotBtn').addEventListener('click', toggleAutopilot);
  bindBalance();
  bindChat();
  bindDiagnostics();
  bindSettings();
  bindEvents();
  refresh(true);
  setInterval(() => { if (!document.hidden && S) refresh(false); }, 3000);
});

async function doLogin() {
  const p = $('loginPass').value;
  $('loginErr').textContent = '';
  try {
    await post('/api/login', { password: p });
    $('loginPass').value = '';
    await refresh(true);
  } catch (e) {
    $('loginErr').textContent = e.message === 'unauthorized' ? 'كلمة المرور غير صحيحة' : e.message;
  }
}

async function refresh(first, manual) {
  try {
    const r = await fetch('/api/state', { cache: 'no-store' });
    if (r.status === 401) { showLogin(); return; }
    if (!r.ok) throw new Error('HTTP ' + r.status);
    S = await r.json();
    hideLogin();
    render();
    if (manual) toast('تم تحديث البيانات', 'ok');
  } catch (e) {
    if (e.message !== 'unauthorized') banner('تعذر الاتصال بخادم المنصة: ' + e.message);
  }
}

function go(p) {
  page = p;
  document.querySelectorAll('.nav-item').forEach(b => b.classList.toggle('active', b.dataset.page === p));
  document.querySelectorAll('.page').forEach(s => s.classList.toggle('hidden', s.id !== 'page-' + p));
  $('pageTitle').textContent = PAGE_META[p][0];
  $('pageSub').textContent = PAGE_META[p][1];
  if (p === 'settings') { fillSettings(); settingsLoaded = true; }
  if (p === 'balance') renderBalance(true);
  if (p === 'assistant') renderChat();
  render();
}

/* ---------------- render root ---------------- */
function render() {
  if (!S) return;
  renderHeader();
  const crit = (S.insights || []).filter(i => i.severity === 'critical').length;
  const nav = $('navAlerts');
  nav.classList.toggle('hidden', crit === 0);
  nav.textContent = crit;
  if (!S.router.reachable && S.router.last_error) banner('الراوتر غير متاح: ' + S.router.last_error);
  else banner('');

  if (page === 'overview') renderOverview();
  else if (page === 'wans') renderWANPage();
  else if (page === 'balance') renderBalance(false);
  else if (page === 'assistant') updateAssistantBadges();
  else if (page === 'events') renderEvents();
  else if (page === 'diagnostics') fillDiagWans();
}

function renderHeader() {
  const r = S.router;
  $('routerName').textContent = r.name || 'MikroTik';
  $('routerMeta').innerHTML = `<span class="ltr">${esc([r.model, 'v' + r.version].filter(Boolean).join(' · '))}</span>`;
  const dot = r.reachable ? (S.score >= 70 ? 'up' : 'degraded') : 'down';
  $('routerDot').className = 'dot ' + dot;
  $('sideDot').className = 'dot ' + dot;
  $('sideStatus').textContent = r.reachable ? `متصل · ${num(r.cpu, 0)}% معالج` : 'غير متاح';
  $('sideVersion').textContent = S.config.version;
  $('autopilotBtn').classList.toggle('on', !!S.config.autopilot);
}

/* ---------------- overview ---------------- */
function renderOverview() {
  const r = S.router;
  const score = S.score;
  const color = score >= 85 ? '#34d399' : score >= 60 ? '#fbbf24' : '#fb7185';
  const ring = $('scoreRing');
  if (ring) {
    ring.style.stroke = color;
    ring.setAttribute('stroke-dashoffset', String(201 * (1 - score / 100)));
  }
  $('scoreNum').textContent = score;
  $('scoreNum').style.color = color;
  $('scoreText').textContent = score >= 85 ? 'ممتازة' : score >= 60 ? 'متوسطة' : score > 0 ? 'حرجة' : 'لا خطوط';
  $('scoreSub').textContent = `${S.totals.wans_up} من ${S.totals.wans} خطوط تعمل`;

  $('kpiWans').innerHTML = `${S.totals.wans_up}<small>/ ${S.totals.wans}</small>`;
  $('kpiWansSub').textContent = S.wans.filter(w => w.status === 'degraded').length
    ? `${S.wans.filter(w => w.status === 'degraded').length} خط متدهور` : 'جميع الخطوط ضمن الحدود';
  $('kpiRx').innerHTML = `${num(S.totals.rx_mbps, 1)}<small>Mbps ↓</small>`;
  $('kpiTx').textContent = `${num(S.totals.tx_mbps, 1)} Mbps ↑ صادر`;
  const ups = S.wans.filter(w => w.status !== 'down');
  const avgLat = ups.length ? ups.reduce((a, w) => a + w.latency, 0) / ups.length : 0;
  $('kpiLat').innerHTML = `${num(avgLat, 0)}<small>ms</small>`;
  $('kpiLatSub').textContent = `المعالج ${num(r.cpu, 0)}% · الذاكرة ${num(r.mem_used, 0)}/${num(r.mem_total, 0)}MB`;

  renderWANCards();
  renderInsights();
  renderMiniEvents();
  renderCharts();
}

function renderWANCards() {
  const el = $('wanCards');
  if (!S.wans.length) {
    el.innerHTML = `<div class="card empty" style="grid-column:1/-1">لم يتم تكوين أي خط بعد. أضف خطوط الإنترنت من الإعدادات.</div>`;
    return;
  }
  el.innerHTML = S.wans.map((w, i) => {
    const c = COLORS[i % COLORS.length];
    const hc = w.health >= 85 ? '#34d399' : w.health >= 60 ? '#fbbf24' : '#fb7185';
    return `<div class="card wan-card" style="--wc:${c}">
      <div class="wan-top">
        <div>
          <div class="wan-name"><span class="dot ${esc(w.status)}"></span>${esc(w.name)}</div>
          <div class="wan-iface">${esc(w.iface)} · <span class="ltr">${esc(w.ip || 'بدون عنوان')}</span></div>
        </div>
        ${statusPill(w.status)}
      </div>
      <div class="wan-metrics">
        <div class="wan-metric"><div class="lbl">زمن الاستجابة</div><div class="val">${num(w.latency, 0)}<small>ms</small></div></div>
        <div class="wan-metric"><div class="lbl">الفقدان</div><div class="val" style="color:${w.loss >= 5 ? '#fbbf24' : 'inherit'}">${num(w.loss, 0)}<small>%</small></div></div>
        <div class="wan-metric"><div class="lbl">الصبيب</div><div class="val">${num(w.rx_mbps, 1)}<small>↓</small></div></div>
      </div>
      <div class="wan-health">
        <div class="health-track"><div class="health-fill" style="width:${w.health}%;background:${hc}"></div></div>
        <div class="wan-foot"><span>الصحة ${num(w.health, 0)}/100</span><span>الحصة ${num(w.share, 0)}%</span></div>
      </div>
      <canvas class="wan-spark" data-spark="${esc(w.id)}"></canvas>
    </div>`;
  }).join('');

  el.querySelectorAll('canvas[data-spark]').forEach(cv => {
    const id = cv.dataset.spark;
    const arr = (S.series.wan[id] || {}).lat || [];
    drawSpark(cv, arr, COLORS[S.wans.findIndex(w => w.id === id) % COLORS.length]);
  });
}

function renderInsights() {
  const el = $('insightsList');
  const ins = S.insights || [];
  if (!ins.length) { el.innerHTML = `<div class="empty">لا توجد تحليلات بعد</div>`; return; }
  const icon = { critical: 'i-warn', warning: 'i-warn', info: 'i-bot', ok: 'i-check' };
  el.innerHTML = ins.map(i => `
    <div class="insight ${esc(i.severity)}">
      <div class="ico"><svg width="15" height="15"><use href="#${icon[i.severity] || 'i-bot'}"/></svg></div>
      <div class="body">
        <div class="t">${esc(i.title)}</div>
        <div class="d">${esc(i.detail)}</div>
        ${i.action && i.action !== 'none' ? `<div class="act"><button class="btn sm ghost" data-insight-action="${esc(i.action)}" data-arg="${esc(i.action_arg || '')}">${esc(i.action_label || 'تنفيذ')}</button></div>` : ''}
      </div>
    </div>`).join('');
  el.querySelectorAll('[data-insight-action]').forEach(b => b.addEventListener('click', () => insightAction(b.dataset.insightAction, b.dataset.arg)));
}

function insightAction(action, arg) {
  if (action === 'open-balance') { go('balance'); return; }
  if (action === 'rebalance') { doApply(); return; }
  if (action === 'ping') {
    go('diagnostics');
    if (arg) { $('diagWan').value = arg; }
    setTimeout(() => $('btnPing').click(), 60);
  }
}

function renderMiniEvents() {
  const el = $('eventList');
  const evs = (S.events || []).slice(0, 7);
  if (!evs.length) { el.innerHTML = `<div class="empty">لا توجد أحداث مسجلة</div>`; return; }
  el.innerHTML = evs.map(e => `
    <div class="event">
      <span class="dot ev-dot ${e.severity === 'critical' ? 'down' : e.severity === 'warning' ? 'degraded' : 'up'}"></span>
      <div class="ev-body">
        <div class="ev-title">${esc(e.title)}</div>
        <div class="ev-detail">${esc(e.detail || '')}</div>
      </div>
      <div class="ev-time">${hhmm(e.t)}</div>
    </div>`).join('');
}

function renderCharts() {
  const t = (S.series.t || []).map(hhmm);
  const traffic = S.wans.map((w, i) => ({
    name: w.name, color: COLORS[i % COLORS.length],
    values: ((S.series.wan[w.id] || {}).rx || []),
  }));
  $('trafficLegend').innerHTML = S.wans.map((w, i) =>
    `<span><i style="background:${COLORS[i % COLORS.length]}"></i>${esc(w.name)}</span>`).join('');
  drawChart($('trafficChart'), t, traffic, { unit: 'Mbps', minMax: 10 });

  const lat = S.wans.map((w, i) => ({
    name: w.name, color: COLORS[i % COLORS.length],
    values: ((S.series.wan[w.id] || {}).lat || []),
  }));
  $('latencyLegend').innerHTML = S.wans.map((w, i) =>
    `<span><i style="background:${COLORS[i % COLORS.length]}"></i>${esc(w.name)}</span>`).join('');
  drawChart($('latencyChart'), t, lat, { unit: 'ms', minMax: 50 });
}

/* ---------------- WAN page ---------------- */
function renderWANPage() {
  $('wanCountBadge').textContent = `${S.wans.length} خطوط`;
  const tb = $('wanTable');
  if (!S.wans.length) {
    tb.innerHTML = `<tr><td colspan="9"><div class="empty">لا توجد خطوط مضافة</div></td></tr>`;
    return;
  }
  tb.innerHTML = S.wans.map(w => `
    <tr>
      <td><div class="cell-main">${esc(w.name)}</div><div class="cell-sub">${esc(w.iface)}</div></td>
      <td>${statusPill(w.status)}</td>
      <td><div class="ltr" style="font-size:12px">${esc(w.ip || '—')}</div><div class="cell-sub ltr">${esc(w.gateway || '—')}</div></td>
      <td>${num(w.latency, 0)} ms</td>
      <td style="color:${w.loss >= 5 ? '#fbbf24' : 'inherit'}">${num(w.loss, 0)}%</td>
      <td>${num(w.rx_mbps, 1)} / ${num(w.tx_mbps, 1)}</td>
      <td><div style="min-width:90px"><div class="health-track"><div class="health-fill" style="width:${w.health}%;background:${w.health >= 85 ? '#34d399' : w.health >= 60 ? '#fbbf24' : '#fb7185'}"></div></div><div class="cell-sub">${num(w.health, 0)}/100</div></div></td>
      <td>${num(w.share, 0)}%</td>
      <td style="white-space:nowrap">
        <button class="btn sm" data-wan-act="ping" data-wan="${esc(w.id)}" title="فحص"><svg><use href="#i-zap"/></svg></button>
        <button class="btn sm" data-wan-act="route" data-wan="${esc(w.id)}" title="المسارات"><svg><use href="#i-diag"/></svg></button>
        <button class="btn sm ${w.enabled ? 'danger' : ''}" data-wan-act="${w.enabled ? 'disable' : 'enable'}" data-wan="${esc(w.id)}">${w.enabled ? 'إيقاف' : 'تشغيل'}</button>
      </td>
    </tr>`).join('');
  tb.querySelectorAll('[data-wan-act]').forEach(b => b.addEventListener('click', () => wanAction(b.dataset.wan, b.dataset.wanAct)));

  const bars = $('wanShareBars');
  bars.innerHTML = S.wans.map((w, i) => `
    <div style="margin-bottom:12px">
      <div style="display:flex;justify-content:space-between;font-size:12px;margin-bottom:5px">
        <span>${esc(w.name)}</span><span class="muted">${num(w.share, 0)}%</span>
      </div>
      <div class="health-track" style="height:8px"><div class="health-fill" style="width:${w.share}%;background:${COLORS[i % COLORS.length]}"></div></div>
    </div>`).join('') || '<div class="empty">لا خطوط</div>';
}

async function wanAction(id, act) {
  const w = S.wans.find(x => x.id === id);
  if (!w) return;
  try {
    if (act === 'ping') {
      const d = await post('/api/wan/action', { action: 'ping', wan: id, count: 6 });
      const r = d.result;
      openModal(`فحص ${w.name} → ${d.target}`, `
        <div class="diag-stats">
          <div class="diag-stat"><div class="v">${r.sent}</div><div class="l">مرسلة</div></div>
          <div class="diag-stat"><div class="v">${r.received}</div><div class="l">مستلمة</div></div>
          <div class="diag-stat"><div class="v" style="color:${r.loss > 0 ? '#fbbf24' : '#34d399'}">${num(r.loss, 0)}%</div><div class="l">الفقدان</div></div>
          <div class="diag-stat"><div class="v">${num(r.avg, 0)}</div><div class="l">المتوسط ms</div></div>
          <div class="diag-stat"><div class="v">${num(r.max, 0)}</div><div class="l">الأقصى ms</div></div>
        </div>
        <p class="faint" style="margin-top:14px;font-size:11.5px">نُفذ الفحص من الراوتر عبر الواجهة ${esc(d.iface)}.</p>`,
        `<button class="btn" onclick="closeModal()">إغلاق</button>`);
    } else if (act === 'route') {
      const d = await post('/api/wan/action', { action: 'route', wan: id });
      const rows = (d.routes || []).map(r => `<tr>
        <td class="ltr">${esc(r['dst-address'] || '')}</td><td class="ltr">${esc(r.gateway || '')}</td>
        <td class="ltr">${esc(r['routing-table'] || '')}</td><td>${r.active === 'true' ? '<span class="pill up">نشط</span>' : '<span class="pill down">غير نشط</span>'}</td>
        <td class="cell-sub">${esc(r.comment || '')}</td></tr>`).join('');
      openModal(`مسارات ${w.name}`, `<div class="table-wrap"><table><thead><tr><th>الوجهة</th><th>البوابة</th><th>الجدول</th><th>الحالة</th><th>الوسم</th></tr></thead><tbody>${rows || '<tr><td colspan="5" class="empty">لا مسارات مطابقة</td></tr>'}</tbody></table></div>`, `<button class="btn" onclick="closeModal()">إغلاق</button>`);
    } else if (act === 'enable' || act === 'disable') {
      const verb = act === 'enable' ? 'تشغيل' : 'إيقاف';
      openModal(`${verb} ${w.name}`, `<p>هل تريد ${verb} الواجهة <b class="ltr">${esc(w.iface)}</b>؟</p><p class="faint" style="font-size:12px">${act === 'disable' ? 'سيتم قطع الاتصالات القائمة عبر هذا الخط حتى إعادة تشغيله.' : 'سيبدأ الراوتر بمحاولة الاتصال عبر هذه الواجهة.'}</p>`,
        `<button class="btn ${act === 'disable' ? 'danger' : 'primary'}" id="mConfirm">${verb}</button><button class="btn" onclick="closeModal()">إلغاء</button>`);
      $('mConfirm').onclick = async () => {
        try {
          await post('/api/wan/action', { action: act, wan: id });
          closeModal(); toast(`تم ${verb} ${w.name}`, 'ok'); refresh(false);
        } catch (e) { toast(e.message, 'err'); }
      };
    }
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- balance ---------------- */
function bindBalance() {
  $('balanceStrategy').addEventListener('change', async (e) => {
    try {
      await post('/api/settings', { strategy: e.target.value });
      toast('تم تحديث الاستراتيجية. طبّق التوزيع لتحديث الراوتر.', 'ok');
      refresh(false);
    } catch (err) { toast(err.message, 'err'); }
  });
  $('btnPreview').addEventListener('click', previewScript);
  $('btnApply').addEventListener('click', doApply);
  $('btnRebalance').addEventListener('click', doApply);
  $('btnRemove').addEventListener('click', () => {
    openModal('إزالة إعدادات موازنة الحمل', `<p>سيتم حذف جميع قواعد <b>AIOPS</b> من المانغل والـ NAT والمسارات وجداول التوجيه التي أنشأتها المنصة.</p><p class="faint" style="font-size:12px">لن تتأثر بقية إعدادات الراوتر. تأكد من وجود مسار افتراضي بديل قبل الإزالة حتى لا تفقد إدارة الراوتر.</p>`,
      `<button class="btn danger" id="mRemove">حذف الإعدادات</button><button class="btn" onclick="closeModal()">إلغاء</button>`);
    $('mRemove').onclick = async () => {
      try {
        const d = await post('/api/balance/remove');
        closeModal();
        toast('تمت إزالة الإعدادات', 'ok');
        showLog(d.log);
        refresh(false);
      } catch (e) { toast(e.message, 'err'); }
    };
  });
}

async function previewScript() {
  try {
    const d = await api('/api/balance/preview');
    openModal('معاينة سكربت RouterOS', `<div class="code" id="scriptBox">${esc(d.script)}</div>`,
      `<button class="btn" id="mCopy"><svg><use href="#i-copy"/></svg> نسخ</button><button class="btn primary" id="mApply">تطبيق الآن</button><button class="btn" onclick="closeModal()">إغلاق</button>`);
    $('mCopy').onclick = async () => {
      try { await navigator.clipboard.writeText(d.script); toast('تم نسخ السكربت', 'ok'); }
      catch { toast('تعذر النسخ تلقائياً', 'err'); }
    };
    $('mApply').onclick = () => { closeModal(); doApply(); };
  } catch (e) { toast(e.message, 'err'); }
}

function doApply() {
  openModal('تطبيق موازنة الحمل', `<p>سيتم إنشاء/تحديث جداول التوجيه ومسارات WAN وقواعد NAT وقواعد PCC على الراوتر.</p>
    <p class="faint" style="font-size:12px">يُنصح بمعاينة السكربت أولاً. قد تتأثر الاتصالات الجديدة لثوانٍ أثناء إعادة كتابة القواعد.</p>`,
    `<button class="btn primary" id="mApply2">تأكيد التطبيق</button><button class="btn" onclick="closeModal()">إلغاء</button>`);
  $('mApply2').onclick = async () => {
    $('mApply2').disabled = true;
    $('mApply2').innerHTML = '<span class="spin"></span> جارٍ التطبيق…';
    try {
      const d = await post('/api/balance/apply');
      closeModal();
      toast('تم تطبيق موازنة الحمل بنجاح', 'ok');
      showLog(d.log);
      refresh(false);
    } catch (e) {
      closeModal();
      toast(e.message, 'err');
      if (e.log) showLog(e.log);
    }
  };
}

function showLog(log) {
  const el = $('balanceLog');
  el.classList.remove('hidden');
  el.innerHTML = String(log || '').split('\n').map(l =>
    `<span class="${l.startsWith('✓') ? 'ok' : l.startsWith('✗') ? 'err' : ''}">${esc(l)}</span>`).join('\n');
}

function renderBalance(rebuild) {
  if (!S) return;
  const b = S.balance;
  const st = $('balanceStatus');
  st.className = 'pill ' + (b.applied ? 'up' : 'unknown');
  st.textContent = b.applied ? 'مطبقة على الراوتر' : 'غير مطبقة';
  $('balanceStrategy').value = S.config.strategy;
  $('balanceBuckets').value = b.total ? `${b.total} قناة` : '—';

  const focused = document.activeElement && document.activeElement.closest('#weightsList');
  if (rebuild || !focused) {
    $('weightsList').innerHTML = S.wans.map((w, i) => `
      <div class="weight-row" data-wid="${esc(w.id)}">
        <div style="display:flex;align-items:center;gap:8px"><span class="dot ${esc(w.status)}"></span><span>${esc(w.name)}</span><span class="faint" style="font-size:11px">${esc(w.iface)}</span></div>
        <input type="number" min="0.1" max="100" step="0.1" value="${w.weight}" data-weight="${esc(w.id)}">
        <div style="font-size:12px;color:var(--muted)">صحة ${num(w.health, 0)}</div>
        <div style="font-size:12px;color:${COLORS[i % COLORS.length]}">${num(w.share, 0)}%</div>
      </div>`).join('') || '<div class="empty">لا خطوط</div>';
    $('weightsList').querySelectorAll('[data-weight]').forEach(inp => {
      inp.addEventListener('change', async () => {
        try {
          await post('/api/wan/action', { action: 'weight', wan: inp.dataset.weight, weight: parseFloat(inp.value) });
          toast('تم حفظ الوزن. طبّق التوزيع لتحديث الراوتر.', 'ok');
          refresh(false);
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  const active = S.wans.filter(w => w.status !== 'down');
  const totalShare = active.reduce((a, w) => a + w.share, 0) || 1;
  $('distBar').innerHTML = active.map((w, i) => {
    const idx = S.wans.findIndex(x => x.id === w.id);
    return `<div class="dist-seg" style="width:${w.share / totalShare * 100}%;background:${COLORS[idx % COLORS.length]}" title="${esc(w.name)} ${num(w.share, 0)}%"></div>`;
  }).join('') || '<div style="width:100%"></div>';
  $('distLegend').innerHTML = S.wans.map((w, i) =>
    `<span><i style="background:${COLORS[i % COLORS.length]}"></i>${esc(w.name)} ${num(w.share, 0)}%</span>`).join('');

  $('balanceStats').innerHTML = `
    <div class="weight-row" style="grid-template-columns:1fr auto"><span class="muted">الحالة</span><span>${b.applied ? '<span class="pill up">مطبقة</span>' : '<span class="pill">غير مطبقة</span>'}</span></div>
    <div class="weight-row" style="grid-template-columns:1fr auto"><span class="muted">آخر تطبيق</span><span>${b.last_apply ? ago(b.last_apply) : '—'}</span></div>
    <div class="weight-row" style="grid-template-columns:1fr auto"><span class="muted">قواعد AIOPS</span><span>${int(b.managed_rules)}</span></div>
    <div class="weight-row" style="grid-template-columns:1fr auto"><span class="muted">الخطوط المشاركة</span><span>${active.length}</span></div>
    <div class="weight-row" style="grid-template-columns:1fr auto"><span class="muted">الاستراتيجية</span><span class="ltr" style="font-size:11px">${esc(b.strategy || S.config.strategy)}</span></div>
    ${b.last_error ? `<div class="banner err" style="margin:10px 0 0">${esc(b.last_error)}</div>` : ''}`;

  $('balanceWeights').innerHTML = S.wans.map((w, i) => `
    <div class="weight-row" style="grid-template-columns:1fr auto auto">
      <span>${esc(w.name)}</span>
      <span class="faint" style="font-size:11px">وزن ${num(w.weight, 1)}</span>
      <span style="color:${COLORS[i % COLORS.length]};font-weight:600">${num(w.share, 0)}%</span>
    </div>`).join('');
}

/* ---------------- assistant ---------------- */
function bindChat() {
  $('chatSend').addEventListener('click', sendChat);
  $('chatInput').addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); sendChat(); }
  });
  document.querySelectorAll('#chatChips .chip').forEach(c => c.addEventListener('click', () => {
    $('chatInput').value = c.textContent;
    sendChat();
  }));
}

function renderChat() {
  if (!chat.length) {
    chat.push({
      role: 'assistant',
      content: `مرحباً! أنا مساعد **AIOPS**. أراقب ${S ? S.wans.length : 0} خط إنترنت وصحة الشبكة الآن (${S ? S.score : 0}/100).\n\nاسألني عن أي مشكلة، أو اختر أحد الأسئلة المقترحة.`,
      local: true,
    });
  }
  const box = $('chatBox');
  box.innerHTML = chat.map(m => m.role === 'user'
    ? `<div class="msg user">${esc(m.content).replace(/\n/g, '<br>')}</div>`
    : `<div class="msg bot">${md(m.content)}${m.local ? '<span class="tag">محرك التحليل المحلي</span>' : '<span class="tag">ذكاء توليدي</span>'}</div>`).join('');
  box.scrollTop = box.scrollHeight;
  updateAssistantBadges();
}

function updateAssistantBadges() {
  if (!S) return;
  const enabled = S.config.llm_enabled && S.config.has_llm_key;
  $('llmBadge').textContent = enabled ? 'ذكاء توليدي' : 'محرك محلي';
  $('assistantMode').textContent = enabled ? `متصل بـ ${S.config.llm_model || 'LLM'}` : 'تحليل محلي على بيانات الشبكة';
  $('llmInfo').innerHTML = enabled
    ? `الموديل: <span class="ltr">${esc(S.config.llm_model)}</span><br>الحالة: <span style="color:#34d399">مفعّل</span>`
    : `المساعد التوليدي غير مفعّل.<br><span class="faint">يعمل التشخيص المحلي بكامل القواعد. أضف مفتاح API من الإعدادات لتفعيل الحوار التوليدي.</span>`;
}

async function sendChat() {
  const inp = $('chatInput');
  const text = inp.value.trim();
  if (!text || chatBusy) return;
  inp.value = '';
  chat.push({ role: 'user', content: text });
  chatBusy = true;
  renderChat();
  const box = $('chatBox');
  const typing = document.createElement('div');
  typing.className = 'msg bot';
  typing.id = 'typingMsg';
  typing.innerHTML = '<span class="typing"><i></i><i></i><i></i></span>';
  box.appendChild(typing);
  box.scrollTop = box.scrollHeight;
  try {
    const d = await post('/api/chat', { messages: chat.map(m => ({ role: m.role, content: m.content })) });
    chat.push({ role: 'assistant', content: d.answer, local: !d.llm });
  } catch (e) {
    chat.push({ role: 'assistant', content: 'تعذر الاتصال بالمساعد: ' + e.message, local: true });
  }
  chatBusy = false;
  renderChat();
}

/* ---------------- diagnostics ---------------- */
function bindDiagnostics() {
  $('btnPing').addEventListener('click', async () => {
    const btn = $('btnPing');
    btn.disabled = true;
    btn.innerHTML = '<span class="spin"></span> جارٍ الفحص…';
    try {
      const d = await post('/api/diag', {
        action: 'ping', wan: $('diagWan').value, target: $('diagTarget').value,
        count: parseInt($('diagCount').value || '4', 10),
      });
      const r = d.result;
      $('diagResult').innerHTML = `
        <div class="diag-stats">
          <div class="diag-stat"><div class="v">${r.sent}</div><div class="l">مرسلة</div></div>
          <div class="diag-stat"><div class="v">${r.received}</div><div class="l">مستلمة</div></div>
          <div class="diag-stat"><div class="v" style="color:${r.loss > 0 ? '#fbbf24' : '#34d399'}">${num(r.loss, 0)}%</div><div class="l">الفقدان</div></div>
          <div class="diag-stat"><div class="v">${num(r.avg, 0)}</div><div class="l">المتوسط ms</div></div>
          <div class="diag-stat"><div class="v">${num(r.jitter, 0)}</div><div class="l">التذبذب ms</div></div>
        </div>
        <p class="faint" style="margin-top:12px;font-size:11.5px">الهدف ${esc(d.target)} عبر ${esc(d.iface || 'المسار الافتراضي')} · min ${num(r.min, 0)} / max ${num(r.max, 0)} ms</p>`;
    } catch (e) { toast(e.message, 'err'); }
    btn.disabled = false;
    btn.innerHTML = '<svg><use href="#i-zap"/></svg> بدء الفحص';
  });

  $('btnResources').addEventListener('click', async () => {
    try {
      const d = await post('/api/diag', { action: 'resources' });
      const r = d.resource;
      const memPct = Math.round((1 - parseFloat(r['free-memory']) / parseFloat(r['total-memory'])) * 100);
      $('resourceResult').innerHTML = `<div class="diag-stats" style="grid-template-columns:repeat(3,1fr)">
        <div class="diag-stat"><div class="v">${num(r['cpu-load'], 0)}%</div><div class="l">المعالج</div></div>
        <div class="diag-stat"><div class="v">${memPct}%</div><div class="l">الذاكرة</div></div>
        <div class="diag-stat"><div class="v">${esc(r.uptime || '—')}</div><div class="l">مدة التشغيل</div></div>
      </div>
      <p class="faint" style="margin-top:12px;font-size:11.5px">${esc(r['board-name'] || '')} · RouterOS ${esc(r.version || '')} · ${esc(r['architecture-name'] || '')}</p>`;
    } catch (e) { toast(e.message, 'err'); }
  });

  $('btnRoutes').addEventListener('click', async () => {
    try {
      const d = await post('/api/diag', { action: 'routes' });
      const rows = (d.routes || []).map(r => `<tr>
        <td class="ltr">${esc(r['dst-address'])}</td><td class="ltr">${esc(r.gateway || '')}</td>
        <td class="ltr">${esc(r['routing-table'] || 'main')}</td>
        <td>${r.active === 'true' ? '<span class="pill up">نشط</span>' : '<span class="pill down">معطل</span>'}</td>
        <td class="ltr">${esc(r.distance || '')}</td><td class="cell-sub">${esc(r.comment || '')}</td></tr>`).join('');
      $('routesResult').innerHTML = `<table><thead><tr><th>الوجهة</th><th>البوابة</th><th>الجدول</th><th>الحالة</th><th>المسافة</th><th>الوسم</th></tr></thead><tbody>${rows || '<tr><td colspan="6" class="empty">لا مسارات</td></tr>'}</tbody></table>`;
    } catch (e) { toast(e.message, 'err'); }
  });
}

function fillDiagWans() {
  const sel = $('diagWan');
  const ids = Array.from(sel.options).map(o => o.value).join(',');
  const want = S.wans.map(w => w.id).join(',');
  if (ids !== want) {
    sel.innerHTML = S.wans.map(w => `<option value="${esc(w.id)}">${esc(w.name)} (${esc(w.iface)})</option>`).join('');
  }
}

/* ---------------- events ---------------- */
function bindEvents() {
  $('eventFilter').addEventListener('change', renderEvents);
}
function renderEvents() {
  const f = $('eventFilter').value;
  const evs = (S.events || []).filter(e => f === 'all' || e.severity === f);
  const tb = $('eventsTable');
  tb.innerHTML = evs.map(e => `<tr>
    <td class="ltr" style="white-space:nowrap">${hhmmss(e.t)}</td>
    <td>${sevPill(e.severity)}</td>
    <td class="cell-sub">${esc(e.category)}</td>
    <td class="cell-main">${esc(e.title)}</td>
    <td class="cell-sub">${esc(e.detail || '')}</td></tr>`).join('') ||
    `<tr><td colspan="5"><div class="empty">لا أحداث مطابقة</div></td></tr>`;
}

/* ---------------- settings ---------------- */
function bindSettings() {
  $('btnTest').addEventListener('click', async () => {
    try {
      const d = await post('/api/diag', { action: 'test' });
      if (d.ok) toast(`الاتصال ناجح · RouterOS ${d.version} · ${d.board}`, 'ok');
      else toast('فشل الاتصال: ' + d.error, 'err');
    } catch (e) { toast(e.message, 'err'); }
  });
  $('btnAddWan').addEventListener('click', () => {
    addWanRow({ id: '', name: '', iface: '', gateway: '', probe: '1.1.1.1', weight: 1, capacity: 100 });
  });
  $('btnSaveSettings').addEventListener('click', saveSettings);
}

function fillSettings() {
  if (!S) return;
  const c = S.config;
  $('setRosUrl').value = c.ros_url;
  $('setUsername').value = c.username;
  $('setPassword').value = '';
  $('setInsecure').checked = !!c.insecure;
  $('setPoll').value = c.poll_seconds;
  $('setProbe').value = c.probe_seconds;
  $('setProbeCount').value = c.probe_count;
  $('setLan').value = (c.lan_ifaces || []).join(',');
  $('setStrategy').value = c.strategy;
  $('setAutopilot').checked = !!c.autopilot;
  $('setAutoApply').checked = !!c.auto_apply;
  $('setManageDhcp').checked = !!c.manage_dhcp;
  $('setLlmEnabled').checked = !!c.llm_enabled;
  $('setLlmBase').value = c.llm_base_url || '';
  $('setLlmKey').value = '';
  $('setLlmModel').value = c.llm_model || '';
  $('setSave').value = c.save_seconds || 300;
  $('wanEditor').innerHTML = '';
  (c.wans || []).forEach(w => addWanRow(w));
  const rsel = $('setRouterWan');
  rsel.innerHTML = `<option value="">تلقائي (أول خط)</option>` + (c.wans || []).map(w =>
    `<option value="${esc(w.id)}" ${w.id === c.router_wan ? 'selected' : ''}>${esc(w.name)}</option>`).join('');
}

function addWanRow(w) {
  const tr = document.createElement('tr');
  tr.dataset.id = w.id || '';
  tr.innerHTML = `
    <td><input class="ltr" data-f="name" value="${esc(w.name)}" placeholder="اسم الخط" style="width:130px"></td>
    <td><input class="ltr" data-f="iface" value="${esc(w.iface)}" placeholder="ether1" style="width:90px"></td>
    <td><input class="ltr" data-f="gateway" value="${esc(w.gateway || '')}" placeholder="تلقائي" style="width:110px"></td>
    <td><input class="ltr" data-f="probe" value="${esc(w.probe || '1.1.1.1')}" style="width:100px"></td>
    <td><input data-f="weight" type="number" min="0.1" step="0.1" value="${w.weight || 1}" style="width:65px"></td>
    <td><input data-f="capacity" type="number" min="1" value="${w.capacity || 100}" style="width:75px"></td>
    <td><button class="btn sm danger" data-del>×</button></td>`;
  tr.querySelector('[data-del]').addEventListener('click', () => tr.remove());
  $('wanEditor').appendChild(tr);
}

async function saveSettings() {
  const wans = [...$('wanEditor').querySelectorAll('tr')].map(tr => {
    const get = f => tr.querySelector(`[data-f="${f}"]`).value.trim();
    const iface = get('iface');
    return {
      id: tr.dataset.id || iface,
      name: get('name') || iface,
      iface,
      gateway: get('gateway'),
      probe: get('probe') || '1.1.1.1',
      weight: parseFloat(get('weight')) || 1,
      capacity: parseFloat(get('capacity')) || 100,
      table: '',
    };
  }).filter(w => w.iface);
  const payload = {
    ros_url: $('setRosUrl').value.trim(),
    username: $('setUsername').value.trim(),
    insecure: $('setInsecure').checked,
    poll_seconds: parseInt($('setPoll').value, 10),
    probe_seconds: parseInt($('setProbe').value, 10),
    probe_count: parseInt($('setProbeCount').value, 10),
    wans,
    lan_ifaces: $('setLan').value.split(',').map(s => s.trim()).filter(Boolean),
    router_wan: $('setRouterWan').value,
    strategy: $('setStrategy').value,
    autopilot: $('setAutopilot').checked,
    auto_apply: $('setAutoApply').checked,
    manage_dhcp: $('setManageDhcp').checked,
    llm_enabled: $('setLlmEnabled').checked,
    llm_base_url: $('setLlmBase').value.trim(),
    llm_model: $('setLlmModel').value.trim(),
    save_seconds: parseInt($('setSave').value, 10),
  };
  const pw = $('setPassword').value;
  if (pw) payload.password = pw;
  const key = $('setLlmKey').value;
  if (key) payload.llm_api_key = key;
  const uip = $('setUiPass').value;
  if (uip) payload.ui_password = uip;
  try {
    await post('/api/settings', payload);
    toast('تم حفظ الإعدادات', 'ok');
    settingsLoaded = false;
    await refresh(false);
    fillSettings();
    if (uip) toast('تم تغيير كلمة المرور. ستحتاج لتسجيل الدخول مجدداً.', 'ok');
  } catch (e) { toast(e.message, 'err'); }
}

async function toggleAutopilot() {
  if (!S) return;
  try {
    await post('/api/settings', { autopilot: !S.config.autopilot });
    await refresh(false);
    toast(S.config.autopilot ? 'تم تفعيل المحرك التلقائي' : 'تم تعطيل المحرك التلقائي', 'ok');
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- modal ---------------- */
function openModal(title, body, foot) {
  $('modalTitle').textContent = title;
  $('modalBody').innerHTML = body;
  $('modalFoot').innerHTML = foot || '';
  $('modal').classList.remove('hidden');
}
function closeModal() {
  $('modal').classList.add('hidden');
  $('modalBody').innerHTML = '';
  if (modalOnClose) { modalOnClose(); modalOnClose = null; }
}
$('modalClose').addEventListener('click', closeModal);
$('modal').addEventListener('click', e => { if (e.target === $('modal')) closeModal(); });
document.addEventListener('keydown', e => { if (e.key === 'Escape' && !$('modal').classList.contains('hidden')) closeModal(); });
window.closeModal = closeModal;

/* ---------------- markdown-lite ---------------- */
function md(src) {
  const lines = esc(src).split('\n');
  let out = '', list = null;
  const close = () => { if (list) { out += `</${list}>`; list = null; } };
  const inline = s => s
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>');
  for (let raw of lines) {
    const line = inline(raw);
    if (/^\s*[-•]\s+/.test(line)) {
      if (list !== 'ul') { close(); out += '<ul>'; list = 'ul'; }
      out += '<li>' + line.replace(/^\s*[-•]\s+/, '') + '</li>';
    } else if (/^\s*\d+[.)]\s+/.test(line)) {
      if (list !== 'ol') { close(); out += '<ol>'; list = 'ol'; }
      out += '<li>' + line.replace(/^\s*\d+[.)]\s+/, '') + '</li>';
    } else if (/^&gt;\s?/.test(line)) {
      close(); out += '<p class="faint" style="border-inline-start:2px solid var(--line2);padding-inline-start:8px">' + line.replace(/^&gt;\s?/, '') + '</p>';
    } else {
      close();
      if (line.trim()) out += '<p>' + line + '</p>';
    }
  }
  close();
  return out;
}

/* ---------------- charts ---------------- */
function niceMax(v) {
  if (!isFinite(v) || v <= 0) return 10;
  const exp = Math.floor(Math.log10(v));
  const f = v / Math.pow(10, exp);
  const nf = f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10;
  return nf * Math.pow(10, exp);
}

function drawChart(canvas, labels, series, opts) {
  if (!canvas) return;
  opts = opts || {};
  const wrap = canvas.parentElement;
  const w = Math.max(200, wrap.clientWidth || 500);
  const h = Math.max(120, wrap.clientHeight || 200);
  const dpr = window.devicePixelRatio || 1;
  canvas.width = w * dpr;
  canvas.height = h * dpr;
  canvas.style.width = w + 'px';
  canvas.style.height = h + 'px';
  const ctx = canvas.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);

  const padL = 42, padR = 10, padT = 10, padB = 22;
  const cw = w - padL - padR, ch = h - padT - padB;
  let maxV = 0;
  series.forEach(s => s.values.forEach(v => { if (isFinite(v) && v > maxV) maxV = v; }));
  maxV = niceMax(Math.max(maxV, opts.minMax || 10) * 1.05);
  const n = labels.length || 1;

  ctx.font = '10px Segoe UI, Tahoma';
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  for (let i = 0; i <= 4; i++) {
    const y = padT + ch * i / 4;
    ctx.strokeStyle = 'rgba(148,163,184,.10)';
    ctx.lineWidth = 1;
    ctx.beginPath(); ctx.moveTo(padL, y); ctx.lineTo(padL + cw, y); ctx.stroke();
    ctx.fillStyle = '#5b6b84';
    ctx.fillText(String(Math.round(maxV * (1 - i / 4))), 6, y);
  }

  const xAt = i => padL + (n <= 1 ? 0 : cw * i / (n - 1));
  const yAt = v => padT + ch - Math.max(0, Math.min(v, maxV)) / maxV * ch;

  ctx.textAlign = 'center';
  ctx.fillStyle = '#5b6b84';
  const ticks = Math.min(4, n);
  for (let k = 0; k < ticks; k++) {
    const i = Math.round((n - 1) * k / Math.max(1, ticks - 1));
    if (labels[i]) ctx.fillText(labels[i], xAt(i), h - 9);
  }

  series.forEach(s => {
    if (!s.values.length) return;
    ctx.beginPath();
    s.values.forEach((v, i) => {
      const x = xAt(i), y = yAt(v || 0);
      i ? ctx.lineTo(x, y) : ctx.moveTo(x, y);
    });
    ctx.strokeStyle = s.color;
    ctx.lineWidth = 1.9;
    ctx.lineJoin = 'round';
    ctx.shadowColor = s.color;
    ctx.shadowBlur = 7;
    ctx.stroke();
    ctx.shadowBlur = 0;
    // area
    ctx.lineTo(xAt(s.values.length - 1), padT + ch);
    ctx.lineTo(xAt(0), padT + ch);
    ctx.closePath();
    const g = ctx.createLinearGradient(0, padT, 0, padT + ch);
    g.addColorStop(0, s.color + '2e');
    g.addColorStop(1, s.color + '00');
    ctx.fillStyle = g;
    ctx.fill();
  });

  const hover = opts.hover;
  if (hover !== undefined && hover >= 0 && hover < n) {
    const x = xAt(hover);
    ctx.strokeStyle = 'rgba(226,232,240,.28)';
    ctx.lineWidth = 1;
    ctx.setLineDash([3, 3]);
    ctx.beginPath(); ctx.moveTo(x, padT); ctx.lineTo(x, padT + ch); ctx.stroke();
    ctx.setLineDash([]);
    series.forEach(s => {
      const v = s.values[hover];
      if (v === undefined) return;
      ctx.beginPath();
      ctx.arc(x, yAt(v), 3, 0, Math.PI * 2);
      ctx.fillStyle = s.color;
      ctx.fill();
    });
    let tip = canvas._tip;
    if (!tip) {
      tip = canvas._tip = document.createElement('div');
      wrap.appendChild(tip);
    }
    tip.className = 'chart-tip';
    tip.style.display = 'block';
    tip.innerHTML = `<div class="ct-time">${labels[hover] || ''}</div>` + series.map(s =>
      `<div class="ct-row"><i style="background:${s.color}"></i><span>${esc(s.name)}</span><b>${num(s.values[hover], 1)}</b></div>`).join('');
    const tw = 130;
    tip.style.left = Math.min(w - tw - 6, Math.max(6, x + 10)) + 'px';
    tip.style.top = '8px';
  } else if (canvas._tip) {
    canvas._tip.style.display = 'none';
  }

  canvas._chart = { labels, series, opts };
  if (!canvas._hoverBound) {
    canvas._hoverBound = true;
    canvas.addEventListener('mousemove', ev => {
      const c = canvas._chart;
      if (!c || !c.labels.length) return;
      const rect = canvas.getBoundingClientRect();
      const x = ev.clientX - rect.left;
      const cw2 = rect.width - padL - padR;
      let i = Math.round((x - padL) / (cw2 || 1) * (c.labels.length - 1));
      i = Math.max(0, Math.min(c.labels.length - 1, i));
      if (x < padL - 4) i = -1;
      drawChart(canvas, c.labels, c.series, { ...c.opts, hover: i });
    });
    canvas.addEventListener('mouseleave', () => {
      const c = canvas._chart;
      if (c) drawChart(canvas, c.labels, c.series, { ...c.opts, hover: -1 });
    });
  }
}

function drawSpark(cv, data, color) {
  const w = cv.clientWidth || 240, h = 34, dpr = window.devicePixelRatio || 1;
  cv.width = w * dpr; cv.height = h * dpr;
  const ctx = cv.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  if (!data.length) return;
  const max = Math.max(...data, 1);
  const x = i => i / Math.max(1, data.length - 1) * w;
  const y = v => h - 3 - (v / max) * (h - 8);
  ctx.beginPath();
  data.forEach((v, i) => i ? ctx.lineTo(x(i), y(v)) : ctx.moveTo(x(i), y(v)));
  ctx.strokeStyle = color; ctx.lineWidth = 1.6; ctx.lineJoin = 'round';
  ctx.stroke();
  ctx.lineTo(w, h); ctx.lineTo(0, h); ctx.closePath();
  const g = ctx.createLinearGradient(0, 0, 0, h);
  g.addColorStop(0, color + '33'); g.addColorStop(1, color + '00');
  ctx.fillStyle = g; ctx.fill();
}
