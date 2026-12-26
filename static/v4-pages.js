// CloudGather V4 · OpenList 连接中心、工具箱、运行日志与系统设置页

let olBrowsePath = '/';
let olBrowseItems = [];
let olAuthMode = 'token';
let olFilterText = '';
let olReqSeq = 0;

let logSubTab = 'runs'; // runs | logs | history
let logTaskFilter = 'general';
let logRunTaskFilter = '';
let logRunStateFilter = '';
let logHideEmptyRuns = true;
let logHistTaskFilter = '';
let logAutoRefresh = false;
let logTextSearch = '';
let logRunSearch = '';
let logHistSearch = '';
let logContentSeq = 0;
let cleanupReqSeq = 0;
let runsCache = [];
let fileLogsCache = [];
let fileHistoryCache = [];
let backupsCache = [];
let lastSysConfig = {};
let lastLogError = '';

// ==================== 页面 1：OpenList 专属连接中心 ====================
function olStatusBadgeMeta() {
    const cls = olState.connected ? 'ok' : (olState.error ? 'err' : '');
    const text = olState.connected
        ? ('已连接' + (typeof olState.latency_ms === 'number' ? ' · ' + olState.latency_ms + 'ms' : ''))
        : (olState.configured ? (olState.error ? '连接异常' : '待验证') : '未配置');
    return { cls, text };
}

function syncOlStatusUi() {
    const badge = $('#ol-status-badge');
    if (badge) {
        const m = olStatusBadgeMeta();
        badge.className = 'pill-tag' + (m.cls ? ' ' + m.cls : '');
        badge.textContent = m.text;
    }
    const refreshBtn = $('#ol-refresh-btn');
    if (refreshBtn) refreshBtn.disabled = !olState.configured;
    const upBtn = $('#ol-up-btn');
    if (upBtn) upBtn.disabled = !olBrowsePath || olBrowsePath === '/';
    const mkBtn = $('#ol-mkdir-btn');
    if (mkBtn) mkBtn.disabled = !olState.connected || !olBrowsePath || olBrowsePath === '/';
}

function renderOpenListPage() {
    const m = olStatusBadgeMeta();
    const urlVal = olState.url || '';
    const tokenPh = olState.has_token ? '已保存，留空保持不变' : '粘贴原始令牌，无需加 Bearer';
    const pwdPh = olState.has_password ? '已保存，留空保持不变' : '输入密码';
    const hintText = olState.user && olState.user.username
        ? '当前用户：' + esc(olState.user.username)
        : (olState.error ? esc(olState.error) : '填好地址与令牌后先测试或直接保存');
    const atRoot = !olBrowsePath || olBrowsePath === '/';

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head">' +
                '<div class="row-inline"><h1>OpenList</h1><span id="ol-status-badge" class="pill-tag' + (m.cls ? ' ' + m.cls : '') + '">' + esc(m.text) + '</span></div>' +
                '<div class="tools">' +
                    '<button type="button" id="ol-refresh-btn"' + (!olState.configured ? ' disabled' : '') + ' onclick="browseOpenList(olBrowsePath, true)">' + ic('sync', 15) + '刷新目录</button>' +
                    '<button type="button" onclick="openTaskEditor(null, false, 0, { target_type: \'OPENLIST\', target_path: \'' + escJs(atRoot ? '' : olBrowsePath) + '\' })">' + ic('cloud', 15) + '新建直传备份</button>' +
                    '<button type="button" class="primary" onclick="openTaskEditor(null, false, 1, { source_dir: olBrowsePath || \'/\' })">' + ic('plus', 16) + '新建 STRM</button>' +
                '</div>' +
            '</div>' +
            '<div class="ol-grid">' +
                '<div class="panel-box">' +
                    '<div class="flex" style="margin-bottom:10px;">' +
                        '<h3>连接设置</h3>' +
                        '<div class="choose" style="width:168px;">' +
                            '<button type="button" id="ol-auth-token" class="' + (olAuthMode === 'token' ? 'on' : '') + '" onclick="switchOlAuth(\'token\')">令牌</button>' +
                            '<button type="button" id="ol-auth-pwd" class="' + (olAuthMode === 'password' ? 'on' : '') + '" onclick="switchOlAuth(\'password\')">账号密码</button>' +
                        '</div>' +
                    '</div>' +
                    '<label>服务器地址 *<input id="ol-url" value="' + esc(urlVal) + '" placeholder="http://192.168.1.100:5244"></label>' +
                    '<div id="ol-token-box" class="ol-auth-box" style="' + (olAuthMode === 'token' ? '' : 'display:none') + '">' +
                        '<label>访问令牌（设置 → 其他）<div class="picker"><input id="ol-token" type="password" placeholder="' + esc(tokenPh) + '"><button type="button" class="icon-addon" onclick="toggleOlSecret()" title="显示/隐藏" aria-label="显示或隐藏令牌">' + ic('eye', 16) + '</button></div></label>' +
                        '<div class="auth-tip">' + ic('shield', 15) + '<span>推荐使用 OpenList 后台「设置 → 其他」中的永久令牌，保存后留空即保持不变。</span></div>' +
                    '</div>' +
                    '<div id="ol-pwd-box" class="ol-auth-box" style="' + (olAuthMode === 'password' ? '' : 'display:none') + '">' +
                        '<label>用户名<input id="ol-user" value="' + esc(olState.username || '') + '" placeholder="admin"></label>' +
                        '<label>密码<input id="ol-pwd" type="password" placeholder="' + esc(pwdPh) + '"></label>' +
                    '</div>' +
                    '<details><summary>高级选项（STRM 公共地址）</summary>' +
                        '<label>公共访问地址<input id="ol-pub" value="' + esc(olState.public_url || '') + '" placeholder="https://pan.example.com"></label>' +
                    '</details>' +
                    '<div id="ol-test-hint" class="muted" style="margin-top:14px;">' + hintText + '</div>' +
                    '<div class="foot" style="margin-top:18px;">' +
                        '<button type="button" id="ol-test-btn" onclick="testOpenListForm()">测试连接</button>' +
                        '<button type="button" id="ol-save-btn" class="primary" onclick="saveOpenListForm()">保存并连接</button>' +
                    '</div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<div class="flex" style="gap:10px; flex-wrap:wrap; margin-bottom:14px;">' +
                        '<div id="ol-crumb-bar" class="crumb" style="margin:0; border:0; padding:0; flex:1; min-width:140px;"></div>' +
                        '<div class="tools" style="flex-wrap:wrap;">' +
                            '<button type="button" id="ol-up-btn"' + (atRoot ? ' disabled' : '') + ' onclick="olGoParent()" title="返回上一级">上一级</button>' +
                            '<button type="button" id="ol-mkdir-btn"' + (!olState.connected || atRoot ? ' disabled' : '') + ' onclick="olMkdirPrompt()" title="新建文件夹">' + ic('folderPlus', 15) + '新建</button>' +
                            '<input id="ol-filter-input" value="' + esc(olFilterText) + '" placeholder="筛选目录" style="width:148px;" oninput="olFilterText=this.value; renderOpenListEntries()">' +
                            '<button type="button" class="icon" onclick="copyText(olBrowsePath)" title="复制当前路径" aria-label="复制当前路径">' + ic('copy', 16) + '</button>' +
                        '</div>' +
                    '</div>' +
                    '<div id="ol-entries-meta" class="muted" style="font-size:12.5px;margin-bottom:10px;"></div>' +
                    '<div id="ol-entries-box"></div>' +
                '</div>' +
            '</div>' +
        '</section>';

    renderOpenListCrumb();
    renderOpenListEntries();
}

function switchOlAuth(mode) {
    olAuthMode = mode === 'password' ? 'password' : 'token';
    const isPwd = olAuthMode === 'password';
    $('#ol-auth-token')?.classList.toggle('on', !isPwd);
    $('#ol-auth-pwd')?.classList.toggle('on', isPwd);
    const tb = $('#ol-token-box');
    const pb = $('#ol-pwd-box');
    if (tb) tb.style.display = isPwd ? 'none' : '';
    if (pb) pb.style.display = isPwd ? '' : 'none';
}

function toggleOlSecret() {
    const el = $('#ol-token');
    if (el) el.type = el.type === 'password' ? 'text' : 'password';
}

function readOpenListForm() {
    return {
        url: ($('#ol-url')?.value || '').trim(),
        token: ($('#ol-token')?.value || '').trim(),
        username: ($('#ol-user')?.value || '').trim(),
        password: ($('#ol-pwd')?.value || '').trim(),
        public_url: ($('#ol-pub')?.value || '').trim(),
    };
}

async function testOpenListForm() {
    const form = readOpenListForm();
    if (!form.url) { toast('请填写 OpenList 地址'); return; }
    const btnEl = $('#ol-test-btn');
    const hint = $('#ol-test-hint');
    if (btnEl) btnEl.disabled = true;
    if (hint) hint.textContent = '正在测试连接...';
    try {
        const res = await api('/api/settings/openlist/test', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(form),
        });
        if (res.success) {
            olState.user = res.user || null;
            const who = res.user && res.user.username ? ' · ' + res.user.username : '';
            const ms = typeof res.latency_ms === 'number' ? ' · ' + res.latency_ms + 'ms' : '';
            if (hint) hint.textContent = '连接成功' + who + ms;
            toast('OpenList 连接成功' + who);
        } else {
            if (hint) hint.textContent = '失败：' + (res.error || '未知错误');
            toast(res.error || '连接失败');
        }
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function saveOpenListForm() {
    const form = readOpenListForm();
    if (!form.url) { toast('请填写 OpenList 地址'); return; }
    const btnEl = $('#ol-save-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const res = await api('/api/settings/openlist', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(form),
        });
        if (!res.success) { toast(res.error || '保存失败'); return; }
        olState.user = null;
        toast('OpenList 配置已保存');
        await refreshOpenListMeta({ browse: false });
        await browseOpenList('/', true);
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function browseOpenList(path = '/', refresh = false) {
    const seq = ++olReqSeq;
    olBrowsePath = path || '/';
    olFilterText = '';
    const fi = $('#ol-filter-input');
    if (fi) fi.value = '';
    const box = $('#ol-entries-box');
    if (box) box.innerHTML = emptyNote('正在读取目录...');
    renderOpenListCrumb();
    syncOlStatusUi();

    const res = await api('/api/openlist/browse?path=' + encodeURIComponent(olBrowsePath) + (refresh ? '&refresh=true' : ''));
    if (seq !== olReqSeq) return;
    if (res.configured === false) {
        olBrowseItems = [];
        olState.configured = false;
        olState.connected = false;
        olState.error = '';
    } else if (res.connected) {
        olBrowseItems = res.items || [];
        olState.configured = true;
        olState.connected = true;
        olState.latency_ms = res.latency_ms;
        olState.error = '';
    } else {
        olBrowseItems = [];
        olState.configured = true;
        olState.connected = false;
        olState.error = res.error || '读取失败';
    }
    if (page === 1) {
        syncOlStatusUi();
        renderOpenListCrumb();
        renderOpenListEntries();
    }
}

function renderOpenListCrumb() {
    const bar = $('#ol-crumb-bar');
    if (!bar) return;
    const parts = (olBrowsePath || '/').split('/').filter(Boolean);
    const segs = ['<button type="button" onclick="browseOpenList(\'/\')">根目录</button>'];
    let acc = '';
    parts.forEach((p) => {
        acc += '/' + p;
        segs.push('/<button type="button" onclick="browseOpenList(\'' + escJs(acc) + '\')">' + esc(p) + '</button>');
    });
    bar.innerHTML = segs.join('');
}

function olGoParent() {
    const parts = (olBrowsePath || '/').split('/').filter(Boolean);
    parts.pop();
    browseOpenList(parts.length ? '/' + parts.join('/') : '/');
}

function olMkdirPrompt() {
    return mkDirWithPrompt(olBrowsePath, 'openlist', () => browseOpenList(olBrowsePath, true));
}

function clearOlFilter() {
    olFilterText = '';
    const fi = $('#ol-filter-input');
    if (fi) fi.value = '';
    renderOpenListEntries();
}

function renderOpenListEntries() {
    const box = $('#ol-entries-box');
    const meta = $('#ol-entries-meta');
    if (!box) return;
    if (!olState.configured) {
        if (meta) meta.textContent = '';
        box.innerHTML = emptyNote('尚未配置 OpenList，请在左侧填入服务器地址与令牌后保存。');
        return;
    }
    if (!olState.connected) {
        if (meta) meta.textContent = '';
        box.innerHTML = emptyNote('无法读取目录：' + (olState.error || '请检查地址或令牌'), '<button type="button" onclick="browseOpenList(olBrowsePath, true)">重试</button>');
        return;
    }
    const kw = (olFilterText || '').trim().toLowerCase();
    const list = olBrowseItems.filter((it) => !kw || (it.name || '').toLowerCase().includes(kw));
    const dirCount = list.filter((i) => i.is_dir).length;
    const fileCount = list.length - dirCount;
    if (meta) {
        meta.textContent = '共 ' + dirCount + ' 个目录 · ' + fileCount + ' 个文件' + (kw ? '（已筛选）' : '');
    }
    if (!list.length) {
        box.innerHTML = kw
            ? emptyNote('没有匹配「' + olFilterText + '」的目录或文件', '<button type="button" onclick="clearOlFilter()">清空筛选</button>')
            : emptyNote('当前目录为空');
        return;
    }
    if (olBrowsePath === '/' && list.every((i) => i.is_dir)) {
        box.innerHTML =
            '<div class="mount-grid">' +
            list
                .map((it, idx) => {
                    const safe = escJs(it.path);
                    return (
                        '<div class="mount-card">' +
                            '<div class="mc-top" role="button" tabindex="0" onclick="browseOpenList(\'' + safe + '\')" onkeydown="if(event.key===\'Enter\'||event.key===\' \'){event.preventDefault();browseOpenList(\'' + safe + '\')}">' +
                                '<span class="folder tone' + (idx % 4) + '" style="width:40px;height:40px">' + ic('cloud', 20) + '</span>' +
                                '<div class="info"><strong title="' + esc(it.name) + '">' + esc(it.name) + '</strong><small title="' + esc(it.path) + '">' + esc(it.path) + '</small></div>' +
                            '</div>' +
                            '<div class="mc-foot">' +
                                '<button type="button" onclick="openTaskEditor(null, false, 0, { target_type: \'OPENLIST\', target_path: \'' + safe + '\' })">设为备份目标</button>' +
                            '</div>' +
                        '</div>'
                    );
                })
                .join('') +
            '</div>';
        return;
    }
    box.innerHTML = list
        .map((it) => {
            const safe = escJs(it.path);
            return (
                '<div class="toolRow">' +
                    '<span class="folder tone' + (it.is_dir ? 0 : 2) + '" style="width:38px;height:38px">' + ic(it.is_dir ? 'dir' : 'film', 18) + '</span>' +
                    '<div>' +
                        (it.is_dir ? '<h3 style="cursor:pointer" onclick="browseOpenList(\'' + safe + '\')">' + esc(it.name) + '</h3>' : '<h3>' + esc(it.name) + '</h3>') +
                        '<small>' + (it.is_dir ? '目录' : fmtBytes(it.size)) + (it.modified ? ' · ' + fmtTime(it.modified) : '') + '</small>' +
                    '</div>' +
                    (it.is_dir ? '<button type="button" onclick="openTaskEditor(null, false, 0, { target_type: \'OPENLIST\', target_path: \'' + safe + '\' })">设为备份目标</button>' : '') +
                    '<button type="button" onclick="copyText(\'' + safe + '\')">复制路径</button>' +
                '</div>'
            );
        })
        .join('');
}

// ==================== 页面 2：工具箱（清理复核、Bot、备份、健康） ====================
async function renderToolboxPage() {
    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>工具箱</h1><small>安全清理、Bot 授权、在线备份与存储健康</small></div>' +
            '<div class="hub">' +
                '<button type="button" onclick="openCleanupDialog()"><span class="folder tone2">' + ic('shield', 23) + '</span><b>清理队列复核</b><small id="hub-del">正在统计...</small></button>' +
                '<button type="button" onclick="openBotDialog()"><span class="folder tone1">' + ic('robot', 23) + '</span><b>智能 Bot 接入</b><small id="hub-bot">正在统计...</small></button>' +
            '</div>' +
            '<div class="sec-head" style="margin-bottom:10px;"><h2>配置与数据库备份</h2>' +
                '<div class="tools" style="flex-wrap:wrap;">' +
                    '<input id="bk-note" placeholder="备份备注（可选）" style="width:196px;">' +
                    '<button type="button" id="bk-create-btn" class="primary" onclick="createBackupNow()">立即备份</button>' +
                '</div>' +
            '</div>' +
            '<div id="bk-list"></div>' +
            '<h2 style="margin-top:34px; margin-bottom:12px;">存储健康与主机资源</h2>' +
            '<div id="health-box"></div>' +
        '</section>';

    await Promise.all([loadBackupsList(), loadHealthBox(), loadToolboxBadges()]);
}

async function loadToolboxBadges() {
    const [delRes, botRes] = await Promise.all([api('/api/deletions/preview'), api('/api/settings/bot')]);
    const delEl = $('#hub-del');
    if (delEl && delRes && delRes.summary) {
        const s = delRes.summary;
        delEl.textContent = '待复核 ' + (s.total || 0) + ' · 可清理 ' + (s.allow || 0);
    }
    const botEl = $('#hub-bot');
    if (botEl && botRes && botRes.success) {
        const count = (botRes.principals || []).length;
        botEl.textContent = (botRes.enabled ? '已开启' : '已关闭') + ' · ' + count + ' 个凭据';
    }
}

async function exportDiagnostics() {
    const payload = {
        exported_at: new Date().toISOString(),
        version: statusData.version || '-',
        is_docker: !!statusData.is_docker,
        running: !!statusData.running,
        system: statusData.system || {},
        execution_pool: statusData.execution_pool || {},
        storage_health: statusData.storage_health || [],
        openlist: { configured: olState.configured, connected: olState.connected, url: olState.url, latency_ms: olState.latency_ms, error: olState.error },
        tasks: allTasks.map((t) => ({
            id: t.id, name: t.name, kind: t.kind, target_type: t.targetType,
            enabled: t.enabled, state: t.stateLabel || states[t.stateCode], schedule: t.schedRaw,
            src: t.src, dst: t.dst, last_run_time: t.lastRunTime, stats: t.stats, last_error: t.lastError,
        })),
        recent_runs: allRunsCache.slice(0, 20),
    };
    const blob = new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'cloudgather-diagnostics-' + new Date().toISOString().slice(0, 10) + '.json';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    toast('已导出脱敏诊断文件');
}

async function loadBackupsList() {
    const box = $('#bk-list');
    if (!box) return;
    const res = await api('/api/backups');
    if (!res.success) {
        box.innerHTML = emptyNote('读取备份列表失败：' + (res.error || '未知错误'), '<button type="button" onclick="loadBackupsList()">重试</button>');
        return;
    }
    backupsCache = res.items || [];
    if (!backupsCache.length) {
        box.innerHTML = emptyNote('暂无备份快照');
        return;
    }
    box.innerHTML = backupsCache
        .map((b) => {
            const safe = escJs(b.backup_id);
            return (
                '<div class="toolRow">' +
                    '<span class="folder tone0" style="width:40px;height:40px">' + ic('database', 19) + '</span>' +
                    '<div><h3>' + esc(b.backup_id) + '</h3><small>' + fmtTime(b.created_at) + ' · v' + esc(b.app_version || '-') + ' · Schema v' + esc(b.schema_version) + ' · ' + fmtBytes(b.total_size || 0) + (b.note ? ' · ' + esc(b.note) : '') + '</small></div>' +
                    '<button type="button" onclick="verifyBackupId(\'' + safe + '\')">校验</button>' +
                    '<button type="button" onclick="restoreBackupId(\'' + safe + '\')">恢复</button>' +
                '</div>'
            );
        })
        .join('');
}

async function createBackupNow() {
    const btnEl = $('#bk-create-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const note = ($('#bk-note')?.value || '').trim();
        const res = await api('/api/backups', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ note }),
        });
        if (!res.success) { toast(res.error || '备份失败'); return; }
        if ($('#bk-note')) $('#bk-note').value = '';
        toast('已创建在线备份：' + (res.backup?.backup_id || ''));
        loadBackupsList();
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function verifyBackupId(id) {
    const res = await api('/api/backups/' + encodeURIComponent(id) + '/verify', { method: 'POST' });
    if (!res.success) { toast(res.error || '校验失败'); return; }
    const r = res.result || {};
    toast(r.valid ? '校验通过（' + (r.checked_files || 0) + ' 个文件）' : '校验失败：' + (r.errors || []).join('；'));
}

function restoreBackupId(id) {
    dialog(
        '恢复备份？',
        '<p class="mono">' + esc(id) + '</p><small>恢复前会自动创建 pre-restore 安全快照，存在排队或运行中任务时将拒绝恢复。</small>',
        '<button type="button" onclick="modal.close()">取消</button><button type="button" id="bk-restore-btn" class="danger" onclick="confirmRestore(\'' + escJs(id) + '\')">确认恢复</button>'
    );
}

async function confirmRestore(id) {
    const btnEl = $('#bk-restore-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const res = await api('/api/backups/' + encodeURIComponent(id) + '/restore', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ confirm: true }),
        });
        if (!res.success) { toast(res.error || '恢复失败'); return; }
        modal.close();
        toast('恢复成功，已重载配置');
        await refreshAll();
        if (page === 2) loadBackupsList();
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function loadHealthBox() {
    const box = $('#health-box');
    if (!box) return;
    const sys = statusData.system || {};
    const pool = statusData.execution_pool || {};
    const health = statusData.storage_health || [];
    const meterCls = (pct) => pct >= 85 ? 'err' : (pct >= 70 ? 'warn' : '');
    const cpuPct = Math.round(sys.cpu_percent || 0);
    const memPct = Math.round(sys.memory_percent || 0);
    const diskPct = Math.round(sys.disk_percent || 0);
    const activeW = Number(pool.active_count || 0);
    const maxW = Math.max(1, Number(pool.max_workers || 2));
    const poolPct = Math.min(100, Math.round((activeW / maxW) * 100));
    const memLabel = sys.memory_total > 0 ? ('内存 · ' + fmtBytes(sys.memory_used) + ' / ' + fmtBytes(sys.memory_total)) : '内存 · -';
    const diskLabel = sys.disk_free > 0 ? ('磁盘 · 可用 ' + fmtBytes(sys.disk_free)) : '磁盘 · 可用 -';

    const kvs =
        '<div class="kv-grid">' +
        kvItem('CPU 占用', cpuPct + '%', '<div class="meter"><i class="' + meterCls(cpuPct) + '" style="width:' + cpuPct + '%"></i></div>') +
        kvItem(memLabel, memPct + '%', '<div class="meter"><i class="' + meterCls(memPct) + '" style="width:' + memPct + '%"></i></div>') +
        kvItem(diskLabel, diskPct + '%', '<div class="meter"><i class="' + meterCls(diskPct) + '" style="width:' + diskPct + '%"></i></div>') +
        kvItem('执行池槽位', activeW + ' / ' + maxW, '<div class="meter"><i style="width:' + poolPct + '%"></i></div>') +
        '</div>';
    const listHtml = health.length
        ? health
              .map((h) =>
                  '<div class="toolRow"><div><h3>' + esc(h.storage_id || h.path || '-') + '</h3><small>' +
                  esc(h.message || '正常') + (h.failures ? ' · 连续失败 ' + h.failures + ' 次' : '') +
                  '</small></div>' + pillTag(h.state === 'HEALTHY' ? 'ok' : 'err', h.state || 'HEALTHY') + '</div>'
              )
              .join('')
        : emptyNote('暂无挂载探测记录');
    box.innerHTML = kvs + listHtml;
}

let cleanupTaskFilter = '';

async function openCleanupDialog() {
    const seq = ++cleanupReqSeq;
    const syncTasks = allTasks.filter((t) => t.kind === 'sync');
    if (cleanupTaskFilter && !syncTasks.some((t) => t.id === cleanupTaskFilter)) {
        cleanupTaskFilter = '';
    }
    const taskFilterSnap = cleanupTaskFilter;
    const alreadyOpen = modal.open && modal.classList.contains('cleanup-dlg') && modal.querySelector('#cleanup-rows-box');
    if (alreadyOpen) {
        $('#cleanup-rows-box')?.classList.add('is-loading');
    } else {
        dialog(
            '清理队列预览与复核',
            '<div id="cleanup-rows-box">' + emptyNote('正在加载...') + '</div>',
            '<button type="button" onclick="modal.close()">关闭</button><button type="button" id="cleanup-run-btn" class="primary" disabled>执行已通过复核清理</button>',
            'cleanup-dlg'
        );
    }
    const url = '/api/deletions/preview' + (taskFilterSnap ? '?task_id=' + encodeURIComponent(taskFilterSnap) : '');
    const res = await api(url);
    if (seq !== cleanupReqSeq || !modal.open) return;
    if (!res.success) {
        dialog(
            '清理队列预览与复核',
            '<div id="cleanup-rows-box">' + emptyNote(res.error || '加载失败', '<button type="button" onclick="openCleanupDialog()">重试</button>') + '</div>',
            '<button type="button" onclick="modal.close()">关闭</button>',
            'cleanup-dlg'
        );
        return;
    }
    const enabled = Boolean(res.enable_verified_delete);
    const sum = res.summary || {};
    const items = res.items || [];
    const decisionMap = {
        ALLOW: ['ok', '可清理'],
        DEFER: ['run', '未到期'],
        KEEP: ['warn', '保留'],
        INVALIDATE: ['', '已失效'],
    };
    const taskOpts = taskSelectOptions(syncTasks, taskFilterSnap, true, '全部任务');
    const rows = items.length
        ? '<div class="table-wrap"><table class="data-table"><thead><tr><th>源文件</th><th>结论</th><th>原因</th><th></th></tr></thead><tbody>' +
          items
              .map((it) => {
                  const [dc, dl] = decisionMap[it.decision] || ['', it.decision];
                  return '<tr><td class="mono col-path" style="font-size:12px">' +
                      esc(it.source_path) +
                      (it.task_name ? '<br><small>' + esc(it.task_name) + '</small>' : '') +
                      '</td><td>' + pillTag(dc, dl) + '</td><td><small>' +
                      esc(it.reason || '-') +
                      '</small></td><td>' +
                      (it.record_id ? '<button type="button" onclick="dismissDel(' + Number(it.record_id) + ')">忽略</button>' : '') +
                      '</td></tr>';
              })
              .join('') +
          '</tbody></table></div>'
        : emptyNote('当前没有待复核清理记录');

    dialog(
        '清理队列预览与复核',
        '<div class="hint" style="justify-content:space-between;margin-top:0;">' +
            '<span class="row-inline">' + ic('shield', 17) + (enabled ? '可复核自动清源总开关已开启' : '可复核自动清源总开关已关闭（仅预览）') + '</span>' +
            switchBtnHtml('cleanup-master-switch', enabled, 'toggleCleanupMaster(' + !enabled + ')', '可复核自动清源总开关') +
        '</div>' +
        '<div class="flex" style="gap:10px;flex-wrap:wrap;margin-top:12px;">' +
            '<small>筛选任务</small>' +
            '<div class="select" style="width:196px;"><select onchange="cleanupTaskFilter=this.value;openCleanupDialog()">' + taskOpts + '</select>' + ic('down', 15) + '</div>' +
        '</div>' +
        '<div class="kv-grid">' +
            kvItem('可清理', sum.allow || 0) +
            kvItem('未到期', sum.defer || 0) +
            kvItem('保留', sum.keep || 0) +
            kvItem('遗留冻结', sum.legacy_frozen || 0) +
        '</div>' +
        '<div id="cleanup-rows-box">' + rows + '</div>',
        '<button type="button" onclick="modal.close()">关闭</button><button type="button" id="cleanup-run-btn" class="primary"' + (!enabled ? ' disabled title="请先开启顶部自动清源总开关"' : '') + ' onclick="runVerifiedDel(' + enabled + ',\'' + escJs(taskFilterSnap) + '\')">执行已通过复核清理</button>',
        'cleanup-dlg'
    );
}

async function toggleCleanupMaster(nextVal) {
    const sw = $('#cleanup-master-switch');
    if (sw) sw.disabled = true;
    const ok = await saveSys({ enable_verified_delete: nextVal }, { skipRender: true });
    if (sw) sw.disabled = false;
    if (!ok || !modal.open) return;
    openCleanupDialog();
}

async function dismissDel(id) {
    const res = await api('/api/deletions/' + id + '/dismiss', { method: 'POST' });
    if (res.success) {
        toast('已忽略该记录');
        if (modal.open) openCleanupDialog();
    } else {
        toast(res.error || '操作失败');
    }
}

async function runVerifiedDel(enabled, taskIdSnap = '') {
    if (!enabled) { toast('请先开启可复核自动清源总开关'); return; }
    const btnEl = $('#cleanup-run-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const body = taskIdSnap ? { task_id: taskIdSnap } : {};
        const res = await api('/api/deletions/execute', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body),
        });
        if (!res.success) { toast(res.error || '执行失败'); return; }
        const s = res.stats || {};
        toast('已复核 ' + (s.checked || 0) + ' 条，删除 ' + (s.deleted || 0) + ' 个');
        if (modal.open) openCleanupDialog();
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

let botStateFlags = { enabled: false, write_enabled: false };

async function openBotDialog(newToken = null) {
    const res = await api('/api/settings/bot');
    if (!res.success) { toast(res.error || '读取失败'); return; }
    botStateFlags = { enabled: !!res.enabled, write_enabled: !!res.write_enabled };
    const principals = res.principals || [];
    const tokenBanner = newToken
        ? '<div class="hint" style="justify-content:space-between;flex-wrap:wrap;"><span>新凭据（仅显示一次）：<b class="mono" style="word-break:break-all">' + esc(newToken) + '</b></span><button type="button" onclick="copyText(\'' + escJs(newToken) + '\')">复制</button></div>'
        : '';

    const pRows = principals.length
        ? principals
              .map((p) => {
                  const safe = escJs(p.id);
                  return (
                      '<div class="toolRow"><div><h3>' + esc(p.name) + ' <small class="mono">' + esc(p.token_prefix || '') + '</small></h3>' +
                      '<small>' + esc((p.scopes || []).join(', ')) + ' · 任务 ' + esc((p.allowed_task_ids || ['*']).join(',')) + '</small></div>' +
                      (p.revoked ? pillTag('err', '已撤销') : '<button type="button" onclick="botAct(\'' + safe + '\',\'rotate\')">轮换</button><button type="button" onclick="botAct(\'' + safe + '\',\'revoke\')">撤销</button>') +
                      '<button type="button" class="danger" onclick="confirmBotDel(\'' + safe + '\',\'' + escJs(p.name || p.id) + '\')">删除</button></div>'
                  );
              })
              .join('')
        : emptyNote('尚未创建 Bot 凭据');

    dialog(
        '智能 Bot 接入',
        '<div class="log flex"><span>启用 Bot 接口</span>' + switchBtnHtml('bot-sw-enabled', botStateFlags.enabled, 'toggleBotFlag(\'enabled\')', '启用 Bot 接口') + '</div>' +
            '<div class="log flex"><span>允许启动非破坏性任务</span>' + switchBtnHtml('bot-sw-write', botStateFlags.write_enabled, 'toggleBotFlag(\'write_enabled\')', '允许启动非破坏性任务') + '</div>' +
            tokenBanner +
            '<div class="form-row-2" style="margin-top:14px;">' +
                '<label style="margin:0">凭据名称<input id="bot-name" placeholder="例如：影音助手"></label>' +
                '<label style="margin:0">授权任务 ID<input id="bot-tasks" value="*" placeholder="* 或逗号分隔"></label>' +
            '</div>' +
            '<label class="chk-row"><span>授予运行权限 (runs:start)</span><input type="checkbox" id="bot-write"></label>' +
            '<div class="foot" style="margin-top:14px;"><button type="button" onclick="openBotAudit()">审计日志</button><button type="button" id="bot-create-btn" class="primary" onclick="createBotKey()">创建凭据</button></div>' +
            '<div style="margin-top:14px;">' + pRows + '</div>'
    );
}

async function toggleBotFlag(field) {
    const next = Object.assign({}, botStateFlags, { [field]: !botStateFlags[field] });
    const sw = $(field === 'enabled' ? '#bot-sw-enabled' : '#bot-sw-write');
    if (sw) sw.disabled = true;
    const res = await api('/api/settings/bot', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(next),
    });
    if (sw) sw.disabled = false;
    if (!res.success) { toast(res.error || '更新失败'); return; }
    botStateFlags = next;
    if (sw) sw.setAttribute('aria-checked', String(!!next[field]));
    toast('Bot 配置已更新');
}

async function createBotKey() {
    const btnEl = $('#bot-create-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const name = ($('#bot-name')?.value || '').trim();
        const allowed_task_ids = ($('#bot-tasks')?.value || '*').trim();
        const allow_write = !!$('#bot-write')?.checked;
        const res = await api('/api/settings/bot/principals', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name, allowed_task_ids, allow_write }),
        });
        if (!res.success) { toast(res.error || '创建失败'); return; }
        openBotDialog(res.token);
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function botAct(id, act) {
    const res = await api('/api/settings/bot/principals/' + encodeURIComponent(id) + '/' + act, { method: 'POST' });
    if (!res.success) { toast(res.error || '操作失败'); return; }
    openBotDialog(act === 'rotate' ? res.token : null);
}

function confirmBotDel(id, name) {
    showPanel(
        '删除 Bot 凭据？',
        '<p>' + esc(name) + '</p><small>删除后使用该凭据的外部助手将立即失去访问权限。</small>',
        '<button type="button" onclick="panel.close()">取消</button><button type="button" class="danger" onclick="botDel(\'' + escJs(id) + '\')">确认删除</button>'
    );
}

async function botDel(id) {
    const res = await api('/api/settings/bot/principals/' + encodeURIComponent(id), { method: 'DELETE' });
    panel.close();
    if (res.success) {
        toast('凭据已删除');
        if (modal.open) openBotDialog();
    } else {
        toast(res.error || '删除失败');
    }
}

async function openBotAudit() {
    const res = await api('/api/settings/bot/audit?limit=100');
    const items = res.items || [];
    const body = items.length
        ? items
              .map((a) =>
                  '<div class="toolRow"><div><h3>' + esc(a.action) + ' · ' + esc(a.result_code || a.status_code) + '</h3>' +
                  '<small>' + fmtTime(a.created_at) + ' · ' + esc(a.principal_name || a.principal_id || '-') + (a.detail ? ' · ' + esc(a.detail) : '') + '</small></div>' +
                  pillTag('', String(a.status_code)) + '</div>'
              )
              .join('')
        : emptyNote('暂无审计记录');
    showPanel('Bot 审计日志', body, '<button type="button" onclick="panel.close()">关闭</button>');
}

// ==================== 页面 3：运行日志与运行记录（局部切换零抖动） ====================
function buildLogToolbarHtml() {
    const logOptions = taskSelectOptions(allTasks, logTaskFilter, true, '全局日志', 'general');
    const taskFilterOptions = taskSelectOptions(allTasks, logSubTab === 'runs' ? logRunTaskFilter : logHistTaskFilter, true, '全部任务');

    if (logSubTab === 'runs') {
        return (
            '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:14px;">' +
                '<div class="tools" style="flex-wrap:wrap;">' +
                    '<div class="select" style="width:160px;"><select onchange="logRunTaskFilter=this.value; renderLogBody()">' + taskFilterOptions + '</select>' + ic('down', 15) + '</div>' +
                    '<div class="select" style="width:155px;"><select onchange="logRunStateFilter=this.value; renderLogBody()">' +
                        '<option value=""' + (!logRunStateFilter ? ' selected' : '') + '>全部状态</option>' +
                        '<option value="ISSUE"' + (logRunStateFilter === 'ISSUE' ? ' selected' : '') + '>异常与待核对</option>' +
                        '<option value="SUCCEEDED"' + (logRunStateFilter === 'SUCCEEDED' ? ' selected' : '') + '>已完成</option>' +
                        '<option value="ACTIVE"' + (logRunStateFilter === 'ACTIVE' ? ' selected' : '') + '>运行/排队中</option>' +
                    '</select>' + ic('down', 15) + '</div>' +
                    '<button type="button" id="hide-empty-btn" class="pill-toggle ' + (logHideEmptyRuns ? 'on' : '') + '" onclick="toggleHideEmptyRuns()">' + (logHideEmptyRuns ? '隐藏空跑：开' : '隐藏空跑：关') + '</button>' +
                '</div>' +
                '<div class="tools">' +
                    '<input placeholder="搜索任务或错误..." value="' + esc(logRunSearch) + '" style="width:196px;" oninput="logRunSearch=this.value; renderLogBody()">' +
                    '<button type="button" onclick="loadLogsContent()">刷新</button>' +
                '</div>' +
            '</div>'
        );
    }
    if (logSubTab === 'logs') {
        return (
            '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:14px;">' +
                '<div class="tools" style="flex-wrap:wrap;">' +
                    '<div class="select" style="width:185px;"><select onchange="onLogTaskChange(this.value)">' + logOptions + '</select>' + ic('down', 15) + '</div>' +
                    '<input id="log-text-filter" placeholder="过滤关键字..." value="' + esc(logTextSearch) + '" style="width:176px;" oninput="logTextSearch=this.value; renderLogBody()">' +
                    '<button type="button" id="log-auto-btn" class="pill-toggle ' + (logAutoRefresh ? 'on' : '') + '" onclick="toggleLogAutoRefresh()">' + (logAutoRefresh ? '自动刷新：开' : '自动刷新：关') + '</button>' +
                '</div>' +
                '<div class="tools"><button type="button" onclick="loadLogsContent()">刷新</button><button type="button" onclick="confirmClearTaskLogs()">清空</button></div>' +
            '</div>'
        );
    }
    return (
        '<div class="flex" style="gap:8px;flex-wrap:wrap;margin-bottom:14px;">' +
            '<div class="select" style="width:180px;"><select onchange="logHistTaskFilter=this.value; loadLogsContent()">' + taskFilterOptions + '</select>' + ic('down', 15) + '</div>' +
            '<div class="tools"><input placeholder="搜索路径或状态..." value="' + esc(logHistSearch) + '" style="width:210px;" oninput="logHistSearch=this.value; renderLogBody()"><button type="button" onclick="loadLogsContent()">刷新</button></div>' +
        '</div>'
    );
}

function syncLogTimer(seqSnap) {
    clearInterval(logPageTimer);
    logPageTimer = null;
    if (seqSnap === logPageSeq && logSubTab === 'logs' && logAutoRefresh && page === 3) {
        logPageTimer = setInterval(() => {
            if (page !== 3 || logSubTab !== 'logs') { clearInterval(logPageTimer); logPageTimer = null; return; }
            loadLogsContent(true);
        }, 2500);
    }
}

async function switchLogSubTab(tab) {
    if (logSubTab === tab && $('#log-toolbar')) return;
    logSubTab = tab;
    const seq = ++logPageSeq;
    clearInterval(logPageTimer);
    logPageTimer = null;
    document.querySelectorAll('#log-sub-tabs button').forEach((b) => {
        b.classList.toggle('on', b.dataset.tab === logSubTab);
    });
    const tb = $('#log-toolbar');
    if (tb) tb.innerHTML = buildLogToolbarHtml();
    $('#log-page-body')?.classList.add('is-loading');
    await loadLogsContent();
    syncLogTimer(seq);
}

async function renderLogsPage() {
    const seq = ++logPageSeq;
    clearInterval(logPageTimer);
    logPageTimer = null;

    if (logTaskFilter !== 'general' && !allTasks.some((t) => t.id === logTaskFilter)) logTaskFilter = 'general';
    if (logRunTaskFilter && !allTasks.some((t) => t.id === logRunTaskFilter)) logRunTaskFilter = '';
    if (logHistTaskFilter && !allTasks.some((t) => t.id === logHistTaskFilter)) logHistTaskFilter = '';

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>运行日志</h1>' +
                '<div class="sub-tabs" id="log-sub-tabs" role="tablist" aria-label="日志视图">' +
                    '<button type="button" data-tab="runs" class="' + (logSubTab === 'runs' ? 'on' : '') + '" onclick="switchLogSubTab(\'runs\')">运行记录</button>' +
                    '<button type="button" data-tab="logs" class="' + (logSubTab === 'logs' ? 'on' : '') + '" onclick="switchLogSubTab(\'logs\')">实时日志</button>' +
                    '<button type="button" data-tab="history" class="' + (logSubTab === 'history' ? 'on' : '') + '" onclick="switchLogSubTab(\'history\')">文件明细</button>' +
                '</div>' +
            '</div>' +
            '<div id="log-toolbar">' + buildLogToolbarHtml() + '</div>' +
            '<div id="log-page-body"></div>' +
        '</section>';

    await loadLogsContent();
    syncLogTimer(seq);
}

function toggleHideEmptyRuns() {
    logHideEmptyRuns = !logHideEmptyRuns;
    const btnEl = $('#hide-empty-btn');
    if (btnEl) {
        btnEl.classList.toggle('on', logHideEmptyRuns);
        btnEl.textContent = logHideEmptyRuns ? '隐藏空跑：开' : '隐藏空跑：关';
    }
    renderLogBody();
}

function onLogTaskChange(val) {
    logTaskFilter = val;
    logTextSearch = '';
    const inp = $('#log-text-filter');
    if (inp) inp.value = '';
    loadLogsContent();
}

function toggleLogAutoRefresh() {
    logAutoRefresh = !logAutoRefresh;
    const btnEl = $('#log-auto-btn');
    if (btnEl) {
        btnEl.classList.toggle('on', logAutoRefresh);
        btnEl.textContent = logAutoRefresh ? '自动刷新：开' : '自动刷新：关';
    }
    syncLogTimer(logPageSeq);
}

async function loadLogsContent(keepScroll = false) {
    const seq = ++logContentSeq;
    const tabSnap = logSubTab;
    let errText = '';
    if (tabSnap === 'runs') {
        const res = await api('/api/runs?limit=200');
        if (seq !== logContentSeq) return;
        if (!res.success && !Array.isArray(res.runs)) errText = res.error || '读取运行记录失败';
        else runsCache = res.runs || [];
    } else if (tabSnap === 'logs') {
        const res = await api('/api/logs?task_id=' + encodeURIComponent(logTaskFilter));
        if (seq !== logContentSeq) return;
        if (!res.success && !Array.isArray(res.logs)) errText = res.error || '读取日志失败';
        else fileLogsCache = res.logs || [];
    } else {
        const q = '/api/history?limit=120' + (logHistTaskFilter ? '&task_id=' + encodeURIComponent(logHistTaskFilter) : '');
        const res = await api(q);
        if (seq !== logContentSeq) return;
        if (!res.success && !Array.isArray(res.history)) errText = res.error || '读取文件明细失败';
        else fileHistoryCache = res.history || [];
    }
    if (seq !== logContentSeq || tabSnap !== logSubTab) return;
    lastLogError = errText;
    renderLogBody(keepScroll);
}

function openRunDetail(runId) {
    const r = runsCache.find((x) => x.run_id === runId);
    if (!r) return;
    const st = r.stats || {};
    const sk = calcSkipped(st);
    const stCls = runStateTone(r.state, r.error_code);
    const errBox = (r.error_code || r.error_message)
        ? '<div class="' + (stCls === 'warn' ? 'banner-warn' : 'banner-err') + '">' + ic('alert', 18) + '<div><b>' + esc(r.error_code || 'ERROR') + '</b>' + (r.error_message ? '<br>' + esc(r.error_message) : '') + '</div></div>'
        : '';
    dialog(
        '运行详情',
        '<div class="flex" style="margin-top:0;"><div><h3>' + esc(r.task_name || r.task_id) + '</h3><small class="mono">' + esc(r.run_id) + '</small></div>' + pillTag(stCls, runStateLabel(r.state)) + '</div>' +
        errBox +
        '<div class="kv-grid">' +
            kvItem('成功', st.success || 0) +
            kvItem('跳过', sk) +
            kvItem('失败', st.failed || 0) +
            kvItem('待核对', st.uncertain || 0) +
        '</div>' +
        '<div class="history">' +
            '<div><small>触发方式</small><span>' + esc(triggerLabel(r.trigger_source)) + '</span></div>' +
            '<div><small>开始时间</small><span>' + fmtTime(r.started_at || r.created_at) + '</span></div>' +
            '<div><small>结束时间</small><span>' + fmtTime(r.finished_at) + '</span></div>' +
            '<div><small>总耗时</small><span>' + fmtDuration(r.started_at, r.finished_at) + '</span></div>' +
        '</div>',
        '<button type="button" onclick="modal.close();logSubTab=\'logs\';logTaskFilter=\'' + escJs(r.task_id) + '\';logTextSearch=\'\';renderLogsPage()">查看任务日志</button><button type="button" class="primary" onclick="modal.close()">关闭</button>'
    );
}

function renderLogBody(keepScroll = false) {
    const box = $('#log-page-body');
    if (!box) return;
    box.classList.remove('is-loading');
    if (lastLogError) {
        box.innerHTML = emptyNote(lastLogError, '<button type="button" onclick="loadLogsContent()">重试</button>');
        return;
    }

    if (logSubTab === 'runs') {
        const kw = (logRunSearch || '').trim().toLowerCase();
        let base = runsCache.filter((r) => {
            if (logRunTaskFilter && r.task_id !== logRunTaskFilter) return false;
            if (logRunStateFilter === 'ISSUE' && !['FAILED', 'PARTIAL_FAILED', 'NEEDS_RECONCILE'].includes(r.state)) return false;
            if (logRunStateFilter === 'SUCCEEDED' && !['SUCCEEDED', 'SUCCESS'].includes(r.state)) return false;
            if (logRunStateFilter === 'ACTIVE' && !['RUNNING', 'QUEUED', 'CHECKING', 'WAITING_RECOVERY'].includes(r.state)) return false;
            if (kw && !(String(r.task_name || '') + ' ' + r.state + ' ' + (r.error_code || '') + ' ' + (r.error_message || '')).toLowerCase().includes(kw)) return false;
            return true;
        });
        let hiddenEmpty = 0;
        if (logHideEmptyRuns) {
            base = base.filter((r) => {
                const isSucc = r.state === 'SUCCEEDED' || r.state === 'SUCCESS';
                const total = Number((r.stats || {}).total || 0);
                if (isSucc && total === 0 && !r.error_code) { hiddenEmpty++; return false; }
                return true;
            });
        }
        const emptyHint = hiddenEmpty > 0
            ? '<div class="muted" style="font-size:12.5px;margin-bottom:8px;">已折叠 ' + hiddenEmpty + ' 条无变更空跑记录（0 文件），<button type="button" class="stat-btn" style="color:var(--blue);" onclick="toggleHideEmptyRuns()">展开全部</button></div>'
            : '';
        if (!base.length) { box.innerHTML = emptyHint + '<div class="empty">暂无匹配的运行记录</div>'; return; }
        box.innerHTML =
            emptyHint +
            '<div class="table-wrap"><table class="data-table"><thead><tr><th>时间</th><th>任务</th><th>触发</th><th>状态</th><th>耗时</th><th>统计</th><th></th></tr></thead><tbody>' +
            base
                .map((r) => {
                    const st = r.stats || {};
                    const sk = calcSkipped(st);
                    const canCancel = r.state === 'QUEUED' || r.state === 'WAITING_RECOVERY';
                    const stCls = runStateTone(r.state, r.error_code);
                    return (
                        '<tr class="tr-click" onclick="openRunDetail(\'' + escJs(r.run_id) + '\')"><td><small>' + fmtTime(r.created_at) + '</small></td><td><b>' + esc(r.task_name || r.task_id) + '</b></td><td><small>' + esc(triggerLabel(r.trigger_source)) + '</small></td><td>' + pillTag(stCls, runStateLabel(r.state)) + (r.error_code ? '<br><small class="danger">' + esc(r.error_code) + '</small>' : '') + '</td><td><small>' + fmtDuration(r.started_at, r.finished_at) + '</small></td><td><small>成功 ' + (st.success || 0) + ' · 跳过 ' + sk + ' · 失败 ' + (st.failed || 0) + '</small></td><td onclick="event.stopPropagation()">' + (canCancel ? '<button type="button" onclick="cancelRunById(\'' + escJs(r.run_id) + '\')">取消</button>' : '') + '</td></tr>'
                    );
                })
                .join('') +
            '</tbody></table></div>';
        return;
    }

    if (logSubTab === 'logs') {
        const lkw = (logTextSearch || '').trim().toLowerCase();
        const lines = lkw ? fileLogsCache.filter((l) => String(l).toLowerCase().includes(lkw)) : fileLogsCache;
        const oldBox = box.querySelector('.log-box');
        const prevTop = oldBox ? oldBox.scrollTop : 0;
        const atBottom = oldBox ? (oldBox.scrollHeight - oldBox.scrollTop - oldBox.clientHeight < 40) : true;
        box.innerHTML = '<div class="log-box">' + formatLogLines(lines) + '</div>';
        const lb = box.querySelector('.log-box');
        if (lb) lb.scrollTop = (!keepScroll || atBottom) ? lb.scrollHeight : prevTop;
        return;
    }

    const kw = (logHistSearch || '').trim().toLowerCase();
    const hist = fileHistoryCache.filter((h) => !kw || ((h.path || '') + ' ' + (h.status || '')).toLowerCase().includes(kw));
    if (!hist.length) { box.innerHTML = '<div class="empty">暂无文件记录</div>'; return; }
    const statusMap = {
        SUCCESS: ['ok', '成功'],
        SYNCED: ['ok', '成功'],
        SKIPPED: ['', '跳过'],
        FAILED: ['err', '失败'],
        DELETED: ['', '已清理'],
    };
    box.innerHTML = hist
        .map((h) => {
            const [cls, label] = statusMap[h.status] || ['', h.status || '-'];
            return '<div class="log flex"><small>' + fmtTime(h.timestamp) + '</small><span>' + esc(h.path) + '</span>' + pillTag(cls, label) + '</div>';
        })
        .join('');
}

function confirmClearTaskLogs() {
    const t = allTasks.find((x) => x.id === logTaskFilter);
    const label = logTaskFilter === 'general' ? '全局日志' : (t ? t.name : logTaskFilter);
    showPanel(
        '清空日志？',
        '<p>将清空「' + esc(label) + '」的实时日志内容。</p><small>运行记录与文件明细不受影响。</small>',
        '<button type="button" onclick="panel.close()">取消</button><button type="button" class="danger" onclick="clearTaskLogs()">确认清空</button>'
    );
}

async function clearTaskLogs() {
    panel.close();
    const res = await api('/api/logs/clear?task_id=' + encodeURIComponent(logTaskFilter), { method: 'POST' });
    if (!res.success) { toast(res.error || '清空失败'); return; }
    fileLogsCache = [];
    renderLogBody();
    toast('日志已清空');
}

async function cancelRunById(runId) {
    const res = await api('/api/runs/' + encodeURIComponent(runId) + '/cancel', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ reason: '用户在界面取消' }),
    });
    if (res.success) { toast('已取消运行'); loadLogsContent(); refreshAll(); }
    else toast(res.error || '取消失败');
}

// ==================== 页面 4：系统设置（对称 2 卡） ====================
async function renderSettingsPage() {
    const [sysRes, wdRes] = await Promise.all([api('/api/settings/system'), api('/api/settings/webdav')]);
    const sys = sysRes.config || {};
    lastSysConfig = Object.assign({}, sys);
    const wd = wdRes.config || {};
    const schedRunning = !!statusData.running;

    main.innerHTML =
        '<section class="page focus">' +
            '<div class="sec-head"><h1>系统设置</h1><small>引擎参数、本地偏好、辅助协议与诊断信息</small></div>' +
            '<div class="settings-grid">' +
                '<div class="panel-box">' +
                    '<h3>同步引擎与偏好</h3><small>调度策略、安全清源与本机显示偏好</small>' +
                    '<div class="log flex"><span>后台调度器</span>' + switchBtnHtml('sys-sched', schedRunning, 'toggleScheduler(' + !schedRunning + ')', '后台调度器') + '</div>' +
                    '<div class="log flex"><span>失败重试次数 <small>0 - 10 次</small></span><input id="sys-retry" type="number" min="0" max="10" value="' + Number(sys.sync_retry_count ?? 3) + '" onchange="saveSysInt(\'sync_retry_count\',this,0,10)"></div>' +
                    '<div class="log flex"><span>最大并发存储数 <small>1 - 4</small></span><input id="sys-workers" type="number" min="1" max="4" value="' + Number(sys.max_concurrent_storages ?? 2) + '" onchange="saveSysInt(\'max_concurrent_storages\',this,1,4)"></div>' +
                    '<div class="log flex"><span>子进程隔离与心跳监控</span>' + switchBtnHtml('sys-isolate', sys.isolate_worker_process, 'saveSys({isolate_worker_process:!lastSysConfig.isolate_worker_process})', '子进程隔离与心跳监控') + '</div>' +
                    '<div class="log flex"><span>可复核自动清源总开关</span>' + switchBtnHtml('sys-vdel', sys.enable_verified_delete, 'saveSys({enable_verified_delete:!lastSysConfig.enable_verified_delete})', '可复核自动清源总开关') + '</div>' +
                    '<div class="log flex"><span>紧凑列表模式</span>' + switchBtnHtml('pref-compact', pref.compact, 'pref.compact=!pref.compact;savePref();render()', '紧凑列表模式') + '</div>' +
                '</div>' +
                '<div class="panel-box">' +
                    '<h3>辅助协议与系统信息</h3><small>WebDAV 直传、扩展名配置与运行环境</small>' +
                    '<div class="log flex"><span class="row-inline">' + ic('cloud', 17) + '<span>WebDAV 直传 <small>' + esc(wd.url || '未配置') + '</small></span></span><button type="button" onclick="openWebDavDialog()">配置</button></div>' +
                    '<div class="log flex"><span>STRM 额外扩展名</span><button type="button" onclick="openExtDialog()">编辑</button></div>' +
                    '<div class="log flex"><span>版本</span><strong class="mono">v' + esc(statusData.version || '-') + '</strong></div>' +
                    '<div class="log flex"><span>运行环境</span><strong>' + (statusData.is_docker ? 'Docker 容器' : '本地进程') + '</strong></div>' +
                    '<div class="log flex"><span>配置路径</span><code class="set-path mono" title="点击复制：' + esc(statusData.config_path || '-') + '" onclick="copyText(\'' + escJs(statusData.config_path || '') + '\')">' + esc(statusData.config_path || '-') + '</code></div>' +
                    '<div class="log flex"><span>脱敏诊断信息</span><button type="button" onclick="exportDiagnostics()">' + ic('download', 15) + '导出 JSON</button></div>' +
                '</div>' +
            '</div>' +
        '</section>';
}

function saveSysInt(key, el, minVal, maxVal) {
    const raw = String(el?.value ?? '').trim();
    const num = Number(raw);
    if (raw === '' || isNaN(num) || !Number.isInteger(num) || num < minVal || num > maxVal) {
        applySysConfigToUi(lastSysConfig);
        toast('请输入 ' + minVal + ' - ' + maxVal + ' 之间的整数');
        return;
    }
    return saveSys({ [key]: num });
}

function applySysConfigToUi(cfg) {
    if (!cfg) return;
    const retryEl = $('#sys-retry');
    if (retryEl && cfg.sync_retry_count !== undefined) retryEl.value = Number(cfg.sync_retry_count);
    const workersEl = $('#sys-workers');
    if (workersEl && cfg.max_concurrent_storages !== undefined) workersEl.value = Number(cfg.max_concurrent_storages);
    const isoEl = $('#sys-isolate');
    if (isoEl && cfg.isolate_worker_process !== undefined) isoEl.setAttribute('aria-checked', String(!!cfg.isolate_worker_process));
    const vdelEl = $('#sys-vdel');
    if (vdelEl && cfg.enable_verified_delete !== undefined) vdelEl.setAttribute('aria-checked', String(!!cfg.enable_verified_delete));
}

async function saveSys(patch, opts = {}) {
    const prev = Object.assign({}, lastSysConfig);
    const res = await api('/api/settings/system', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch),
    });
    if (!res.success) {
        lastSysConfig = prev;
        applySysConfigToUi(prev);
        toast(res.error || '保存失败，已恢复原值');
        return false;
    }
    lastSysConfig = Object.assign({}, prev, res.config || patch);
    if (!opts.skipRender) applySysConfigToUi(lastSysConfig);
    toast('系统设置已保存');
    return true;
}

async function openWebDavDialog() {
    const res = await api('/api/settings/webdav');
    const c = res.config || {};
    dialog(
        'WebDAV 目标配置',
        '<form id="wd-form">' +
            '<label>WebDAV 地址<input name="url" value="' + esc(c.url || '') + '" placeholder="https://example.com/dav"></label>' +
            '<div class="form-row-2"><label>用户名<input name="username" value="' + esc(c.username || '') + '"></label><label>密码<input name="password" type="password" placeholder="' + (c.has_password ? '已保存，留空不变' : '输入密码') + '"></label></div>' +
            '<div class="form-row-2"><label>根路径<input name="root_path" value="' + esc(c.root_path || '/') + '"></label><label>超时 (秒)<input name="timeout" type="number" min="5" max="300" value="' + Number(c.timeout || 30) + '"></label></div>' +
        '</form>',
        '<button type="button" id="wd-test-btn" onclick="testWebDavForm()">测试连接</button><button type="submit" form="wd-form" id="wd-save-btn" class="primary">保存配置</button>'
    );
    $('#wd-form').onsubmit = async (e) => {
        e.preventDefault();
        const btnEl = $('#wd-save-btn');
        if (btnEl) btnEl.disabled = true;
        try {
            const r = await api('/api/settings/webdav', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(readWebDavForm(e.target)) });
            if (r.success) { modal.close(); toast('WebDAV 配置已保存'); if (page === 4) renderSettingsPage(); }
            else toast(r.error || '保存失败');
        } finally {
            if (btnEl) btnEl.disabled = false;
        }
    };
}

async function testWebDavForm() {
    const f = $('#wd-form');
    if (!f) return;
    const btnEl = $('#wd-test-btn');
    if (btnEl) btnEl.disabled = true;
    try {
        const r = await api('/api/settings/webdav/test', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(readWebDavForm(f)),
        });
        toast(r.success ? (r.message || 'WebDAV 连接成功') : (r.error || '连接失败'));
    } finally {
        if (btnEl) btnEl.disabled = false;
    }
}

async function openExtDialog() {
    const res = await api('/api/settings/extensions');
    const e = res.extensions || {};
    dialog(
        'STRM 额外扩展名',
        '<form id="ext-form">' +
            '<label>字幕扩展名<input name="subtitle" value="' + esc(e.subtitle || '.srt,.ass,.ssa,.sub,.vtt') + '"></label>' +
            '<label>图片扩展名<input name="image" value="' + esc(e.image || '.jpg,.jpeg,.png,.bmp,.gif,.webp') + '"></label>' +
            '<label>NFO 扩展名<input name="nfo" value="' + esc(e.nfo || '.nfo') + '"></label>' +
            '<label>其他扩展名<input name="other" value="' + esc(e.other || '') + '"></label>' +
        '</form>',
        '<button type="button" onclick="modal.close()">取消</button><button type="submit" form="ext-form" id="ext-save-btn" class="primary">保存</button>'
    );
    $('#ext-form').onsubmit = async (ev) => {
        ev.preventDefault();
        const btnEl = $('#ext-save-btn');
        if (btnEl) btnEl.disabled = true;
        try {
            const f = ev.target;
            const r = await api('/api/settings/extensions', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    subtitle: f.subtitle.value.trim(),
                    image: f.image.value.trim(),
                    nfo: f.nfo.value.trim(),
                    other: f.other.value.trim(),
                }),
            });
            if (r.success) { modal.close(); toast('扩展名设置已保存'); }
            else toast(r.error || '保存失败');
        } finally {
            if (btnEl) btnEl.disabled = false;
        }
    };
}
