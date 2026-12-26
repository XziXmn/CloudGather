// CloudGather V4 · 核心状态、任务三布局、抽屉详情、弹窗表单与真实后端接入

const $ = (s) => document.querySelector(s);
const main = $('main');
const modal = $('#modal');
const panel = $('#panel');

const paths = {
    lines: 'M4 5h16M4 12h16M4 19h16',
    split: 'M3 4h18v16H3zM10 4v16',
    disk: 'M3 13l3-8h12l3 8v6H3zM3 13h18M7 16h1m3 0h1',
    pencil: 'M4 16L17 3l4 4L8 20l-5 1zM14 6l4 4',
    user: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21a8 7 0 0 1 16 0',
    cloud: 'M7 19a5 5 0 0 1-1-10 7 7 0 0 1 13 2 4 4 0 0 1-1 8Z',
    dir: 'M3 6q0-2 2-2h5l2 3h7q2 0 2 2v9q0 2-2 2H5q-2 0-2-2z',
    home: 'M3 4h7v7H3z M14 4h7v7h-7z M3 15h7v6H3z M14 15h7v6h-7z',
    log: 'M6 3h12q2 0 2 2v14q0 2-2 2H6q-2 0-2-2V5Q4 3 6 3 M8 8h8M8 12h8M8 16h5',
    gear: 'M10 3h4l.7 2.2 2.1 1.2 2.3-.4 2 3.5-1.6 1.8v2.1l1.4 1.6-2 3.5-2.3-.5-2 1.2L14 22h-4l-.7-2.8-2-1.2-2.3.5-2-3.5 1.5-1.7v-2.4L3 9.5 5 6l2.2.4 2-1.2z M15.4 12.5a3.4 3.4 0 1 1-6.8 0 3.4 3.4 0 1 1 6.8 0',
    bell: 'M4 17h16l-2-4V9a6 6 0 0 0-12 0v4zM10 20q2 2 4 0M12 2v1',
    plus: 'M12 4v16M4 12h16',
    search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0M16 16l5 5',
    filter: 'M3 7h4m4 0h10M3 17h10m4 0h4M11 7a2 2 0 1 1-4 0 2 2 0 1 1 4 0M17 17a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
    clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
    arr: 'M3 12h18m-5-5 5 5-5 5',
    down: 'M6 9l6 6 6-6',
    x: 'M6 6l12 12M6 18 18 6',
    play: 'M7 4.8Q7 4 8 4.5l12 7q1 .5 0 1l-12 7q-1 .5-1-.5Z',
    pause: 'M7 5h2v14H7zM15 5h2v14h-2z',
    more: 'M5 12h.1M12 12h.1M19 12h.1',
    check: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M8 12l3 3 5-6',
    sync: 'M20 9a8.5 8.5 0 0 0-15-3L3 9m0-5v5h5M4 15a8.5 8.5 0 0 0 15 3l2-3m0 5v-5h-5',
    film: 'M4 5h16v14H4z M8 5v14m8-14v14M4 10h4m8 0h4M4 14h4m8 0h4',
    tv: 'M3 6h18v13H3z M9 22h6M9 2l3 4 3-4',
    layers: 'M2 8l10-5 10 5-10 5zM2 12l10 5 10-5M2 16l10 5 10-5',
    music: 'M9 18V6l11-3v12M9 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0M20 15a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
    shield: 'M12 3l7 3v6c0 4.5-3 7.8-7 9-4-1.2-7-4.5-7-9V6l7-3z',
    copy: 'M9 9h11v11H9z M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1',
    robot: 'M4 8h16v11H4z M12 3v5 M9 13h.1 M15 13h.1 M8 16h8',
    database: 'M4 6c0 1.7 3.6 3 8 3s8-1.3 8-3-3.6-3-8-3-8 1.3-8 3z M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6 M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3',
    eye: 'M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z M12 12a2 2 0 1 0 0-.1',
    folderPlus: 'M3 6q0-2 2-2h5l2 3h7q2 0 2 2v9q0 2-2 2H5q-2 0-2-2z M12 11v6 M9 14h6',
    archive: 'M3 5h18v4H3z M5 9v10q0 1 1 1h12q1 0 1-1V9 M10 13h4',
    alert: 'M12 3l9.5 17h-19z M12 10v4 M12 17h.01',
    sort: 'M7 4v16m0 0-3-3m3 3 3-3 M17 20V4m0 0-3 3m3-3 3 3',
    download: 'M12 4v11m0 0-4-4m4 4 4-4 M4 19h16',
};

function ic(k, n = 18) {
    return (
        '<svg width="' + n + '" height="' + n + '" viewBox="0 0 24 24" stroke="currentColor" stroke-width="' +
        (k === 'more' ? 3.4 : 1.75) + '" stroke-linecap="round" stroke-linejoin="round" fill="' +
        (['pause', 'play'].includes(k) ? 'currentColor' : 'none') + '"><path d="' + (paths[k] || paths.cloud) + '"/></svg>'
    );
}

const btn = (k, t, f, c = '') =>
    '<button class="icon ' + c + '" title="' + esc(t) + '" aria-label="' + esc(t) + '" onclick="' + f + '">' +
    ic(k, k === 'play' || k === 'pause' ? 15 : 20) + '</button>';

const esc = (v) =>
    String(v == null ? '' : v)
        .replaceAll('&', '&amp;')
        .replaceAll('<', '&lt;')
        .replaceAll('"', '&quot;')
        .replaceAll('>', '&gt;');

const escJs = (v) => String(v == null ? '' : v).replace(/\\/g, '\\\\').replace(/'/g, "\\'");

const viewNames = ['列表', '流向卡片', '分栏工作台'];
const states = ['同步中', '已完成', '已暂停', '等待中', '异常', '待核对'];
const iconNames = ['film', 'tv', 'layers', 'music', 'archive', 'cloud'];
const types = ['网盘备份', 'STRM'];
const pages = ['概览', 'OpenList', '工具箱', '日志', '设置'];

let pref = JSON.parse(localStorage.cg_ui || 'null') || { skin: 0, view: 1, compact: false, dark: false, icons: {} };
if (typeof pref.skin !== 'number') pref.skin = 0;
if (typeof pref.view !== 'number') pref.view = 1;
if (!pref.icons) pref.icons = {};
const savePref = () => { localStorage.cg_ui = JSON.stringify(pref); };

let page = 0;
let typeFilter = 0;
let statusId = -1;
let sortMode = 'default'; // default | recent | issue | name
let searchQ = '';
let searching = false;
let toastTimer = null;
let logModalTimer = null;
let logPageTimer = null;

let statusData = {};
let syncTasksRaw = [];
let strmTasksRaw = [];
let allTasks = [];
let allRunsCache = [];
let selectedTaskKey = null;
let detailTaskKey = null;
let olState = { configured: false, connected: false, url: '', has_token: false, has_password: false, latency_ms: null, error: '', user: null };

function toast(s) {
    const el = $('#toast');
    el.textContent = s;
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 2600);
}

async function copyText(text) {
    const str = String(text == null ? '' : text);
    try {
        if (navigator.clipboard && window.isSecureContext) {
            await navigator.clipboard.writeText(str);
            toast('已复制：' + (str.length > 36 ? str.slice(0, 36) + '...' : str));
            return true;
        }
    } catch (_err) {
        // 回退至 textarea 方案（兼容 HTTP 局域网 NAS 页面）
    }
    try {
        const ta = document.createElement('textarea');
        ta.value = str;
        ta.setAttribute('readonly', '');
        ta.style.cssText = 'position:fixed;left:-9999px;top:-9999px;opacity:0;';
        document.body.appendChild(ta);
        ta.select();
        ta.setSelectionRange(0, str.length);
        const ok = document.execCommand('copy');
        document.body.removeChild(ta);
        toast(ok ? ('已复制：' + (str.length > 36 ? str.slice(0, 36) + '...' : str)) : '复制失败，请手动选中');
        return ok;
    } catch (_err2) {
        toast('复制失败，请手动选中');
        return false;
    }
}

function fmtRelative(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    const diff = Math.floor((Date.now() - d.getTime()) / 1000);
    if (diff < 0) {
        const ahead = -diff;
        if (ahead < 60) return ahead + ' 秒后';
        if (ahead < 3600) return Math.floor(ahead / 60) + ' 分钟后';
        if (ahead < 86400) return Math.floor(ahead / 3600) + ' 小时后';
        return d.toLocaleDateString('zh-CN') + ' ' + d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' });
    }
    if (diff < 60) return '刚刚';
    if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
    if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前';
    if (diff < 86400 * 7) return Math.floor(diff / 86400) + ' 天前';
    return d.toLocaleDateString('zh-CN');
}

function fmtDuration(startIso, endIso) {
    if (!startIso || !endIso) return '-';
    const s = new Date(startIso).getTime();
    const e = new Date(endIso).getTime();
    if (isNaN(s) || isNaN(e) || e < s) return '-';
    const sec = (e - s) / 1000;
    if (sec < 60) return sec < 10 ? sec.toFixed(1) + 's' : Math.round(sec) + 's';
    const m = Math.floor(sec / 60);
    const rs = Math.round(sec % 60);
    if (m < 60) return m + 'm ' + rs + 's';
    const h = Math.floor(m / 60);
    return h + 'h ' + (m % 60) + 'm';
}

function fmtSpeed(bps) {
    const n = Number(bps || 0);
    if (n <= 0) return '';
    return fmtBytes(n) + '/s';
}

function humanCron(expr) {
    const raw = String(expr || '').trim();
    const p = raw.split(/\s+/);
    if (p.length !== 5) return raw || 'Cron';
    const [min, hour, dom, mon, dow] = p;
    if (/^\*\/(\d+)$/.test(min) && hour === '*' && dom === '*' && mon === '*' && dow === '*') {
        return '每 ' + RegExp.$1 + ' 分钟';
    }
    if (min === '0' && /^\*\/(\d+)$/.test(hour) && dom === '*' && mon === '*' && dow === '*') {
        return '每 ' + RegExp.$1 + ' 小时';
    }
    if (/^\d+$/.test(min) && /^\d+$/.test(hour) && dom === '*' && mon === '*') {
        const hhmm = String(hour).padStart(2, '0') + ':' + String(min).padStart(2, '0');
        if (dow === '*') return '每天 ' + hhmm;
        const wkMap = { '0': '日', '7': '日', '1': '一', '2': '二', '3': '三', '4': '四', '5': '五', '6': '六' };
        if (dow in wkMap) return '每周' + wkMap[dow] + ' ' + hhmm;
    }
    return raw;
}

function formatLogLines(lines) {
    if (!lines || !lines.length) return '暂无日志';
    return lines
        .map((line) => {
            const text = String(line == null ? '' : line);
            let cls = '';
            if (/✗|❌|ERROR|CRITICAL|失败|异常/.test(text)) cls = 'err';
            else if (/⚠|WARNING|警告|不确定|重试|跳过/.test(text)) cls = 'warn';
            else if (/✓|✅|成功|完成/.test(text)) cls = 'ok';
            return '<div class="log-line ' + cls + '">' + esc(text) + '</div>';
        })
        .join('');
}

function bytesToMbInput(bytes) {
    if (bytes === null || bytes === undefined || bytes === '') return '';
    const n = Number(bytes);
    if (isNaN(n) || n <= 0) return '';
    const mb = n / (1024 * 1024);
    return Number.isInteger(mb) ? String(mb) : String(Number(mb.toFixed(2)));
}

function mbInputToBytes(val) {
    const s = String(val == null ? '' : val).trim();
    if (!s) return null;
    const n = Number(s);
    if (isNaN(n) || n < 0) return null;
    return Math.round(n * 1024 * 1024);
}

function switchBtnHtml(id, checked, onclickExpr, labelText) {
    return '<button type="button" ' + (id ? 'id="' + esc(id) + '" ' : '') +
        'class="ui-switch" role="switch" aria-checked="' + (checked ? 'true' : 'false') +
        '" aria-label="' + esc(labelText || '切换开关') + '" onclick="' + onclickExpr + '"></button>';
}

async function api(url, opts = {}) {
    try {
        const resp = await fetch(url, opts);
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok && data.success === undefined) {
            data.success = false;
            if (!data.error) data.error = 'HTTP ' + resp.status;
        }
        return data;
    } catch (err) {
        return { success: false, error: err.message || '网络异常' };
    }
}

function fmtBytes(bytes) {
    const b = Number(bytes || 0);
    if (b <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(units.length - 1, Math.floor(Math.log(b) / Math.log(1024)));
    return (b / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1) + ' ' + units[i];
}

function fmtTime(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return esc(iso);
    return d.toLocaleString('zh-CN', { hour12: false });
}

function calcSkipped(s) {
    if (!s || typeof s !== 'object') return 0;
    if (typeof s.skipped === 'number') return s.skipped;
    return (s.skipped_ignored || 0) + (s.skipped_active || 0) + (s.skipped_unchanged || 0) + (s.skipped_filtered || 0);
}

function triggerLabel(src) {
    return { manual: '手动', schedule: '定时', cron: '定时', recovery: '自动恢复', manual_overwrite: '全量覆盖', bot: 'Bot' }[src] || (src || '-');
}

function runStateLabel(st) {
    return {
        QUEUED: '排队中', CHECKING: '检查中', RUNNING: '运行中', SUCCEEDED: '已完成', SUCCESS: '已完成',
        PARTIAL_FAILED: '部分失败', WAITING_RECOVERY: '等待恢复', NEEDS_RECONCILE: '待核对',
        FAILED: '失败', CANCELLED: '已取消', INTERRUPTED: '已中断',
    }[st] || st || '未知';
}

function normalizeTasks(syncList, strmList) {
    const mapOne = (raw, kind) => {
        const isSync = kind === 'sync';
        const key = kind + ':' + raw.id;
        const lr = raw.last_run || null;
        const rawStatus = raw.status || 'IDLE';
        const isRunning = rawStatus === 'RUNNING' || rawStatus === 'QUEUED';
        let stateCode = 3;
        if (isRunning) stateCode = 0;
        else if (rawStatus === 'ERROR' || (lr && lr.state === 'FAILED')) stateCode = 4;
        else if (lr && ['PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(lr.state)) stateCode = 5;
        else if (!raw.enabled || rawStatus === 'WAITING_RECOVERY') stateCode = 2;
        else if (raw.stats || (lr && lr.state === 'SUCCEEDED') || raw.last_run_time) stateCode = 1;

        const prog = raw.progress || {};
        const scanning = isRunning && (Boolean(prog.scanning) || prog.percent === null || prog.percent === undefined);
        const s = raw.stats || (lr && lr.stats) || null;
        let pct = 0;
        if (isRunning) pct = scanning ? 0 : Math.min(100, Math.max(0, Number(prog.percent || 0)));
        else if (stateCode === 1) pct = 100;
        else if (stateCode === 5 && s && Number(s.total) > 0) pct = Math.min(99, Math.round((((s.success || 0) + calcSkipped(s)) / Number(s.total)) * 100));

        const schedRaw = raw.schedule_type === 'CRON' ? (raw.cron_expression || 'Cron') : ('每 ' + (raw.interval || 300) + ' 秒');
        const schedText = raw.schedule_type === 'CRON' ? humanCron(raw.cron_expression) : schedRaw;
        const defaultIcon = isSync ? 0 : 2;
        const iconIdx = typeof pref.icons[key] === 'number' ? pref.icons[key] : defaultIcon;

        return {
            key, id: raw.id, kind, typeIdx: isSync ? 0 : 1, name: raw.name || '未命名',
            src: isSync ? raw.source_path : raw.source_dir,
            dst: isSync ? raw.target_path : raw.target_dir,
            targetType: isSync ? (raw.target_type || 'LOCAL') : 'LOCAL',
            schedText, schedRaw, nextRunTime: raw.next_run_time || null,
            stateCode, rawStatus, enabled: !!raw.enabled,
            pct, scanning, prog, stats: s, lastRun: lr,
            lastRunTime: (lr && (lr.finished_at || lr.started_at)) || raw.last_run_time,
            lastError: raw.last_error || (lr && (lr.error_message || lr.error_code)) || '',
            iconIdx, raw,
        };
    };
    return [
        ...(syncList || []).map((t) => mapOne(t, 'sync')),
        ...(strmList || []).map((t) => mapOne(t, 'strm')),
    ];
}

async function refreshAll(isPoll = false) {
    const [st, tk, sk, rn] = await Promise.all([
        api('/api/status'),
        api('/api/tasks'),
        api('/api/strm/tasks'),
        api('/api/runs?limit=60'),
    ]);
    if (st && st.system) statusData = st;
    if (tk && Array.isArray(tk.tasks)) syncTasksRaw = tk.tasks;
    if (sk && Array.isArray(sk.tasks)) strmTasksRaw = sk.tasks;
    if (rn && Array.isArray(rn.runs)) allRunsCache = rn.runs;
    allTasks = normalizeTasks(syncTasksRaw, strmTasksRaw);
    if (isPoll && (modal.open || panel.open || page !== 0 || document.querySelector('.menu') || document.activeElement?.id === 'find')) return;
    if (!modal.open && !panel.open) render();
}

async function refreshOpenListMeta() {
    const cfg = await api('/api/settings/openlist');
    const c = (cfg && cfg.config) || {};
    olState.url = c.url || '';
    olState.username = c.username || '';
    olState.public_url = c.public_url || '';
    olState.has_token = !!c.has_token;
    olState.has_password = !!c.has_password;
    olState.configured = !!olState.url;
    if (olState.url) {
        const br = await api('/api/openlist/browse?path=/');
        olState.connected = !!br.connected;
        olState.latency_ms = br.latency_ms;
        olState.error = br.error || '';
        if (br.connected && olBrowsePath === '/') olBrowseItems = br.items || [];
    } else {
        olState.connected = false;
        olBrowseItems = [];
    }
}

function go(n) {
    if (n !== 3 && logPageTimer) {
        clearInterval(logPageTimer);
        logPageTimer = null;
    }
    page = n;
    if (modal.open) modal.close();
    render();
}

function syncHeader() {
    const navEl = $('nav');
    if (navEl && !navEl.children.length) {
        const navIcons = ['home', 'cloud', 'layers', 'log', 'gear'];
        navEl.innerHTML = [0, 1, 2, 3, 4]
            .map((i) => '<button type="button" onclick="go(' + i + ')">' + ic(navIcons[i]) + pages[i] + '</button>')
            .join('');
    }
    if (navEl) {
        Array.from(navEl.children).forEach((el, i) => {
            el.classList.toggle('on', page === i);
            if (page === i) el.setAttribute('aria-current', 'page');
            else el.removeAttribute('aria-current');
        });
    }
    const toolsEl = $('#tools');
    if (toolsEl && !toolsEl.children.length) {
        toolsEl.innerHTML =
            btn('search', '快速操作 Ctrl + K', 'commands()') +
            '<button type="button" class="skinBtn" title="切换界面风格" onclick="theme()"><i></i>外观' + ic('down', 14) + '</button>' +
            btn('bell', '最近动态', 'updates()') +
            '<button type="button" class="avatar" title="系统设置" onclick="go(4)">' + ic('user', 19) + '</button>';
    }
}

function render() {
    const skinCls = skins[pref.skin] || 'peach';
    const isDark = pref.skin === 3;
    document.body.className =
        ([1, 2].includes(pref.view) && page === 0 ? (pref.view === 1 ? 'cards ' : 'desk ') : '') +
        skinCls + ' ' + (isDark ? 'dark ' : '') + (pref.compact ? 'compact' : '');

    syncHeader();

    if (page === 1) { renderOpenListPage(); return; }
    if (page === 2) { renderToolboxPage(); return; }
    if (page === 3) { renderLogsPage(); return; }
    if (page === 4) { renderSettingsPage(); return; }

    const activeCount = allTasks.filter((t) => t.stateCode === 0).length;
    const issueCount = allTasks.filter((t) => t.enabled && (t.stateCode === 4 || t.stateCode === 5)).length;
    const schedRunning = !!statusData.running;
    const sys = statusData.system || {};
    const heroLabel = activeCount > 0 ? '正在同步' : (schedRunning ? '调度器运行中' : '调度器已暂停');
    const heroMain = activeCount > 0 ? '<b>' + activeCount + '</b> 个任务运行中' : '<b>' + allTasks.length + '</b> 个已配置任务';
    const olText = olState.connected ? '已连接' : (olState.configured ? '异常' : '未配置');
    const diskFreeText = sys.disk_free ? fmtBytes(sys.disk_free) : '-';
    const resumeBtn = !schedRunning
        ? '<button type="button" class="primary" style="margin-left:14px;height:34px;padding:0 14px;font-size:13px;" onclick="toggleScheduler(true)">恢复调度</button>'
        : '';
    const retryAllBtn = issueCount > 0
        ? '<button type="button" class="btn-warn" onclick="retryAllIssues()">' + ic('sync', 14) + '重试异常 (' + issueCount + ')</button>'
        : '';

    main.innerHTML =
        '<section class="hero">' +
            illustration(pref.skin) +
            '<div class="label"><i class="pulse" style="' + ((activeCount > 0 || schedRunning) ? '' : 'background:#95a2b2;box-shadow:none') + '"></i>' + heroLabel + resumeBtn + '</div>' +
            '<div class="speed">' + heroMain + '</div>' +
            '<div class="stat">' +
                '<span><button type="button" class="stat-btn" onclick="openQueueDialog()">等待队列<strong>' + Number(statusData.queue_size || 0) + '</strong></button></span>' +
                '<span><button type="button" class="stat-btn" onclick="go(1)">OpenList<strong>' + olText + '</strong></button></span>' +
                '<span>CPU / 内存<strong>' + Math.round(sys.cpu_percent || 0) + '% · ' + Math.round(sys.memory_percent || 0) + '%</strong></span>' +
                '<span>磁盘可用<strong>' + diskFreeText + '</strong></span>' +
            '</div>' +
        '</section>' +
        '<div class="flex" style="gap:10px;flex-wrap:wrap;"><h1>同步任务</h1><div class="tools">' + retryAllBtn + cloudBtn() + '<button class="primary" onclick="openTaskEditor(null)">' + ic('plus', 19) + '新建任务</button></div></div>' +
        '<div class="bar flex"><div class="tabs"></div><div class="tools">' + viewbar() + btn('search', '搜索任务', 'toggleSearch()', searching ? 'on' : '') + '<div class="relative">' + btn('sort', '排序方式', 'sortMenu(this)', sortMode !== 'default' ? 'on' : '') + '</div><div class="relative">' + btn('filter', '筛选状态', 'filterMenu(this)', statusId >= 0 ? 'on' : '') + '</div></div></div>' +
        '<div id="searchbox"></div><div id="list"></div>';

    if (searching) renderSearchBox();
    renderTaskList();
}

function cloudBtn() {
    return '<button class="connect ' + (olState.connected ? 'linked' : '') + '" onclick="go(1)" title="OpenList 连接中心">' + ic('cloud', 19) + 'OpenList</button>';
}

function viewbar() {
    return '<div class="views" role="group" aria-label="任务布局">' +
        viewNames.map((n, i) => '<button aria-label="' + n + '" title="' + n + '" aria-pressed="' + (pref.view === i) + '" onclick="chooseView(' + i + ')">' + ic(['lines', 'home', 'split'][i], 17) + '<span>' + n + '</span></button>').join('') +
        '</div>';
}

function chooseView(i) {
    pref.view = i;
    savePref();
    render();
}

function folderIcon(t) {
    const idx = (t.iconIdx || 0) % iconNames.length;
    return '<span class="folder tone' + idx + '">' + ic(iconNames[idx], 23) + '</span>';
}

function stateBadge(t) {
    return '<span class="state s' + t.stateCode + '">' + ic(['sync', 'check', 'pause', 'clock', 'x', 'alert'][t.stateCode] || 'clock', 15) + states[t.stateCode] + '</span>';
}

function statsText(t) {
    if (t.stateCode === 0) {
        const sp = fmtSpeed(t.prog.speed_bps);
        if (t.scanning) return '发现 ' + (t.prog.discovered || 0) + ' · 处理 ' + (t.prog.done || 0) + (sp ? ' · ' + sp : '');
        return (t.prog.done || 0) + ' / ' + (t.prog.total || 0) + ' · ' + Math.floor(t.pct) + '%' + (sp ? ' · ' + sp : '');
    }
    if (t.stateCode === 5 && t.stats) {
        const u = Number(t.stats.uncertain || 0);
        return '成功 ' + (t.stats.success || 0) + ' · 失败 ' + (t.stats.failed || 0) + (u ? ' · 待核对 ' + u : '');
    }
    if (t.lastError && t.stateCode === 4) return t.lastError;
    if (t.stats) return '成功 ' + (t.stats.success || 0) + ' · 跳过 ' + calcSkipped(t.stats) + ' · 失败 ' + (t.stats.failed || 0);
    return t.enabled ? '尚未运行' : '已停用';
}

function targetTagLabel(t) {
    if (t.kind === 'strm') return 'STRM';
    if (t.targetType === 'OPENLIST') return 'OpenList';
    if (t.targetType === 'WEBDAV') return 'WebDAV';
    return '本地';
}

function fmtShortNext(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    return d.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' });
}

function endpointHtml(t, isDst) {
    const isRemote = isDst
        ? (t.kind === 'sync' && (t.targetType === 'WEBDAV' || t.targetType === 'OPENLIST'))
        : (t.kind === 'strm');
    const title = isDst
        ? (t.targetType === 'OPENLIST' ? 'OpenList' : (t.targetType === 'WEBDAV' ? 'WebDAV' : '本地目标'))
        : (isRemote ? 'OpenList' : '本地源');
    const path = isDst ? t.dst : t.src;
    return '<div class="dest">' + ic(isRemote ? 'cloud' : 'disk', 19) + '<div><b>' + title + '</b><small title="' + esc(path) + '">' + esc(path) + '</small></div></div>';
}

function routeHtml(t) {
    return '<div class="route">' + endpointHtml(t, false) +
        '<div class="wire w' + t.stateCode + '"><svg viewBox="0 0 100 20" preserveAspectRatio="none" aria-hidden="true"><path d="M0 10H98" stroke-dasharray="3 4" stroke="currentColor" fill="none" stroke-width="1.6"/><path d="M91 5L98 10L91 15" stroke="currentColor" stroke-width="1.7" fill="none"/></svg><i></i></div>' +
        endpointHtml(t, true) + '</div>';
}

function actionBtn(t, wide = false) {
    const running = t.stateCode === 0;
    const label = running ? '查看日志' : '立即运行';
    const act = running ? 'openTaskLogModal(\'' + escJs(t.key) + '\')' : 'triggerOne(\'' + escJs(t.key) + '\')';
    return '<button class="' + (wide ? 'primary' : 'play icon') + '" title="' + label + '" aria-label="' + label + '" onclick="' + act + '">' + ic(running ? 'log' : 'play', 15) + (wide ? label : '') + '</button>';
}

function renderTaskList() {
    const tabsEl = $('.tabs');
    if (tabsEl) {
        if (tabsEl.children.length !== types.length + 1 || tabsEl.dataset.total !== String(allTasks.length)) {
            tabsEl.innerHTML = ['全部', ...types].map((label, i) => '<button type="button" class="' + (i === typeFilter ? 'on' : '') + '" onclick="typeFilter=' + i + ';renderTaskList()">' + label + (i === 0 ? '<span class="count">' + allTasks.length + '</span>' : '') + '</button>').join('');
            tabsEl.dataset.total = String(allTasks.length);
        } else {
            Array.from(tabsEl.children).forEach((el, i) => el.classList.toggle('on', i === typeFilter));
        }
    }
    const listBox = $('#list');
    if (!listBox) return;

    const filtered = allTasks.filter((t) => {
        if (typeFilter && typeFilter !== t.typeIdx + 1) return false;
        if (statusId >= 0 && statusId !== t.stateCode) return false;
        if (searchQ && !(t.name + ' ' + t.src + ' ' + t.dst).toLowerCase().includes(searchQ.toLowerCase())) return false;
        return true;
    });

    if (sortMode === 'recent') {
        filtered.sort((a, b) => String(b.lastRunTime || '').localeCompare(String(a.lastRunTime || '')));
    } else if (sortMode === 'issue') {
        const rank = (sc) => ({ 4: 0, 5: 1, 0: 2, 3: 3, 1: 4, 2: 5 }[sc] ?? 6);
        filtered.sort((a, b) => rank(a.stateCode) - rank(b.stateCode));
    } else if (sortMode === 'name') {
        filtered.sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'));
    }

    if (!filtered.length) {
        listBox.innerHTML = '<div class="empty">没有匹配的任务 <button onclick="resetFilters()">查看全部</button></div>';
        return;
    }

    if (pref.view === 0) {
        listBox.innerHTML = filtered.map((t) => {
            const bar = t.stateCode === 0
                ? '<div class="track"><div class="' + (t.scanning ? 'indet' : '') + '" style="' + (t.scanning ? '' : 'width:' + t.pct + '%') + '"></div></div>'
                : '';
            const curLine = t.stateCode === 0 && t.prog.current_file
                ? '<div class="live-line" title="' + esc(t.prog.current_file) + '">正在传输：' + esc(t.prog.current_file) + (t.prog.current_size ? ' (' + fmtBytes(t.prog.current_size) + ')' : '') + '</div>'
                : '';
            return (
                '<div class="row" tabindex="0" onclick="openDetailDrawer(\'' + escJs(t.key) + '\')">' +
                    '<div class="name">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + (t.kind === 'strm' ? '<span class="tag">STRM</span>' : '') + '</h3><div class="path"><span>' + esc(t.src) + '</span>' + ic('arr', 14) + '<span>' + esc(t.dst) + '</span></div>' + curLine + '</div></div>' +
                    '<div class="schedule" title="' + esc(t.schedRaw) + '">' + ic('clock', 16) + esc(t.schedText) + '</div>' +
                    '<div class="progress">' + stateBadge(t) + (t.stateCode === 0 ? bar : '<div><small>' + esc(statsText(t)) + '</small></div>') + '</div>' +
                    '<div class="act" onclick="event.stopPropagation()">' + actionBtn(t) + '<div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div>' +
                '</div>'
            );
        }).join('');
        return;
    }

    if (pref.view === 1) {
        listBox.innerHTML = filtered.map((t) => {
            const bottomRight = t.stateCode === 0
                ? '<div class="track"><div class="' + (t.scanning ? 'indet' : '') + '" style="' + (t.scanning ? '' : 'width:' + t.pct + '%') + '"></div></div><small>' + esc(statsText(t)) + '</small>'
                : '<small title="' + esc(statsText(t)) + '">' + esc(statsText(t)) + '</small>';
            const nextTxt = t.enabled && t.nextRunTime ? (' · 下次 ' + fmtShortNext(t.nextRunTime)) : '';
            const curLine = t.stateCode === 0 && t.prog.current_file
                ? '<div class="live-line" title="' + esc(t.prog.current_file) + '">正在传输：' + esc(t.prog.current_file) + (t.prog.current_size ? ' (' + fmtBytes(t.prog.current_size) + ')' : '') + '</div>'
                : '';
            return (
                '<article class="transfer" tabindex="0" onclick="openDetailDrawer(\'' + escJs(t.key) + '\')">' +
                    '<div class="cardhead">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3><small title="' + esc(t.schedRaw) + '">' + targetTagLabel(t) + ' · ' + esc(t.schedText) + nextTxt + '</small></div><div class="act" onclick="event.stopPropagation()">' + actionBtn(t) + '<div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div></div>' +
                    routeHtml(t) +
                    '<div class="bottom">' + stateBadge(t) + bottomRight + '</div>' +
                    curLine +
                '</article>'
            );
        }).join('');
        return;
    }

    // 分栏工作台
    if (!filtered.some((t) => t.key === selectedTaskKey)) selectedTaskKey = filtered[0].key;
    const cur = filtered.find((t) => t.key === selectedTaskKey) || filtered[0];
    listBox.innerHTML =
        '<aside class="rail">' +
            filtered.map((t) => '<button class="' + (t.key === cur.key ? 'picked' : '') + '" aria-pressed="' + (t.key === cur.key) + '" onclick="selectedTaskKey=\'' + escJs(t.key) + '\';renderTaskList()" onkeydown="moveRail(event,this)">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3>' + stateBadge(t) + '</div></button>').join('') +
        '</aside>' +
        '<section class="focus pane">' + inspectorHtml(cur) + '</section>';
}

function moveRail(e, el) {
    const nxt = ['ArrowDown', 'ArrowRight'].includes(e.key) ? el.nextElementSibling : ['ArrowUp', 'ArrowLeft'].includes(e.key) ? el.previousElementSibling : null;
    if (nxt) { e.preventDefault(); nxt.click(); }
}

function inspectorHtml(t) {
    const recent = allRunsCache.filter((r) => r.task_id === t.id).slice(0, 5);
    const dialColor = t.stateCode === 4 ? '#dc5361' : (t.stateCode === 5 ? '#d4821c' : 'var(--blue)');
    const dialHtml = t.scanning
        ? '<div class="dial scanning" style="color:' + dialColor + '"><svg viewBox="0 0 110 110"><circle cx="55" cy="55" r="49" fill="none" stroke="var(--line)" stroke-width="6"/><circle class="arc" cx="55" cy="55" r="49" fill="none" stroke="currentColor" stroke-linecap="round" stroke-width="6" pathLength="100" stroke-dasharray="100" stroke-dashoffset="72"/></svg><strong class="dial-scan">扫描中</strong></div>'
        : '<div class="dial" style="color:' + dialColor + '"><svg viewBox="0 0 110 110"><circle cx="55" cy="55" r="49" fill="none" stroke="var(--line)" stroke-width="6"/><circle class="arc" cx="55" cy="55" r="49" fill="none" stroke="currentColor" stroke-linecap="round" stroke-width="6" pathLength="100" stroke-dasharray="100" stroke-dashoffset="' + (100 - Math.floor(t.pct)) + '"/></svg><strong>' + Math.floor(t.pct) + '<small>%</small></strong></div>';

    let banner = '';
    if (t.stateCode === 5) {
        const u = Number((t.stats && t.stats.uncertain) || 0);
        const ok = Number((t.stats && t.stats.success) || 0);
        banner = '<div class="banner-warn">' + ic('alert', 18) + '<div>上轮有 <b>' + (u || Number((t.stats && t.stats.failed) || 0)) + '</b> 个文件响应超时待核对' + (ok ? '（已完成 ' + ok + ' 个）' : '') + '。再次运行将自动跳过已成功项并核对补齐。</div></div>';
    } else if (t.stateCode === 4 && t.lastError) {
        banner = '<div class="banner-err">' + ic('alert', 18) + '<div>' + esc(t.lastError) + '</div></div>';
    }

    const raw = t.raw || {};
    const metaTags = [];
    metaTags.push('目标：' + targetTagLabel(t));
    if (t.kind === 'sync') {
        const rules = [];
        if (raw.rule_not_exists) rules.push('不存在');
        if (raw.rule_size_diff) rules.push('大小不同');
        if (raw.rule_mtime_newer) rules.push('较新');
        if (raw.overwrite_existing) rules.push('始终覆盖');
        if (rules.length) metaTags.push('规则：' + rules.join(' / '));
        if (raw.delete_source) metaTags.push('清源：' + (raw.delete_delay_days ?? 0) + ' 天后复核');
    }
    if (t.enabled && t.nextRunTime) metaTags.push('下次：' + fmtTime(t.nextRunTime));

    const liveRow = t.stateCode === 0 && t.prog.current_file
        ? '<div class="live-line" style="margin:6px 0 0" title="' + esc(t.prog.current_file) + '">当前文件：' + esc(t.prog.current_file) + (t.prog.current_size ? ' (' + fmtBytes(t.prog.current_size) + ')' : '') + '</div>'
        : '';

    const runBtnText = t.stateCode === 5 ? '补跑核对' : (t.stateCode === 4 ? '立即重试' : '');
    const primaryAct = t.stateCode === 0
        ? actionBtn(t, true)
        : '<button class="primary" onclick="triggerOne(\'' + escJs(t.key) + '\')">' + ic('play', 15) + (runBtnText || '立即运行') + '</button>';

    return (
        '<div class="inspector">' +
            '<div class="cardhead">' + folderIcon(t) + '<div class="info"><h3>' + esc(t.name) + '</h3><small>' + targetTagLabel(t) + (t.lastRunTime ? ' · 上次 ' + fmtRelative(t.lastRunTime) : '') + '</small></div><div class="relative">' + btn('more', '更多操作', 'taskMenu(this,\'' + escJs(t.key) + '\')') + '</div></div>' +
            banner +
            '<div class="measure">' +
                dialHtml +
                '<div>' + stateBadge(t) + '<div class="when" title="' + esc(t.schedRaw) + '">' + ic('clock', 15) + esc(t.schedText) + '</div><div class="when"><small>' + esc(statsText(t)) + '</small></div>' + liveRow + '</div>' +
            '</div>' +
            routeHtml(t) +
            '<div class="meta-row">' + metaTags.map((m) => '<span>' + esc(m) + '</span>').join('') + '</div>' +
            '<div class="detailButtons">' + primaryAct + '<button onclick="openEditByKey(\'' + escJs(t.key) + '\')">' + ic('pencil', 16) + '编辑任务</button></div>' +
            '<h3>最近运行</h3>' +
            '<div class="history">' +
                (recent.length
                    ? recent.map((r) => {
                        const rs = r.stats || {};
                        const brief = rs.total ? ('成 ' + (rs.success || 0) + ' / 跳 ' + calcSkipped(rs) + (rs.failed ? ' / 败 ' + rs.failed : '')) : '';
                        return '<div><small style="flex:0 0 auto">' + fmtRelative(r.created_at) + '</small><span style="flex:1">' + esc(runStateLabel(r.state)) + (brief ? ' <small>' + brief + '</small>' : '') + '</span><small>' + fmtDuration(r.started_at, r.finished_at) + ' · ' + esc(triggerLabel(r.trigger_source)) + '</small></div>';
                    }).join('')
                    : '<small>暂无运行记录</small>') +
            '</div>' +
        '</div>'
    );
}

function openDetailDrawer(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    selectedTaskKey = detailTaskKey = key;
    dialog('任务详情', inspectorHtml(t));
    modal.classList.add('detail-card');
}

function dialog(title, html) {
    modal.classList.remove('drawer', 'detail-card');
    document.querySelector('.menu')?.remove();
    modal.innerHTML = '<div class="flex"><h2>' + esc(title) + '</h2>' + btn('x', '关闭', 'modal.close()') + '</div>' + html;
    if (!modal.open) modal.showModal();
}

function showPanel(title, html) {
    panel.innerHTML = '<div class="flex"><h2>' + esc(title) + '</h2>' + btn('x', '关闭', 'panel.close()') + '</div>' + html;
    if (!panel.open) panel.showModal();
}

function renderSearchBox() {
    $('#searchbox').innerHTML = '<input type="search" id="find" placeholder="搜索任务或路径" value="' + esc(searchQ) + '" oninput="searchQ=this.value;renderTaskList()">';
    $('#find').focus();
}

function toggleSearch() {
    searching = !searching;
    searchQ = '';
    render();
}

function resetFilters() {
    searchQ = '';
    typeFilter = 0;
    statusId = -1;
    searching = false;
    render();
}

function openMenu(el, html) {
    const existing = $('.menu');
    if (existing) {
        const same = existing.parentElement === el.parentElement;
        existing.remove();
        if (same) return;
    }
    el.insertAdjacentHTML('afterend', '<div class="menu">' + html + '</div>');
    const m = $('.menu');
    if (m && m.getBoundingClientRect().bottom > innerHeight) m.style.cssText = 'top:auto;bottom:100%';
}

document.addEventListener('click', (e) => { if (!e.target.closest('.relative')) $('.menu')?.remove(); }, true);

function filterMenu(el) {
    openMenu(el, ['全部状态', ...states].map((s, j) => '<button onclick="statusId=' + (j - 1) + ';renderTaskList()">' + s + (j - 1 === statusId ? ic('check', 15) : '') + '</button>').join(''));
}

function sortMenu(el) {
    const opts = [
        ['default', '默认顺序'],
        ['issue', '异常 / 待核对优先'],
        ['recent', '最近运行优先'],
        ['name', '按名称排序'],
    ];
    openMenu(el, opts.map(([k, n]) => '<button onclick="sortMode=\'' + k + '\';renderTaskList()">' + n + (sortMode === k ? ic('check', 15) : '') + '</button>').join(''));
}

async function retryAllIssues() {
    const list = allTasks.filter((t) => t.enabled && (t.stateCode === 4 || t.stateCode === 5));
    if (!list.length) { toast('没有异常或待核对的任务'); return; }
    let ok = 0;
    for (const t of list) {
        const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) + '/trigger' : '/api/strm/tasks/' + encodeURIComponent(t.id) + '/trigger';
        const res = await api(url, { method: 'POST' });
        if (res.success) ok++;
    }
    toast('已将 ' + ok + ' / ' + list.length + ' 个任务加入重试队列');
    await refreshAll();
}

async function toggleScheduler(start) {
    const res = await api(start ? '/api/scheduler/start' : '/api/scheduler/stop', { method: 'POST' });
    toast(res.success ? (start ? '调度器已启动' : '调度器已暂停') : (res.error || '操作失败'));
    await refreshAll();
}

async function openQueueDialog() {
    const pool = statusData.execution_pool || {};
    const active = pool.active_tasks || [];
    const q = await api('/api/runs?limit=12');
    const queued = (q.runs || []).filter((r) => ['QUEUED', 'CHECKING', 'RUNNING', 'WAITING_RECOVERY'].includes(r.state));
    const activeHtml = active.length
        ? active.map((a) => '<div class="toolRow"><div><h3>' + esc(a.task_name || a.task_id) + '</h3><small>' + esc(a.storage_id || '-') + '</small></div><span class="pill-tag run">执行中</span></div>').join('')
        : '';
    const qHtml = queued.length
        ? queued.map((r) => '<div class="toolRow"><div><h3>' + esc(r.task_name || r.task_id) + '</h3><small>' + fmtRelative(r.created_at) + ' · ' + esc(triggerLabel(r.trigger_source)) + '</small></div><span class="pill-tag run">' + esc(runStateLabel(r.state)) + '</span></div>').join('')
        : (!active.length ? '<div class="empty-note">当前没有排队或执行中的任务</div>' : '');
    dialog(
        '执行队列与活动任务',
        '<div class="kv-grid"><div class="kv-item"><small>等待队列</small><strong>' + Number(statusData.queue_size || 0) + '</strong></div><div class="kv-item"><small>活动槽位</small><strong>' + Number(pool.active_count || 0) + ' / ' + Number(pool.max_workers || 2) + '</strong></div></div>' +
            activeHtml + qHtml +
            '<div class="foot"><button class="primary" onclick="modal.close()">关闭</button></div>'
    );
}

function taskMenu(el, key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    openMenu(
        el,
        '<button onclick="triggerOne(\'' + escJs(key) + '\')">立即运行</button>' +
            '<button onclick="toggleEnable(\'' + escJs(key) + '\')">' + (t.enabled ? '停用任务' : '启用任务') + '</button>' +
            '<button onclick="fullOverwrite(\'' + escJs(key) + '\')">全量覆盖</button>' +
            '<button onclick="openTaskLogModal(\'' + escJs(key) + '\')">实时日志</button>' +
            '<button onclick="openEditByKey(\'' + escJs(key) + '\')">编辑任务</button>' +
            '<button onclick="openEditByKey(\'' + escJs(key) + '\',true)">复制任务</button>' +
            '<button class="danger" onclick="confirmDelete(\'' + escJs(key) + '\')">删除任务</button>'
    );
}

async function triggerOne(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) + '/trigger' : '/api/strm/tasks/' + encodeURIComponent(t.id) + '/trigger';
    const res = await api(url, { method: 'POST' });
    toast(res.success ? '已加入执行队列：' + t.name : (res.error || '触发失败'));
    await refreshAll();
}

async function toggleEnable(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    let res;
    if (t.kind === 'sync') {
        res = await api('/api/tasks/' + encodeURIComponent(t.id), {
            method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled: !t.enabled }),
        });
    } else {
        res = await api('/api/strm/tasks/' + encodeURIComponent(t.id) + '/toggle', { method: 'POST' });
    }
    toast(res.success ? (t.enabled ? '已停用' : '已启用') : (res.error || '操作失败'));
    await refreshAll();
}

async function fullOverwrite(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) + '/full-overwrite' : '/api/strm/tasks/' + encodeURIComponent(t.id) + '/full-overwrite';
    const res = await api(url, { method: 'POST' });
    toast(res.success ? '已触发全量覆盖' : (res.error || '触发失败'));
    await refreshAll();
}

let logModalAuto = true;

async function openTaskLogModal(key, preserveScroll = false) {
    clearInterval(logModalTimer);
    logModalTimer = null;
    const t = allTasks.find((x) => x.key === key);
    const id = t ? t.id : 'general';
    const res = await api('/api/logs?task_id=' + encodeURIComponent(id));
    const logs = res.logs || [];
    const oldBox = modal.querySelector('.log-box');
    const prevTop = oldBox ? oldBox.scrollTop : 0;
    const atBottom = oldBox ? (oldBox.scrollHeight - oldBox.scrollTop - oldBox.clientHeight < 40) : true;

    if (preserveScroll && oldBox) {
        oldBox.innerHTML = formatLogLines(logs);
        oldBox.scrollTop = atBottom ? oldBox.scrollHeight : prevTop;
    } else {
        dialog(
            (t ? t.name : '全局') + ' · 日志',
            '<div class="flex" style="margin-top:10px;margin-bottom:10px;"><small>共 ' + logs.length + ' 行</small><div class="tools">' +
                '<button type="button" class="pill-toggle ' + (logModalAuto ? 'on' : '') + '" onclick="logModalAuto=!logModalAuto;openTaskLogModal(\'' + escJs(key) + '\')">' + (logModalAuto ? '自动刷新：开' : '自动刷新：关') + '</button>' +
                '<button type="button" onclick="openTaskLogModal(\'' + escJs(key) + '\')">刷新</button>' +
            '</div></div>' +
            '<div class="log-box">' + formatLogLines(logs) + '</div>' +
            '<div class="foot"><button class="primary" onclick="modal.close()">关闭</button></div>'
        );
        const nb = modal.querySelector('.log-box');
        if (nb) nb.scrollTop = nb.scrollHeight;
    }
    if (logModalAuto && modal.open) {
        logModalTimer = setInterval(() => {
            if (!modal.open || !modal.querySelector('.log-box')) {
                clearInterval(logModalTimer);
                logModalTimer = null;
                return;
            }
            openTaskLogModal(key, true);
        }, 2500);
    }
}

function confirmDelete(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    dialog(
        '删除任务？',
        '<p>' + esc(t.name) + '</p><small>仅删除任务配置，保留本地与网盘文件。</small>' +
            '<div class="foot"><button onclick="modal.close()">取消</button><button class="danger" onclick="doDelete(\'' + escJs(key) + '\')">确认删除</button></div>'
    );
}

async function doDelete(key) {
    const t = allTasks.find((x) => x.key === key);
    if (!t) return;
    const url = t.kind === 'sync' ? '/api/tasks/' + encodeURIComponent(t.id) : '/api/strm/tasks/' + encodeURIComponent(t.id);
    const res = await api(url, { method: 'DELETE' });
    modal.close();
    toast(res.success ? '任务已删除' : (res.error || '删除失败'));
    await refreshAll();
}

async function updates() {
    const res = await api('/api/runs?limit=6');
    const items = res.runs || [];
    dialog(
        '最近动态',
        (items.length
            ? items.map((r) => '<div class="log flex"><small>' + fmtTime(r.created_at) + '</small><span>' + esc(r.task_name || r.task_id) + '</span>' + esc(runStateLabel(r.state)) + '</div>').join('')
            : '<div class="empty-note">暂无最近运行</div>') +
            '<div class="foot"><button class="primary" onclick="go(3)">查看全部日志</button></div>'
    );
}

function openEditByKey(key, isCopy = false) {
    const t = allTasks.find((x) => x.key === key);
    if (t) openTaskEditor(t, isCopy);
}

// ==================== 新建 / 编辑任务弹窗 ====================
function openTaskEditor(taskObj = null, isCopy = false, forceKindIdx = null, preset = null) {
    const isEdit = Boolean(taskObj && !isCopy);
    let kindIdx = forceKindIdx !== null ? forceKindIdx : (taskObj ? taskObj.typeIdx : 0);
    const raw = Object.assign({}, (taskObj && taskObj.raw) || {}, preset || {});
    let pickedIcon = taskObj ? taskObj.iconIdx : (kindIdx === 1 ? 2 : 0);

    function drawForm() {
        const isStrm = kindIdx === 1;
        const stype = raw.schedule_type || 'CRON';
        const cronVal = raw.cron_expression || '0 2 * * *';
        const intervalVal = raw.interval || (isStrm ? 3600 : 300);
        const curTargetType = raw.target_type || 'LOCAL';
        const isLocalTarget = curTargetType === 'LOCAL';
        const srcMode = isStrm ? 'openlist' : 'local';
        const dstMode = isStrm ? 'local' : (curTargetType === 'OPENLIST' ? 'openlist' : (curTargetType === 'WEBDAV' ? 'webdav' : 'local'));
        const dstTitle = curTargetType === 'OPENLIST' ? 'OpenList 远端目录 *' : (curTargetType === 'WEBDAV' ? 'WebDAV 远端目录 *' : '目标目录 *');
        const dstPh = curTargetType === 'OPENLIST' ? '/123网盘/备份' : (curTargetType === 'WEBDAV' ? '/backup/电影' : '/CloudDrive/电影');
        const suffixVal = Array.isArray(raw.suffix_list) ? raw.suffix_list.join(', ') : (raw.suffix_list || '');

        const iconPickerHtml =
            '<label>任务图标<div class="icon-picker">' +
                iconNames.map((n, idx) => '<button type="button" class="tone' + idx + (pickedIcon === idx ? ' active' : '') + '" data-ic="' + idx + '" title="选择图标">' + ic(n, 20) + '</button>').join('') +
            '</div></label>';

        const commonBottom =
            '<div class="form-row-2">' +
                '<label>调度类型<div class="select"><select name="schedule_type" id="tf-stype"><option value="CRON" ' + (stype === 'CRON' ? 'selected' : '') + '>Cron 定时</option><option value="INTERVAL" ' + (stype === 'INTERVAL' ? 'selected' : '') + '>固定间隔</option></select>' + ic('down', 16) + '</div></label>' +
                '<label id="tf-cron-wrap" style="' + (stype === 'CRON' ? '' : 'display:none') + '">Cron 表达式<div class="picker"><input name="cron_expression" id="tf-cron" value="' + esc(cronVal) + '"><button type="button" onclick="pickCronPreset()">预设</button></div></label>' +
                '<label id="tf-int-wrap" style="' + (stype === 'INTERVAL' ? '' : 'display:none') + '">同步间隔 (秒)<input type="number" min="5" name="interval" value="' + Number(intervalVal) + '"></label>' +
            '</div>';

        const syncExtra =
            '<div class="storage">目标类型<div class="choose">' +
                '<button type="button" id="tt-local" class="' + (curTargetType === 'LOCAL' ? 'on' : '') + '" onclick="switchTaskTarget(\'LOCAL\')">本地 / 挂载盘</button>' +
                '<button type="button" id="tt-ol" class="' + (curTargetType === 'OPENLIST' ? 'on' : '') + '" onclick="switchTaskTarget(\'OPENLIST\')">' + ic('cloud', 15) + 'OpenList</button>' +
                '<button type="button" id="tt-dav" class="' + (curTargetType === 'WEBDAV' ? 'on' : '') + '" onclick="switchTaskTarget(\'WEBDAV\')">' + ic('cloud', 15) + 'WebDAV</button>' +
            '</div><input type="hidden" name="target_type" id="tf-tt" value="' + esc(curTargetType) + '"></div>' +
            '<label>源目录 *<div class="picker"><input required name="source_path" id="tf-src" value="' + esc(raw.source_path || '') + '" placeholder="/downloads/电影"><button type="button" onclick="openDirPicker(\'' + srcMode + '\', $(\'#tf-src\').value, v=>$(\'#tf-src\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            '<label id="tf-dst-label"><span id="tf-dst-title">' + dstTitle + '</span><div class="picker"><input required name="target_path" id="tf-dst" value="' + esc(raw.target_path || '') + '" placeholder="' + esc(dstPh) + '"><button type="button" id="tf-dst-pick" onclick="openDirPicker(\'' + dstMode + '\', $(\'#tf-dst\').value, v=>$(\'#tf-dst\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            commonBottom +
            '<details><summary>更多选项（规则、过滤、挂载保护、清源策略）</summary>' +
                '<div id="tf-local-only" style="' + (isLocalTarget ? '' : 'display:none') + '">' +
                    '<div class="form-row-2">' +
                        '<label>写入方式<div class="select"><select name="copy_mode"><option value="COPY" ' + ((raw.copy_mode || 'COPY') === 'COPY' ? 'selected' : '') + '>复制文件</option><option value="HARDLINK" ' + (raw.copy_mode === 'HARDLINK' ? 'selected' : '') + '>硬链接</option><option value="SYMLINK" ' + (raw.copy_mode === 'SYMLINK' ? 'selected' : '') + '>软链接</option></select>' + ic('down', 16) + '</div></label>' +
                        '<label>线程数<div class="select"><select name="thread_count">' + [1, 2, 4, 8].map((n) => '<option value="' + n + '" ' + (Number(raw.thread_count || 1) === n ? 'selected' : '') + '>' + n + ' 线程</option>').join('') + '</select>' + ic('down', 16) + '</div></label>' +
                    '</div>' +
                    '<label class="chk-row"><span>目标是网络云盘（限速与重试优化）</span><input type="checkbox" name="is_slow_storage" ' + (raw.is_slow_storage ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>启用挂载身份检查（防断挂误写）</span><input type="checkbox" id="tf-mount-chk" name="require_mount_check" ' + (raw.require_mount_check ? 'checked' : '') + '></label>' +
                    '<div id="tf-mount-extra" style="' + (raw.require_mount_check ? '' : 'display:none') + '">' +
                        '<div class="form-row-2">' +
                            '<label>检查侧<div class="select"><select name="mount_check_target"><option value="TARGET" ' + ((raw.mount_check_target || 'TARGET') === 'TARGET' ? 'selected' : '') + '>目标端</option><option value="SOURCE" ' + (raw.mount_check_target === 'SOURCE' ? 'selected' : '') + '>源端</option><option value="BOTH" ' + (raw.mount_check_target === 'BOTH' ? 'selected' : '') + '>两端</option></select>' + ic('down', 16) + '</div></label>' +
                            '<label>挂载标识文件<input name="expected_mount_marker" value="' + esc(raw.expected_mount_marker || '') + '" placeholder=".mounted"></label>' +
                        '</div>' +
                        '<label>预期挂载源 (mountinfo)<input name="expected_mount_source" value="' + esc(raw.expected_mount_source || '') + '" placeholder="留空不校验"></label>' +
                    '</div>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label class="chk-row"><span>不存在时同步</span><input type="checkbox" name="rule_not_exists" ' + ((raw.rule_not_exists ?? true) ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>大小不同时同步</span><input type="checkbox" name="rule_size_diff" ' + (raw.rule_size_diff ? 'checked' : '') + '></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label class="chk-row"><span>源文件较新时同步</span><input type="checkbox" name="rule_mtime_newer" ' + (raw.rule_mtime_newer ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>始终覆盖已存在</span><input type="checkbox" name="overwrite_existing" ' + (raw.overwrite_existing ? 'checked' : '') + '></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label>后缀过滤<div class="select"><select name="suffix_mode"><option value="NONE" ' + ((raw.suffix_mode || 'NONE') === 'NONE' ? 'selected' : '') + '>不过滤</option><option value="INCLUDE" ' + (raw.suffix_mode === 'INCLUDE' ? 'selected' : '') + '>仅同步以下后缀</option><option value="EXCLUDE" ' + (raw.suffix_mode === 'EXCLUDE' ? 'selected' : '') + '>排除以下后缀</option></select>' + ic('down', 16) + '</div></label>' +
                    '<label>后缀列表<input name="suffix_list" value="' + esc(suffixVal) + '" placeholder="mp4, mkv, srt"></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label>最小大小 (MB)<input type="number" step="any" min="0" name="size_min_mb" value="' + esc(bytesToMbInput(raw.size_min_bytes)) + '" placeholder="不限制"></label>' +
                    '<label>最大大小 (MB)<input type="number" step="any" min="0" name="size_max_mb" value="' + esc(bytesToMbInput(raw.size_max_bytes)) + '" placeholder="不限制"></label>' +
                '</div>' +
                '<label class="chk-row"><span>同步后延迟删除源文件</span><input type="checkbox" id="tf-del-chk" name="delete_source" ' + (raw.delete_source ? 'checked' : '') + '></label>' +
                '<div id="tf-del-extra" style="' + (raw.delete_source ? '' : 'display:none') + '">' +
                    '<div id="tf-remote-del-hint" class="hint" style="margin-top:8px;font-size:12.5px;' + (isLocalTarget ? 'display:none' : '') + '">' + ic('shield', 16) + '远端目标到期后将实时校验本地哈希未变且远端文件存在且大小一致（需在设置中开启可复核自动清源总开关）。</div>' +
                    '<div class="form-row-2">' +
                        '<label>延迟天数<input type="number" min="0" name="delete_delay_days" value="' + (raw.delete_delay_days ?? '') + '" placeholder="0 表示立即"></label>' +
                        '<label>计时基准<div class="select"><select name="delete_time_base"><option value="SYNC_COMPLETE" ' + ((raw.delete_time_base || 'SYNC_COMPLETE') === 'SYNC_COMPLETE' ? 'selected' : '') + '>同步完成后</option><option value="FILE_CREATE" ' + (raw.delete_time_base === 'FILE_CREATE' ? 'selected' : '') + '>文件创建时间</option></select>' + ic('down', 16) + '</div></label>' +
                    '</div>' +
                    '<div class="form-row-2">' +
                        '<label class="chk-row"><span>清理空上级目录</span><input type="checkbox" name="delete_parent" ' + (raw.delete_parent ? 'checked' : '') + '></label>' +
                        '<label>向上层级<input type="number" min="0" name="delete_parent_levels" value="' + Number(raw.delete_parent_levels || 0) + '"></label>' +
                    '</div>' +
                '</div>' +
            '</details>';

        const strmExtra =
            '<label>OpenList 远端目录 *<div class="picker"><input required name="source_dir" id="tf-src" value="' + esc(raw.source_dir || '') + '" placeholder="/123网盘/电影"><button type="button" onclick="openDirPicker(\'openlist\', $(\'#tf-src\').value, v=>$(\'#tf-src\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            '<label>本地 STRM 输出目录 *<div class="picker"><input required name="target_dir" id="tf-dst" value="' + esc(raw.target_dir || '') + '" placeholder="/media/strm/电影"><button type="button" onclick="openDirPicker(\'local\', $(\'#tf-dst\').value, v=>$(\'#tf-dst\').value=v)">' + ic('dir', 16) + '浏览</button></div></label>' +
            commonBottom +
            '<details><summary>更多选项（生成模式、元数据与保护）</summary>' +
                '<div class="form-row-2">' +
                    '<label>STRM 模式<div class="select"><select name="mode"><option value="AlistURL" ' + ((raw.mode || 'AlistURL') === 'AlistURL' ? 'selected' : '') + '>OpenList URL</option><option value="RawURL" ' + (raw.mode === 'RawURL' ? 'selected' : '') + '>Raw URL</option><option value="AlistPath" ' + (raw.mode === 'AlistPath' ? 'selected' : '') + '>OpenList Path</option></select>' + ic('down', 16) + '</div></label>' +
                    '<label>其他扩展名<input name="other_ext" value="' + esc(raw.other_ext || '') + '" placeholder=".xml,.lrc"></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label class="chk-row"><span>覆盖已有 STRM</span><input type="checkbox" name="overwrite" ' + (raw.overwrite ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>扁平化目录</span><input type="checkbox" name="flatten_mode" ' + (raw.flatten_mode ? 'checked' : '') + '></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label class="chk-row"><span>同步字幕</span><input type="checkbox" name="subtitle" ' + (raw.subtitle ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>同步图片</span><input type="checkbox" name="image" ' + (raw.image ? 'checked' : '') + '></label>' +
                '</div>' +
                '<div class="form-row-2">' +
                    '<label class="chk-row"><span>同步 NFO</span><input type="checkbox" name="nfo" ' + (raw.nfo ? 'checked' : '') + '></label>' +
                    '<label class="chk-row"><span>同步远端删除</span><input type="checkbox" name="sync_server" ' + (raw.sync_server ? 'checked' : '') + '></label>' +
                '</div>' +
                '<label class="chk-row"><span>反向删除本地多余文件</span><input type="checkbox" name="sync_local_delete" ' + (raw.sync_local_delete ? 'checked' : '') + '></label>' +
                '<label>忽略路径正则<input name="sync_ignore" value="' + esc(raw.sync_ignore || '') + '" placeholder="例如：/temp/"></label>' +
            '</details>';

        const typeSelect = isEdit
            ? ''
            : '<label>任务类型<div class="choose"><button type="button" class="' + (!isStrm ? 'on' : '') + '" id="tk-0">网盘备份</button><button type="button" class="' + (isStrm ? 'on' : '') + '" id="tk-1">STRM</button></div></label>';

        dialog(
            isEdit ? '编辑任务' : '新建任务',
            '<form id="task-form">' +
                typeSelect +
                '<label>任务名称 *<input required name="name" value="' + esc((raw.name || '') + (isCopy ? ' 副本' : '')) + '" placeholder="例如：电影库备份"></label>' +
                iconPickerHtml +
                (isStrm ? strmExtra : syncExtra) +
                '<div class="foot"><button type="button" onclick="modal.close()">取消</button><button class="primary">' + (isEdit ? '保存更改' : '创建任务') + '</button></div>' +
            '</form>'
        );

        modal.querySelectorAll('.icon-picker button').forEach((b) => {
            b.onclick = () => {
                pickedIcon = Number(b.dataset.ic);
                modal.querySelectorAll('.icon-picker button').forEach((x) => x.classList.toggle('active', Number(x.dataset.ic) === pickedIcon));
            };
        });
        if (!isEdit) {
            $('#tk-0').onclick = () => { kindIdx = 0; drawForm(); };
            $('#tk-1').onclick = () => { kindIdx = 1; drawForm(); };
        }
        $('#tf-stype').onchange = (e) => {
            const cron = e.target.value === 'CRON';
            $('#tf-cron-wrap').style.display = cron ? '' : 'none';
            $('#tf-int-wrap').style.display = cron ? 'none' : '';
        };
        const mchk = $('#tf-mount-chk');
        if (mchk) mchk.onchange = () => { $('#tf-mount-extra').style.display = mchk.checked ? '' : 'none'; };
        const dchk = $('#tf-del-chk');
        if (dchk) dchk.onchange = () => { $('#tf-del-extra').style.display = dchk.checked ? '' : 'none'; };
        $('#task-form').onsubmit = (e) => submitTaskForm(e, isEdit ? taskObj : null, kindIdx, pickedIcon);
    }
    drawForm();
}

function switchTaskTarget(tt) {
    $('#tf-tt').value = tt;
    const isLocal = tt === 'LOCAL';
    $('#tt-local')?.classList.toggle('on', isLocal);
    $('#tt-ol')?.classList.toggle('on', tt === 'OPENLIST');
    $('#tt-dav')?.classList.toggle('on', tt === 'WEBDAV');
    const titleEl = $('#tf-dst-title');
    if (titleEl) {
        titleEl.textContent = tt === 'OPENLIST' ? 'OpenList 远端目录 *' : (tt === 'WEBDAV' ? 'WebDAV 远端目录 *' : '目标目录 *');
    }
    const dstInput = $('#tf-dst');
    if (dstInput) {
        dstInput.placeholder = tt === 'OPENLIST' ? '/123网盘/备份' : (tt === 'WEBDAV' ? '/backup/电影' : '/CloudDrive/电影');
    }
    const localBox = $('#tf-local-only');
    if (localBox) localBox.style.display = isLocal ? '' : 'none';
    const remoteHint = $('#tf-remote-del-hint');
    if (remoteHint) remoteHint.style.display = isLocal ? 'none' : '';
    const pick = $('#tf-dst-pick');
    const mode = tt === 'OPENLIST' ? 'openlist' : (tt === 'WEBDAV' ? 'webdav' : 'local');
    if (pick) pick.onclick = () => openDirPicker(mode, $('#tf-dst').value, (v) => { $('#tf-dst').value = v; });
    if (!isLocal) {
        const cm = document.querySelector('#task-form select[name="copy_mode"]');
        if (cm) cm.value = 'COPY';
    }
}

async function submitTaskForm(e, existingTask, kindIdx, pickedIcon = 0) {
    e.preventDefault();
    const f = e.target;
    const isStrm = kindIdx === 1;
    const stype = f.schedule_type.value;
    let payload;
    if (!isStrm) {
        const rawSuffix = (f.suffix_list?.value || '').trim();
        const suffixList = rawSuffix
            ? rawSuffix.replaceAll(';', ',').split(',').map((s) => s.trim().toLowerCase().replace(/^\./, '')).filter(Boolean)
            : null;
        payload = {
            name: f.name.value.trim(),
            source_path: f.source_path.value.trim(),
            target_path: f.target_path.value.trim(),
            target_type: f.target_type.value,
            schedule_type: stype,
            cron_expression: stype === 'CRON' ? f.cron_expression.value.trim() : null,
            interval: Number(f.interval?.value || 300),
            copy_mode: f.target_type.value === 'LOCAL' ? (f.copy_mode ? f.copy_mode.value : 'COPY') : 'COPY',
            thread_count: Number(f.thread_count?.value || 1),
            is_slow_storage: !!f.is_slow_storage?.checked,
            require_mount_check: !!f.require_mount_check?.checked,
            mount_check_target: f.mount_check_target ? f.mount_check_target.value : 'TARGET',
            expected_mount_marker: f.expected_mount_marker ? f.expected_mount_marker.value.trim() : null,
            expected_mount_source: f.expected_mount_source ? f.expected_mount_source.value.trim() : null,
            rule_not_exists: !!f.rule_not_exists?.checked,
            rule_size_diff: !!f.rule_size_diff?.checked,
            rule_mtime_newer: !!f.rule_mtime_newer?.checked,
            overwrite_existing: !!f.overwrite_existing?.checked,
            suffix_mode: f.suffix_mode ? f.suffix_mode.value : 'NONE',
            suffix_list: suffixList,
            size_min_bytes: mbInputToBytes(f.size_min_mb?.value),
            size_max_bytes: mbInputToBytes(f.size_max_mb?.value),
            delete_source: !!f.delete_source?.checked,
            delete_delay_days: f.delete_delay_days && f.delete_delay_days.value !== '' ? Number(f.delete_delay_days.value) : null,
            delete_time_base: f.delete_time_base ? f.delete_time_base.value : 'SYNC_COMPLETE',
            delete_parent: !!f.delete_parent?.checked,
            delete_parent_levels: Number(f.delete_parent_levels?.value || 0),
        };
    } else {
        payload = {
            name: f.name.value.trim(),
            source_dir: f.source_dir.value.trim(),
            target_dir: f.target_dir.value.trim(),
            schedule_type: stype,
            cron_expression: stype === 'CRON' ? f.cron_expression.value.trim() : null,
            interval: Number(f.interval?.value || 3600),
            mode: f.mode ? f.mode.value : 'AlistURL',
            other_ext: (f.other_ext?.value || '').trim(),
            overwrite: !!f.overwrite?.checked,
            flatten_mode: !!f.flatten_mode?.checked,
            subtitle: !!f.subtitle?.checked,
            image: !!f.image?.checked,
            nfo: !!f.nfo?.checked,
            sync_server: !!f.sync_server?.checked,
            sync_local_delete: !!f.sync_local_delete?.checked,
            sync_ignore: (f.sync_ignore?.value || '').trim() || null,
        };
    }

    const url = existingTask
        ? (isStrm ? '/api/strm/tasks/' + encodeURIComponent(existingTask.id) : '/api/tasks/' + encodeURIComponent(existingTask.id))
        : (isStrm ? '/api/strm/tasks' : '/api/tasks');
    const res = await api(url, {
        method: existingTask ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
    });
    if (!res.success) { toast(res.error || '保存失败'); return; }
    const savedId = (res.task && res.task.id) || (existingTask && existingTask.id);
    if (savedId) {
        pref.icons[(isStrm ? 'strm:' : 'sync:') + savedId] = pickedIcon;
        savePref();
    }
    modal.close();
    toast(existingTask ? '更改已保存' : '任务已创建');
    await refreshAll();
}

async function pickCronPreset() {
    const res = await api('/api/cron/presets');
    const list = res.presets || [];
    showPanel(
        '选择 Cron 预设',
        list.map((p) => '<div class="toolRow" style="cursor:pointer" onclick="$(\'#tf-cron\').value=\'' + escJs(p.expression) + '\';panel.close()"><div><h3>' + esc(p.name) + '</h3><small>' + esc(p.description) + '</small></div><span class="mono">' + esc(p.expression) + '</span></div>').join('') +
            '<div class="foot"><button onclick="panel.close()">关闭</button></div>'
    );
}

// ==================== 统一目录浏览器弹窗 ====================
async function openDirPicker(mode, initialPath, onPick) {
    let cur = (initialPath || '/').trim() || '/';
    const canMkdir = mode === 'openlist' || mode === 'local';
    async function loadDir(p) {
        cur = (p || '/').trim() || '/';
        const endpoint = mode === 'openlist'
            ? '/api/openlist/browse?path=' + encodeURIComponent(cur)
            : (mode === 'webdav' ? '/api/webdav/directories?path=' + encodeURIComponent(cur) : '/api/directories?path=' + encodeURIComponent(cur));
        showPanel('选择目录', '<div class="empty-note">正在读取...</div>');
        const res = await api(endpoint);
        const dirs = mode === 'openlist'
            ? (res.items || []).filter((i) => i.is_dir).map((i) => ({ name: i.name, path: i.path }))
            : (res.directories || []);
        const actual = res.current_path || cur;
        const parent = res.parent_path;

        showPanel(
            '选择目录（' + (mode === 'openlist' ? 'OpenList' : mode === 'webdav' ? 'WebDAV' : '本地') + '）',
            '<div class="picker" style="margin-top:12px;">' +
                '<input id="dp-path-input" value="' + esc(actual) + '" placeholder="输入路径后回车">' +
                '<button type="button" id="dp-go">前往</button>' +
                (parent ? '<button type="button" id="dp-up">上一级</button>' : '') +
            '</div>' +
            '<div class="tree" style="margin-top:10px;">' +
                (res.error ? '<div class="empty">' + esc(res.error) + '</div>' : (dirs.length ? dirs.map((d, idx) => '<button type="button" data-idx="' + idx + '">' + ic('dir') + esc(d.name) + '</button>').join('') : '<div class="empty">没有子目录</div>')) +
            '</div>' +
            '<div class="foot" style="justify-content:space-between;">' +
                (canMkdir ? '<button type="button" id="dp-mkdir">' + ic('folderPlus', 16) + '新建文件夹</button>' : '<span></span>') +
                '<div class="tools"><button type="button" onclick="panel.close()">取消</button><button type="button" class="primary" id="dp-ok">选择此目录</button></div>' +
            '</div>'
        );
        const inp = $('#dp-path-input');
        if (inp) inp.onkeydown = (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); loadDir(inp.value); } };
        if ($('#dp-go')) $('#dp-go').onclick = () => loadDir(inp.value);
        if (parent && $('#dp-up')) $('#dp-up').onclick = () => loadDir(parent);
        if (canMkdir && $('#dp-mkdir')) {
            $('#dp-mkdir').onclick = async () => {
                const name = prompt('新建文件夹名称：');
                const clean = (name || '').trim();
                if (!clean) return;
                if (clean.includes('/') || clean.includes('\\') || clean === '..') { toast('文件夹名不能包含路径分隔符'); return; }
                const sep = actual.endsWith('/') || actual.endsWith('\\') ? '' : (mode === 'local' && actual.includes('\\') ? '\\' : '/');
                const full = actual + sep + clean;
                const mkUrl = mode === 'openlist' ? '/api/openlist/mkdir' : '/api/directories/mkdir';
                const r = await api(mkUrl, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ path: full }),
                });
                if (!r.success) { toast(r.error || '创建失败'); return; }
                toast('已创建文件夹：' + clean);
                await loadDir(r.path || full);
            };
        }
        panel.querySelectorAll('.tree button').forEach((b) => {
            const idx = Number(b.dataset.idx);
            b.onclick = () => loadDir(dirs[idx].path);
        });
        $('#dp-ok').onclick = () => { onPick(actual); panel.close(); };
    }
    await loadDir(cur);
}

// ==================== Ctrl+K 快速命令面板 ====================
function commands() {
    const rows = [
        ['plus', '新建任务', () => { go(0); openTaskEditor(null); }],
        ['cloud', 'OpenList 连接中心', () => go(1)],
        ['layers', '打开工具箱', () => go(2)],
        ['log', '运行日志与记录', () => go(3)],
        ['gear', '外观风格（4 套主题）', theme],
        ...viewNames.map((n, i) => [['lines', 'home', 'split'][i], '切换布局：' + n, () => { page = 0; chooseView(i); }]),
        ...allTasks.map((t) => ['dir', t.name, () => { page = 0; selectedTaskKey = t.key; pref.view = 2; savePref(); render(); }]),
    ];
    dialog('快速操作', '<input placeholder="搜索任务或操作" aria-label="搜索任务或操作" id="cmd"><div id="results"></div>');
    const input = $('#cmd');
    const box = $('#results');
    let results = [];
    let pos = 0;

    function refresh() {
        const kw = input.value.trim().toLowerCase();
        results = rows.filter((r) => r[1].toLowerCase().includes(kw));
        pos = 0;
        box.innerHTML = results.map(([k, n], i) => '<button class="' + (!i ? 'current' : '') + '">' + ic(k, 17) + esc(n) + '</button>').join('') || '<div class="empty">没有匹配结果</div>';
        Array.from(box.children).forEach((b, i) => {
            b.onclick = () => { if (results[i]) { modal.close(); results[i][2](); } };
        });
    }
    input.oninput = refresh;
    input.onkeydown = (e) => {
        if (!results.length) return;
        if (e.key === 'Enter') { e.preventDefault(); box.children[pos].click(); }
        if (['ArrowUp', 'ArrowDown'].includes(e.key)) {
            e.preventDefault();
            box.children[pos].classList.remove('current');
            pos = (pos + results.length + (e.key === 'ArrowUp' ? -1 : 1)) % results.length;
            box.children[pos].classList.add('current');
            box.children[pos].scrollIntoView({ block: 'nearest' });
        }
    };
    refresh();
    input.focus();
}

document.onkeydown = (e) => {
    if (panel.open) { if (e.key === 'Escape') panel.close(); return; }
    if (modal.open) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); commands(); return; }
    if (page !== 0) return;
    if (e.key === 'Escape') {
        if ($('.menu')) $('.menu').remove();
        else if (searching) toggleSearch();
    }
    if (e.key === '/' && !e.target.matches('input,select,textarea')) {
        e.preventDefault();
        if (!searching) toggleSearch();
        $('#find')?.focus();
    }
};

modal.onclose = () => {
    clearInterval(logModalTimer);
    logModalTimer = null;
    modal.innerHTML = '';
    modal.classList.remove('drawer', 'detail-card');
};
modal.onclick = (e) => { if (e.target === modal) modal.close(); };
panel.onclick = (e) => { if (e.target === panel) panel.close(); };

(async function boot() {
    render();
    await Promise.all([refreshAll(), refreshOpenListMeta()]);
    render();
    setInterval(() => refreshAll(true), 3500);
})();
