/* The bell and its panel. Same layout as the MDM dashboard's NotificationBell; server text
 * only ever reaches the page through textContent. */
(function () {
  'use strict';

  const EVERY = 60000;
  const SLOWEST = 300000;

  // Lucide outlines (ISC), only the ones used here.
  const ICON = {
    bell: ['M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9', 'M10.3 21a1.94 1.94 0 0 0 3.4 0'],
    search: ['M11 3a8 8 0 1 0 0 16 8 8 0 0 0 0-16z', 'm21 21-4.3-4.3'],
    checks: ['M18 6 7 17l-5-5', 'm22 10-7.5 7.5L13 16'],
    right: ['M5 12h14', 'm12 5 7 7-7 7'],
    left: ['M19 12H5', 'm12 19-7-7 7-7'],
    x: ['M18 6 6 18', 'm6 6 12 12'],
    cloudOff: ['m2 2 20 20', 'M5.8 5.8A7 7 0 0 0 9 19h8.5a4.5 4.5 0 0 0 1.3-.2', 'M21.5 16.5A4.5 4.5 0 0 0 17.5 10h-1.8A7 7 0 0 0 10 5.1'],
    calendar: ['M8 2v4', 'M16 2v4', 'M3 10h18', 'M5 4h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z'],
    download: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'm7 10 5 5 5-5', 'M12 15V3'],
    copy: ['M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2z', 'M4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2'],
    wifiOff: ['m2 2 20 20', 'M8.5 16.5a5 5 0 0 1 7 0', 'M5 13a10 10 0 0 1 5.2-2.7', 'M19 13a10 10 0 0 0-2-1.5', 'M2 8.8a15 15 0 0 1 4.2-2.6', 'M22 8.8a15 15 0 0 0-11.3-3.8', 'M12 20h.01'],
    clipboard: ['M9 2h6a1 1 0 0 1 1 1v2a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1z', 'M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2', 'm9 14 2 2 4-4'],
    key: ['M15.5 7.5 21 2', 'm17 6 3 3', 'M7.5 10a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11z', 'm11.4 11.6 4.1-4.1'],
    server: ['M4 2h16a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2z', 'M4 14h16a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2z', 'M6 6h.01', 'M6 18h.01'],
    database: ['M12 8c5 0 9-1.3 9-3s-4-3-9-3-9 1.3-9 3 4 3 9 3z', 'M3 5v14c0 1.7 4 3 9 3', 'M21 5v5', 'M3 12c0 1.7 4 3 9 3', 'M14 19h8', 'm18 15 4 4-4 4'],
    refresh: ['M21 12a9 9 0 1 1-9-9c2.5 0 4.9 1 6.7 2.7L21 8', 'M21 3v5h-5'],
  };

  // type -> category, icon, and the three sentences (one, many, detail).
  const KINDS = {
    expired: ['license', 'calendar', (n) => `Lisensi ${n} sudah habis`, (c) => `${c} lisensi sudah habis`, () => 'Dashboard MDM pelanggan hanya bisa dibaca dan HP baru tidak bisa ditambah.'],
    expiring: ['license', 'calendar', (n) => `Lisensi ${n} segera habis`, (c) => `${c} lisensi segera habis`, (g) => (g.severity === 'critical' ? 'Habis dalam 7 hari atau kurang. Perpanjang sekarang.' : 'Habis dalam 30 hari.')],
    pending_pickup: ['license', 'download', (n) => `Lisensi ${n} belum diambil`, (c) => `${c} lisensi belum diambil`, () => 'Perubahan belum berlaku di pelanggan.'],
    duplicate_identity: ['installation', 'copy', (n) => `Identitas ganda di server ${n}`, (c) => `${c} server memakai identitas ganda`, () => 'Dua mesin memakai identitas yang sama.'],
    silent: ['installation', 'wifiOff', (n) => `Server ${n} terputus`, (c) => `${c} server terputus`, () => 'Tidak terhubung 7 hari atau lebih.'],
    task_failed: ['installation', 'clipboard', (n) => `Tugas gagal di server ${n}`, (c) => `Tugas gagal di ${c} server`, () => 'Periksa riwayat tugas di server ini.'],
    task_ended: ['installation', 'clipboard', (n) => `Tugas di server ${n} tidak jalan`, (c) => `Tugas tidak jalan di ${c} server`, () => 'Ditolak pelanggan atau lewat batas waktu.'],
    customer_update_failed: ['installation', 'refresh', (n) => `Pembaruan server ${n} gagal`, (c) => `Pembaruan gagal di ${c} server`, () => 'Server belum memakai versi baru. Hubungi pelanggan.'],
    registration_expired: ['customer', 'key', (n) => `Kode Koneksi ${n} kedaluwarsa`, (c) => `${c} Kode Koneksi kedaluwarsa`, () => 'Server pelanggan belum tersambung.'],
    no_server: ['customer', 'server', (n) => `${n} belum punya server MDM`, (c) => `${c} pelanggan belum punya server MDM`, () => 'Pelanggan belum bisa memakai produk.'],
    backup_failed: ['server', 'database', () => 'Backup server lisensi gagal', () => 'Backup server lisensi gagal', () => 'Data sejak backup berhasil terakhir berisiko hilang.'],
    update_failed: ['server', 'refresh', () => 'Pembaruan server lisensi gagal', () => 'Pembaruan server lisensi gagal', () => 'Server mungkin masih memakai versi lama.'],
  };
  const UNKNOWN = ['other', 'bell', () => 'Peringatan baru', (c) => `${c} peringatan baru`, () => 'Buka Beranda untuk melihatnya.'];
  const CATEGORY_LABEL = { license: 'Lisensi', installation: 'Server pelanggan', customer: 'Pelanggan', server: 'Server lisensi', other: 'Lainnya' };
  const TABS = [['all', 'Semua'], ['action', 'Perlu tindakan'], ['license', 'Lisensi'], ['customer', 'Server pelanggan'], ['server', 'Server lisensi']];
  const BOXES = [['action', 'perlu tindakan'], ['customer', 'server pelanggan'], ['license', 'lisensi']];

  const kind = (type) => (Object.prototype.hasOwnProperty.call(KINDS, type) ? KINDS[type] : UNKNOWN);
  const category = (type) => kind(type)[0];

  function title(g) {
    const k = kind(g.type);
    return g.count === 1 && g.subject ? k[2](g.subject.name) : k[3](g.count);
  }

  function inFilter(g, filter) {
    const c = category(g.type);
    if (filter === 'all') return true;
    if (filter === 'action') return g.severity !== 'info';
    if (filter === 'customer') return c === 'installation' || c === 'customer';
    return c === filter;
  }

  // Where a card leads (RENCANA 4, License Server table). "Hanya lihat" has no license or
  // code lists, so groups of several go to the customer list.
  function destination(g, role) {
    const viewer = role === 'viewer';
    const home = { path: 'overview', spot: '#tab-overview', label: 'Buka Beranda' };
    if (!Object.prototype.hasOwnProperty.call(KINDS, g.type)) return home;
    // Backup and updates are the Owner's pages.
    if (category(g.type) === 'server' && role !== 'owner') return home;
    if (g.type === 'backup_failed') return { path: 'backup', spot: '#tab-settings [data-sub="backup"]', label: 'Buka Backup' };
    if (g.type === 'update_failed') return { path: 'updates', spot: '#tab-settings [data-sub="updates"]', label: 'Buka Pembaruan' };
    const s = g.subject;
    if (g.count === 1 && s && s.customer_id) {
      return {
        path: 'customer/' + s.customer_id, customerId: s.customer_id, installationId: s.installation_id || '',
        spot: s.installation_id ? '#installation-detail' : '#tab-installations', label: 'Buka pelanggan',
      };
    }
    const list = { path: 'customers', spot: '#tab-customers', label: 'Lihat pelanggan' };
    if (viewer) return list;
    if (g.type === 'expired') return { path: 'licenses', spot: '#tab-licenses-global', label: 'Lihat lisensi' };
    if (g.type === 'expiring') return { path: 'expiring', spot: '#tab-licenses-global', label: 'Lihat lisensi' };
    if (g.type === 'registration_expired') return { path: 'codes', spot: '#tab-codes-all', label: 'Lihat kode' };
    return list;
  }

  const shownAt = (g) => g.resolved_at || g.latest_at;
  const dayStart = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

  // Newest first, cut into days of the operator's own clock.
  function byDay(groups, now) {
    const out = [];
    for (const g of [...groups].sort((a, b) => Date.parse(shownAt(b)) - Date.parse(shownAt(a)))) {
      const at = new Date(shownAt(g));
      const days = Math.round((dayStart(now) - dayStart(at)) / 86400000);
      const label = days <= 0 ? 'Hari ini' : days === 1 ? 'Kemarin' : at.toLocaleDateString('id-ID', { day: 'numeric', month: 'short', year: 'numeric' });
      let last = out[out.length - 1];
      if (!last || last.label !== label) out.push(last = { label, days, items: [] });
      last.items.push(g);
    }
    return out;
  }

  function timeText(g, days) {
    const at = new Date(shownAt(g));
    return days <= 0 ? at.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' }) : days + ' hari lalu';
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function icon(name, size) {
    const NS = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(NS, 'svg');
    for (const [k, v] of Object.entries({ width: size, height: size, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': 2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' })) svg.setAttribute(k, v);
    for (const d of ICON[name]) {
      const p = document.createElementNS(NS, 'path');
      p.setAttribute('d', d);
      svg.appendChild(p);
    }
    return svg;
  }

  function button(cls, label, onClick) {
    const b = el('button', cls, label);
    b.type = 'button';
    b.onclick = onClick;
    return b;
  }

  // What a card pointed at is outlined for a few seconds, once the page has drawn it.
  function spotlight(selector) {
    const started = Date.now();
    (function find() {
      const target = document.querySelector(selector);
      if (!target || !target.getClientRects().length) {
        if (Date.now() - started < 8000) setTimeout(find, 100);
        return;
      }
      // Only one thing is pointed at, also when the last outline is still showing.
      document.querySelectorAll('.spot').forEach((other) => other.classList.remove('spot'));
      target.classList.add('spot');
      if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
      target.focus({ preventScroll: true });
      target.scrollIntoView({ block: 'nearest' });
      // Cards above may still be loading and push it away.
      setTimeout(() => target.scrollIntoView({ block: 'nearest' }), 700);
      setTimeout(() => target.classList.remove('spot'), 4000);
    })();
  }

  /** go(dest) opens the page; start(role) is called for the signed-in operator. */
  function createNotificationBell({ host, go, onStatus }) {
    let role = '';
    let open = false;
    let view = 'active';
    let filter = 'all';
    let searching = false;
    let query = '';
    let active = null;
    let resolved = null;
    let failed = false;
    let resolvedFailed = false;
    let timer = 0;
    let fails = 0;
    let request = null;
    let running = false;
    let knownUrgent = null;

    const root = el('div', 'bell');
    const bell = button('bell-btn', null, () => (open ? close() : show()));
    bell.setAttribute('aria-haspopup', 'dialog');
    bell.setAttribute('aria-expanded', 'false');
    bell.appendChild(icon('bell', 18));
    const badge = el('span', 'bell-badge hidden');
    badge.setAttribute('aria-hidden', 'true');
    badge.dataset.testid = 'bell-badge';
    bell.appendChild(badge);
    const live = el('span', 'sr-only');
    live.setAttribute('aria-live', 'polite');

    const panel = el('div', 'notif-panel hidden');
    panel.setAttribute('role', 'dialog');
    panel.setAttribute('aria-label', 'Notifikasi');
    panel.tabIndex = -1;
    const head = el('div', 'notif-head');
    const tile = el('span', 'notif-tile');
    tile.appendChild(icon('bell', 19));
    const heading = el('div', 'notif-heading');
    const subtitle = el('p', 'notif-sub');
    subtitle.dataset.testid = 'notif-subtitle';
    heading.append(el('h2', '', 'Notifikasi'), subtitle);
    const searchBtn = button('notif-icon', null, () => { searching = !searching; query = ''; input.value = ''; render(); if (searching) input.focus(); });
    searchBtn.setAttribute('aria-label', 'Cari notifikasi');
    searchBtn.title = 'Cari notifikasi';
    searchBtn.appendChild(icon('search', 16));
    const allBtn = button('notif-icon', null, () => { markAll(); panel.focus(); });
    allBtn.setAttribute('aria-label', 'Tandai semua dibaca');
    allBtn.title = 'Tandai semua dibaca';
    allBtn.appendChild(icon('checks', 16));
    head.append(tile, heading, searchBtn, allBtn);

    const searchRow = el('label', 'notif-search hidden');
    const input = el('input');
    input.type = 'search';
    input.placeholder = 'Cari pelanggan atau jenis…';
    input.setAttribute('aria-label', 'Cari notifikasi');
    input.autocomplete = 'off';
    input.oninput = () => { query = input.value; render(); };
    searchRow.append(icon('search', 15), input);

    const boxes = el('div', 'notif-boxes');
    const tabs = el('div', 'notif-tabs');
    tabs.setAttribute('role', 'tablist');
    tabs.setAttribute('aria-label', 'Saring notifikasi');
    const body = el('div', 'notif-body');
    body.setAttribute('role', 'tabpanel');
    const foot = el('div', 'notif-foot');
    const toggle = button('notif-toggle', null, () => {
      view = view === 'active' ? 'resolved' : 'active';
      filter = 'all';
      if (view === 'resolved') void loadResolved();
      render();
      panel.focus();
    });
    foot.appendChild(toggle);
    panel.append(head, searchRow, boxes, tabs, body, foot);
    root.append(bell, live, panel);
    host.appendChild(root);

    function visibleTabs() {
      return TABS.filter(([key]) => (key !== 'server' || role === 'owner') && !(view === 'resolved' && key === 'action'));
    }

    tabs.onkeydown = (e) => {
      const list = visibleTabs().map(([key]) => key);
      const at = list.indexOf(filter);
      const next = e.key === 'ArrowRight' ? at + 1 : e.key === 'ArrowLeft' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? list.length - 1 : null;
      if (next === null) return;
      e.preventDefault();
      filter = list[(next + list.length) % list.length];
      render();
      const tab = tabs.querySelector(`[data-tab="${filter}"]`);
      tab.focus();
      tab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    };

    function render() {
      const unread = active ? active.unread : 0;
      const unknown = failed && !active;
      badge.classList.toggle('hidden', !(unread > 0 || unknown));
      badge.classList.toggle('unknown', unknown);
      badge.textContent = unknown ? '?' : unread > 99 ? '99+' : String(unread);
      bell.setAttribute('aria-label', unknown ? 'Notifikasi, belum bisa diperiksa' : unread > 0 ? `Notifikasi, ${unread} belum dibaca` : 'Notifikasi');
      bell.classList.toggle('open', open);
      if (!open) return;

      const data = view === 'resolved' ? resolved : active;
      const loadFailed = view === 'resolved' ? resolvedFailed : failed;
      const groups = data ? data.groups : [];
      const count = (f) => groups.filter((g) => inFilter(g, f)).length;

      subtitle.textContent = view === 'resolved' ? 'Sudah selesai, 7 hari terakhir'
        : unknown ? 'Belum bisa diperiksa' : !active ? 'Memuat…' : `${unread} belum dibaca`;
      searchBtn.setAttribute('aria-pressed', String(searching));
      searchRow.classList.toggle('hidden', !searching);
      allBtn.disabled = view !== 'active' || !unread;

      // Rebuilding drops focus: remember which control had it.
      const focused = panel.contains(document.activeElement) ? document.activeElement.dataset.focus : '';

      boxes.textContent = '';
      boxes.classList.toggle('hidden', view !== 'active');
      for (const [key, label] of BOXES) {
        const box = button('notif-box box-' + key, null, () => { filter = filter === key ? 'all' : key; render(); });
        box.dataset.focus = 'box-' + key;
        box.dataset.testid = 'notif-box-' + key;
        box.setAttribute('aria-pressed', String(filter === key));
        box.append(el('b', '', active ? String(count(key)) : unknown ? '—' : '…'), el('span', '', label));
        boxes.appendChild(box);
      }

      tabs.textContent = '';
      for (const [key, label] of visibleTabs()) {
        const tab = button('notif-tab', label, () => { filter = key; render(); });
        tab.setAttribute('role', 'tab');
        tab.dataset.tab = key;
        tab.dataset.focus = 'tab-' + key;
        tab.setAttribute('aria-selected', String(filter === key));
        tab.tabIndex = filter === key ? 0 : -1;
        if (data) tab.appendChild(el('span', 'notif-count', String(count(key))));
        tabs.appendChild(tab);
      }

      const scroll = body.scrollTop;
      body.textContent = '';
      body.setAttribute('aria-busy', String(!data && !loadFailed));
      if (loadFailed && data) {
        const note = el('p', 'notif-stale', `Belum bisa diperbarui. Data per ${new Date(data.generated_at).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}.`);
        note.setAttribute('role', 'status');
        body.appendChild(note);
      }
      if (!data && !loadFailed) {
        const wait = el('div', 'notif-loading');
        wait.dataset.testid = 'notif-loading';
        wait.appendChild(el('span', 'sr-only', 'Memuat…'));
        for (let i = 0; i < 3; i++) wait.appendChild(el('div', 'notif-skeleton'));
        body.appendChild(wait);
      }
      if (!data && loadFailed) {
        const box = el('div', 'notif-empty');
        box.setAttribute('role', 'alert');
        box.append(icon('cloudOff', 28), el('strong', '', 'Belum bisa diperiksa'), el('p', '', 'Periksa sambungan, lalu coba lagi.'));
        box.appendChild(button('btn small', 'Coba lagi', () => (view === 'resolved' ? loadResolved() : load())));
        body.appendChild(box);
      }
      const q = query.trim().toLowerCase();
      const shown = groups.filter((g) => inFilter(g, filter)
        && (!q || [title(g), kind(g.type)[4](g), CATEGORY_LABEL[category(g.type)]].some((s) => s.toLowerCase().includes(q))));
      if (data && !shown.length) {
        const box = el('div', 'notif-empty');
        box.append(icon('bell', 28), el('p', '', q ? 'Tidak ada yang cocok.' : filter !== 'all' ? 'Tidak ada di bagian ini.'
          : view === 'resolved' ? 'Belum ada yang selesai dalam 7 hari.' : 'Tidak ada yang perlu diperhatikan.'));
        body.appendChild(box);
      }
      for (const section of byDay(shown, new Date())) {
        const block = el('section', 'notif-section');
        block.appendChild(el('h3', 'notif-day', section.label));
        const list = el('ul', 'notif-list');
        for (const g of section.items) list.appendChild(card(g, section.days));
        block.appendChild(list);
        body.appendChild(block);
      }
      if (data && data.truncated) body.appendChild(el('p', 'notif-more', `Hanya ${groups.length} kelompok terbaru yang ditampilkan.`));
      body.scrollTop = scroll;

      toggle.textContent = '';
      if (view === 'resolved') toggle.appendChild(icon('left', 14));
      toggle.appendChild(el('span', '', view === 'active' ? 'Lihat yang sudah selesai (7 hari)' : 'Kembali ke yang masih berlaku'));

      if (focused) (panel.querySelector(`[data-focus="${CSS.escape(focused)}"]`) || panel).focus({ preventScroll: true });
    }

    function card(g, days) {
      const [cat, glyph, , , detail] = kind(g.type);
      const dest = destination(g, role);
      const fresh = view === 'active' && g.unread;
      const b = button('notif-card' + (fresh ? ' fresh' : ''), null, () => {
        if (fresh) markRead(g);
        close();
        go(dest);
        spotlight(dest.spot);
      });
      b.dataset.testid = 'notif-card';
      b.dataset.type = g.type;
      b.dataset.unread = String(Boolean(fresh));
      b.dataset.focus = 'card-' + g.key;

      const mark = el('span', 'notif-mark');
      if (fresh) {
        const dot = el('span', 'notif-dot');
        dot.appendChild(el('span', 'sr-only', 'Belum dibaca'));
        mark.appendChild(dot);
      }
      const severity = g.severity === 'critical' ? 'critical' : g.severity === 'warning' ? 'warning' : 'info';
      const sev = el('span', 'notif-sev ' + severity);
      sev.appendChild(icon(glyph, 18));
      mark.appendChild(sev);

      const text = el('span', 'notif-text');
      const top = el('span', 'notif-top');
      const time = el('time', '', timeText(g, days));
      time.dateTime = shownAt(g);
      top.append(el('span', 'notif-title', title(g)), time);
      const chips = el('span', 'notif-chips');
      if (severity === 'critical') chips.appendChild(el('span', 'notif-chip critical', 'Kritis'));
      chips.appendChild(el('span', 'notif-chip cat-' + cat, CATEGORY_LABEL[cat]));
      const goChip = el('span', 'notif-chip go');
      goChip.append(icon('right', 12), el('span', '', dest.label));
      chips.appendChild(goChip);
      text.append(top, el('span', 'notif-detail', detail(g)), chips);
      b.append(mark, text);
      const li = el('li');
      li.appendChild(b);
      return li;
    }

    async function fetchList(scope, signal) {
      const res = await fetch('/v1/notifications?scope=' + scope, { credentials: 'include', headers: { Accept: 'application/json' }, signal });
      if (!res.ok) throw Object.assign(new Error('notifications ' + res.status), { status: res.status });
      return res.json();
    }

    // Every 60 s, slower while failing, not at all while the tab is hidden.
    async function load() {
      clearTimeout(timer);
      if (!running || document.hidden) return;
      // A reload replaces the request before it, so a slow old answer cannot undo "read".
      if (request) request.abort();
      const mine = (request = new AbortController());
      const deadline = setTimeout(() => mine.abort(), 10000);
      try {
        const data = await fetchList('active', mine.signal);
        if (!running || mine !== request) return;
        if (fails) onStatus?.(null);
        fails = 0;
        failed = false;
        active = data;
        // Only urgent groups that arrive while the page is open are read out.
        const urgent = data.groups.filter((g) => g.unread && g.severity === 'critical');
        if (knownUrgent) live.textContent = urgent.filter((g) => !knownUrgent.has(g.key)).map(title).join('. ');
        knownUrgent = new Set(urgent.map((g) => g.key));
      } catch (e) {
        if (!running || mine !== request) return;
        if (e.status === 401) { stop(); return; }
        fails++;
        failed = true;
        onStatus?.(false);
      } finally {
        clearTimeout(deadline);
      }
      render();
      timer = setTimeout(load, Math.min(EVERY * 2 ** fails, SLOWEST));
    }

    async function loadResolved() {
      resolvedFailed = false;
      render();
      try {
        const data = await fetchList('resolved', AbortSignal.timeout(10000));
        if (!running) return;
        resolved = data;
      } catch {
        if (!running) return;
        resolvedFailed = true;
      }
      render();
    }

    function send(payload) {
      // Either way the next read tells the truth; a failed write shows as unread again.
      fetch('/v1/notifications/read', { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) })
        .catch(() => {})
        .finally(() => load());
    }

    function markRead(g) {
      if (active) {
        active = { ...active, groups: active.groups.map((x) => (x.key === g.key ? { ...x, unread: false } : x)) };
        active.unread = active.groups.filter((x) => x.unread).length;
      }
      render();
      send({ groups: [{ key: g.key, up_to: g.latest_at }] });
    }

    // Only up to what is on screen: anything newer stays unread.
    function markAll() {
      if (!active) return;
      const upTo = active.generated_at;
      active = { ...active, unread: 0, groups: active.groups.map((x) => ({ ...x, unread: false })) };
      render();
      send({ all_up_to: upTo });
    }

    function place() {
      // Under 640 px the panel spans the screen below the bell, wherever the top bar sits.
      if (window.innerWidth > 640) { panel.style.top = ''; panel.style.maxHeight = ''; return; }
      let top = bell.getBoundingClientRect().bottom + 8;
      if (top < 8 || window.innerHeight - top < 420) top = 12;
      panel.style.top = top + 'px';
      panel.style.maxHeight = (window.innerHeight - top - 12) + 'px';
    }

    function show() {
      open = true;
      panel.classList.remove('hidden');
      bell.setAttribute('aria-expanded', 'true');
      place();
      render();
      requestAnimationFrame(() => requestAnimationFrame(() => open && panel.classList.add('in')));
      panel.focus({ preventScroll: true });
      void load();
    }

    function close() {
      if (!open) return;
      open = false;
      view = 'active';
      filter = 'all';
      searching = false;
      query = '';
      input.value = '';
      bell.setAttribute('aria-expanded', 'false');
      panel.classList.remove('in');
      setTimeout(() => { if (!open) panel.classList.add('hidden'); }, 200);
      render();
    }

    const onDown = (e) => { if (open && !root.contains(e.target)) close(); };
    const onKey = (e) => {
      if (!open || e.key !== 'Escape') return;
      e.preventDefault();
      close();
      bell.focus();
    };
    const onVisible = () => { if (document.hidden) clearTimeout(timer); else void load(); };
    // Tabbing out of the panel closes it; a click inside keeps focus within.
    root.addEventListener('focusout', (e) => { if (open && e.relatedTarget && !root.contains(e.relatedTarget)) close(); });
    window.addEventListener('resize', () => { if (open) place(); });

    function start(operatorRole) {
      stop();
      role = operatorRole;
      running = true;
      root.classList.remove('hidden');
      document.addEventListener('mousedown', onDown);
      document.addEventListener('keydown', onKey);
      document.addEventListener('visibilitychange', onVisible);
      render();
      void load();
    }

    function stop() {
      running = false;
      clearTimeout(timer);
      if (request) request.abort();
      close();
      active = resolved = knownUrgent = null;
      failed = resolvedFailed = false;
      fails = 0;
      live.textContent = '';
      root.classList.add('hidden');
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
      document.removeEventListener('visibilitychange', onVisible);
    }

    root.classList.add('hidden');
    // reload: called after the console changes something, so a fixed problem leaves at once.
    return { start, stop, reload: () => void load() };
  }

  const iconFor = (type) => icon(kind(type)[1], 20);
  window.CendoryxNotifications = { create: createNotificationBell, destination, inFilter, title, byDay, category, iconFor };
})();
