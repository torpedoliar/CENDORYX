(function () {
  const state = {
    operator: null,
    customers: [],
    installations: [],
    codes: [],
    registrationCodes: [],
    authorityFingerprint: '',
    overview: null,
    customerFilter: '',
    selectedInstallation: null,
    selectedInstallationActivity: [],
    selectedInstallationTasks: [],
    installTasksStatus: '',
    selectedInstallTab: 'summary',
    licHist: {},
    licInst: '',
    licDetailId: '',
    cTab: 'installs',
    voidBanner: null,
    voidTarget: null,
    globalLicenses: { items: [], total: 0, limit: 50, offset: 0, summary: null, status: 'idle', q: '', filterStatus: '', expiring: '' },
    wiz: null,
    installActivityStatus: '',
    keys: [],
    releases: [],
    releaseTokens: [],
    recoveryPackStale: false,
    operators: [],
    settings: null,
    backups: [],
    selfUpdates: null,
    audit: [],
    setupCode: '',
    setupTotpSecret: '',
    pending2FASecret: '',
    // Settings self-enrollment keeps its own secret so the admin/operator form state
    // (pending2FASecret) is never overwritten by the owner's own enrollment flow.
    settings2FASecret: ''
  };

  const $ = (id) => document.getElementById(id);

  function showAlert(msg, isError) {
    const el = $('global-alert');
    el.textContent = msg;
    el.className = 'alert ' + (isError ? 'error' : 'ok');
    el.classList.remove('hidden');
  }

  function clearAlert() {
    const el = $('global-alert');
    el.textContent = '';
    el.className = 'alert hidden';
  }

  function showWizMsg(msg, isError) {
    const err = $('wiz-error');
    const ok = $('wiz-ok');
    err.classList.add('hidden');
    ok.classList.add('hidden');
    if (!msg) return;
    const target = isError ? err : ok;
    target.textContent = msg;
    target.classList.remove('hidden');
  }

  function translateLsError(status, code, reason) {
    const raw = String(reason || '').trim();
    const low = raw.toLowerCase();
    if (low.includes('recovery pack')) return 'Unduh paket pemulihan (recovery pack) terenkripsi terlebih dahulu sebelum menyelesaikan penyiapan.';
    if (low.includes('valid authenticator code is required') || low.includes('current authenticator code')) return 'Kode autentikator (TOTP) 6 digit wajib diisi dan sesuai.';
    if (low.includes('current password is required')) return 'Kata sandi saat ini wajib diisi.';
    if (low.includes('invalid credentials')) return 'Email, kata sandi, atau kode autentikator salah.';
    if (low.includes('license already revoked') || code === 'already_revoked') return 'Lisensi ini sudah dicabut (void) sebelumnya.';
    if (low.includes('customer is inactive') || code === 'customer_inactive') return 'Pelanggan sedang nonaktif. Aktifkan kembali pelanggan terlebih dahulu.';
    if (low.includes('cannot deactivate your own')) return 'Anda tidak dapat menonaktifkan akun operator Anda sendiri.';
    if (low.includes('last owner') || low.includes('last active owner') || code === 'last_owner') return 'Ini pemilik aktif terakhir. Jadikan operator lain sebagai pemilik terlebih dahulu.';
    if (low.includes('operator email already exists') || code === 'duplicate') return 'Email operator sudah terdaftar.';
    if (low.includes('2fa totp is mandatory')) return 'Autentikasi dua faktor (TOTP) wajib aktif untuk peran owner dan operator.';
    if (low.includes('setup code') || low.includes('invalid setup')) return 'Kode penyiapan tidak valid atau sudah digunakan.';
    if (low.includes('passphrase')) return 'Frasa sandi pemulihan tidak memenuhi syarat atau tidak cocok.';
    if (code === 'trial_not_allowed' || low.includes('trial')) return 'Trial hanya untuk instalasi tanpa lisensi dan hanya sekali per instalasi.';
    if (code === 'unauthenticated') return 'Autentikasi gagal atau sesi telah berakhir. Periksa kembali kredensial lalu coba lagi.';
    if (code === 'forbidden') return 'Anda tidak memiliki izin untuk melakukan tindakan ini.';
    if (code === 'not_found') return 'Data yang diminta tidak ditemukan.';
    if (code === 'code_used') return 'Kode sudah pernah digunakan.';
    if (code === 'code_expired') return 'Kode sudah kedaluwarsa.';
    if (code === 'code_revoked') return 'Kode sudah dicabut.';
    if (code === 'customer_mismatch') return 'Instalasi terdaftar pada pelanggan yang berbeda.';
    if (code === 'key_mismatch') return 'Kunci identitas instalasi tidak cocok. Pemilik perlu melakukan Rekey.';
    if (code === 'rekey_required') return 'Instalasi sudah terdaftar dengan kunci atau pelanggan berbeda. Pemilik perlu melakukan Rekey terlebih dahulu.';
    if (code === 'totp_required') return 'Kode autentikator (TOTP) wajib diisi.';
    if (code === 'rate_limited' || code === 'too_many_requests' || status === 429) return 'Terlalu banyak percobaan. Tunggu sebentar lalu coba lagi.';
    if (code === 'setup_required') return 'Penyiapan awal License Server belum selesai.';
    if (code === 'setup_complete') return 'Penyiapan awal License Server sudah selesai.';
    if (code === 'invalid_code') return 'Kode penyiapan atau kode autentikator tidak valid.';
    if (code === 'payload_too_large' || status === 413) return 'Ukuran berkas melebihi batas maksimal.';
    if (code === 'release_yanked') return 'Rilis sudah di-yank dan tidak dapat diunduh.';
    if (code === 'not_ready' || status === 503) return 'Layanan sedang belum siap. Coba beberapa saat lagi.';
    if (code === 'conflict' || code === 'invalid_operation' || status === 409) return 'Terjadi konflik status data. Muat ulang halaman lalu coba lagi.';
    if (code === 'invalid_request' || status === 400 || status === 422) return 'Permintaan tidak valid. Periksa kembali data yang dimasukkan.';
    if (status === 401) return 'Sesi berakhir atau kredensial tidak valid.';
    if (status === 403) return 'Akses ditolak untuk tindakan ini.';
    if (status === 404) return 'Data tidak ditemukan.';
    if (status >= 500) return 'Terjadi kesalahan pada server.';
    return 'Permintaan gagal diproses.';
  }

  async function api(method, path, body) {
    const opts = {
      method,
      credentials: 'include',
      headers: { Accept: 'application/json' }
    };
    if (body instanceof FormData) {
      opts.body = body;
    } else if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(path, opts);
    if (res.status === 204) return { ok: true, status: 204, data: null };
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      const rawMsg = data.reason || data.message || '';
      const err = new Error(translateLsError(res.status, data.status || '', rawMsg));
      err.status = res.status;
      err.code = data.status || '';
      err.rawReason = rawMsg;
      err.data = data;
      throw err;
    }
    return { ok: true, status: res.status, data };
  }

  function triggerDownload(filename, jsonObj) {
    const blob = new Blob([JSON.stringify(jsonObj, null, 2) + '\n'], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  function fmtDate(iso) {
    if (!iso) return '—';
    return new Date(iso).toLocaleString();
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  // Offline QR for authenticator enrollment. qrcode.js is vendored under ui/vendor and
  // embedded in the binary, so nothing is fetched from the network (on-prem servers may
  // have no internet). typeNumber 0 auto-fits; 'M' tolerates a dirty screen or print.
  // Only the otpauth URI is encoded here, never logged.
  function renderQr(container, text) {
    if (!container) return;
    clearEl(container);
    container.classList.add('hidden');
    if (!text) return;
    try {
      const qr = qrcode(0, 'M');
      qr.addData(text);
      qr.make();
      const svg = document.createElement('div');
      // margin 4 modules = the quiet zone the spec requires for scanners to lock on.
      svg.innerHTML = qr.createSvgTag({ cellSize: 4, margin: 4, scalable: true, alt: 'QR 2FA' });
      container.appendChild(svg.firstChild);
      container.classList.remove('hidden');
    } catch (e) {
      // Too long to encode: the manual key below stays usable, so fail quietly.
      container.classList.add('hidden');
    }
  }

  function cell(text, cls) {
    const td = document.createElement('td');
    if (cls) td.className = cls;
    td.textContent = text;
    return td;
  }

  function pill(text, cls) {
    const s = document.createElement('span');
    s.className = 'pill ' + (cls || '');
    s.textContent = text;
    return s;
  }

  const DELIVERY_LABELS = {
    belum_terbit: ['Belum terbit', ''],
    terbit_belum_diambil: ['Terbit belum diambil MDM', 'warn'],
    terpasang: ['Terpasang di MDM', 'ok'],
    dicabut: ['Dicabut', 'bad'],
    kedaluwarsa: ['Kedaluwarsa', 'bad']
  };

  function deliveryPill(inst) {
    const d = DELIVERY_LABELS[inst && inst.delivery_state] || DELIVERY_LABELS.belum_terbit;
    return pill(d[0], d[1]);
  }

  function renderCustomers() {
    const tbody = $('customers-table').querySelector('tbody');
    clearEl(tbody);
    const q = ($('customer-search').value || '').trim().toLowerCase();
    let shown = 0;
    for (const c of state.customers) {
      if (q && ![c.name, c.contact_name, c.contact_email, c.notes].join(' ').toLowerCase().includes(q)) continue;
      shown++;
      const tr = document.createElement('tr');
      tr.className = 'clickable-row';
      tr.onclick = () => navigate('customer/' + c.id);
      const tdName = document.createElement('td');
      const strong = document.createElement('strong');
      strong.textContent = c.name;
      tdName.appendChild(strong);
      if (c.notes) {
        const sub = document.createElement('div');
        sub.className = 'muted';
        sub.textContent = c.notes;
        tdName.appendChild(sub);
      }
      tr.appendChild(tdName);
      tr.appendChild(cell([c.contact_name, c.contact_email].filter(Boolean).join(' · ') || '—'));
      tr.appendChild(cell(String(c.installation_count || 0)));
      const active = state.installations.filter((i) => i.customer_id === c.id && isLive(i)).length;
      tr.appendChild(cell(String(active)));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(c.active ? 'Aktif' : 'Nonaktif', c.active ? 'ok' : 'bad'));
      tr.appendChild(tdSt);
      tbody.appendChild(tr);
    }
    $('customers-nomatch').classList.toggle('hidden', !(q && state.customers.length && !shown));

    for (const selId of ['code-customer', 'offline-customer', 'rekey-customer', 'reg-code-customer']) {
      const sel = $(selId);
      const prev = sel.value;
      clearEl(sel);
      for (const c of state.customers.filter((customer) => customer.active)) {
        const opt = document.createElement('option');
        opt.value = c.id;
        opt.textContent = c.name;
        sel.appendChild(opt);
      }
      if (prev && [...sel.options].some((o) => o.value === prev)) sel.value = prev;
    }
  }

  function openPin(inst) {
    $('pin-inst-id').value = inst.id;
    $('pin-inst-label').textContent = instLabel(inst.name, inst.id) + ' (' + (inst.customer_name || '') + ')';
    $('pin-version').value = inst.pinned_version || '';
    $('pin-inst-meta').textContent =
      `Server aktif: ${inst.server_version || '—'} | Pin: ${inst.pinned_version ? 'v' + inst.pinned_version : 'tidak di-pin'} | ` +
      `Update terakhir: ${inst.last_update_status || '—'}${inst.last_update_version ? ' v' + inst.last_update_version : ''}${inst.last_update_at ? ' (' + fmtDate(inst.last_update_at) + ')' : ''}`;
    $('pin-panel').classList.remove('hidden');
  }

  function openRekey(inst) {
    $('rekey-inst-id').value = inst.id;
    $('rekey-inst-label').textContent = instLabel(inst.name, inst.id) + ' (' + (inst.customer_name || '') + ')';
    $('rekey-customer').value = inst.customer_id || '';
    $('rekey-req-file').value = '';
    $('rekey-req-json').value = '';
    $('rekey-public-key').value = inst.public_key || '';
    $('rekey-fingerprint').value = inst.key_fingerprint || '';
    $('rekey-reason').value = '';
    $('rekey-password').value = '';
    $('rekey-totp').value = '';
    $('rekey-panel').classList.remove('hidden');
  }

  function renderInstActions(inst) {
    const host = $('inst-actions');
    if (!host) return;
    clearEl(host);
    const mk = (text, cls, fn) => { const b = el('button', 'btn small ' + cls, text); b.type = 'button'; b.onclick = fn; host.appendChild(b); };
    mk('Pin versi', '', () => openPin(inst));
    if (inst.duplicate_warning) {
      mk('Hapus peringatan identitas ganda', '', async () => {
        try { await api('POST', '/v1/installations/' + inst.id + '/clear-warning', {}); await loadAll(); } catch (e) { showAlert(e.message, true); }
      });
    }
    if (state.operator && state.operator.role === 'owner') mk('Rekey identitas…', '', () => openRekey(inst));
  }

  const CONNECTION_LABELS = {
    connected: ['Terhubung', 'ok'],
    disconnected: ['Terputus', 'warn'],
    never_connected: ['Belum Pernah Check-in', '']
  };

  function connectionStateLabel(inst) {
    const key = (inst && inst.connection_state) || 'never_connected';
    return CONNECTION_LABELS[key] || ['Terputus', 'warn'];
  }

  // Customer -> server drill-down: one table of the customer's installations with the shared
  // delivery vocabulary. A silent server is "Terputus", never dead.
  function renderInstallationsByCustomer() {
    const host = $('installations-by-customer');
    if (!host) return;
    clearEl(host);
    const cid = state.customerFilter;
    const insts = state.installations.filter((i) => !cid || i.customer_id === cid);
    if (!insts.length) {
      host.appendChild(el('p', 'empty-state', state.customers.length ? 'Belum ada instalasi untuk pelanggan ini. Buat kode registrasi di tab Kode, lalu masukkan di MDM pelanggan.' : 'Belum ada pelanggan terdaftar.'));
      return;
    }
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    const group = el('section', 'customer-group');
    const tableWrap = el('div', 'table-wrap');
    const table = el('table');
    const thead = el('thead');
    const hr = el('tr');
    for (const label of ['Instalasi', 'Lisensi saat ini', 'Status penyaluran', 'Check-in terakhir', '']) hr.appendChild(cell(label));
    thead.appendChild(hr);
    table.appendChild(thead);
    const tbody = el('tbody');
    for (const inst of insts) {
      const tr = el('tr', 'clickable-row');
      tr.onclick = () => selectInstallation(inst.id);
      const tdName = el('td');
      tdName.appendChild(el('strong', '', instLabel(inst.name, inst.id)));
      tdName.appendChild(el('div', 'muted mono', shortId(inst.id) + (inst.server_version ? ' · MDM ' + inst.server_version : '')));
      tr.appendChild(tdName);

      const l = inst.latest_license;
      const tdLic = el('td');
      if (l) {
        tdLic.appendChild(el('div', '', `${cap(l.edition)} · ${l.seats} seat`));
        tdLic.appendChild(el('div', 'muted', l.revoked_at ? 'dicabut ' + fmtDay(l.revoked_at) : l.expires_at ? 'berakhir ' + fmtDay(l.expires_at) : 'permanen'));
      } else {
        tdLic.textContent = '—';
      }
      tr.appendChild(tdLic);

      const tdDel = el('td');
      if (l && licExpired(l) && !l.revoked_at) tdDel.appendChild(pill('Kedaluwarsa', ''));
      else tdDel.appendChild(deliveryPill(inst));
      tr.appendChild(tdDel);

      const tdChk = el('td');
      tdChk.appendChild(el('div', '', inst.last_checkin_at ? fmtDayTime(inst.last_checkin_at) + ' · ' + relTime(inst.last_checkin_at) : '—'));
      const conn = connectionStateLabel(inst);
      const sub = el('div', 'muted');
      sub.appendChild(pill(conn[0], conn[1]));
      if (inst.delivery_state === 'terbit_belum_diambil') sub.appendChild(el('span', 'muted', ' lisensi menunggu diambil'));
      tdChk.appendChild(sub);
      tr.appendChild(tdChk);

      const tdAct = el('td', 'row-actions end');
      if (canWrite) {
        const hasLic = l && !l.revoked_at;
        const b = el('button', 'btn small', hasLic ? 'Perpanjang' : 'Terbitkan');
        b.type = 'button';
        b.onclick = (ev) => { ev.stopPropagation(); openWizard({ customerId: inst.customer_id, instId: inst.id, kind: hasLic ? 'renew' : 'new' }); };
        tdAct.appendChild(b);
        if (hasLic) {
          const v = el('button', 'btn small danger', 'Void');
          v.type = 'button';
          v.onclick = (ev) => { ev.stopPropagation(); openVoidDialog(l, inst); };
          tdAct.appendChild(v);
        }
        const r = el('button', 'btn small link-btn', 'Riwayat');
        r.type = 'button';
        r.onclick = (ev) => { ev.stopPropagation(); state.licInst = inst.id; showCTab('licenses'); };
        tdAct.appendChild(r);
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
    table.appendChild(tbody);
    tableWrap.appendChild(table);
    group.appendChild(tableWrap);
    host.appendChild(group);
  }

  function selectInstallation(id) {
    const inst = state.installations.find((i) => i.id === id) || null;
    state.selectedInstallation = inst;
    state.selectedInstallationActivity = [];
    state.selectedInstallationTasks = [];
    state.installActivityStatus = inst ? 'loading' : '';
    state.installTasksStatus = inst ? 'loading' : '';
    renderInstallationDetail();
    if (!inst) return;
    api('GET', '/v1/installations/' + encodeURIComponent(inst.id) + '/tasks')
      .then((res) => {
        if (state.selectedInstallation !== inst) return;
        state.selectedInstallationTasks = (res.data && res.data.tasks) || [];
        state.installTasksStatus = 'ready';
        renderInstallationDetail();
      })
      .catch(() => {
        if (state.selectedInstallation !== inst) return;
        state.installTasksStatus = 'error';
        state.selectedInstallationTasks = [];
        renderInstallationDetail();
      });
    // The activity read is customer-scoped on the server; send the id from the selected row.
    api('GET', '/v1/installations/' + encodeURIComponent(inst.id) + '/activity?customer_id=' + encodeURIComponent(inst.customer_id) + '&limit=50')
      .then((res) => {
        if (state.selectedInstallation !== inst) return;
        state.selectedInstallationActivity = (res.data && res.data.activity) || [];
        state.installActivityStatus = 'ready';
        renderInstallationDetail();
      })
      .catch((e) => {
        if (state.selectedInstallation !== inst) return;
        state.installActivityStatus = 'error';
        state.selectedInstallationActivity = [];
        renderInstallationDetail();
        showAlert(e.message, true);
      });
  }

  function switchInstallTab(tab) {
    state.selectedInstallTab = tab;
    renderInstallationDetail();
  }

  function renderSnapshotDiff(oldState, newState) {
    const wrap = document.createElement('div');
    wrap.className = 'diff-cell';
    const keys = ['server_version', 'seats_used', 'license_state', 'last_update_status', 'last_backup_status'];
    let any = false;
    for (const key of keys) {
      const before = oldState ? oldState[key] : undefined;
      const after = newState ? newState[key] : undefined;
      if ((before === undefined || before === '') && (after === undefined || after === '')) continue;
      any = true;
      const line = document.createElement('div');
      line.textContent = key.replace(/_/g, ' ') + ': ' + (before === undefined || before === '' ? '—' : before) + ' → ' + (after === undefined || after === '' ? '—' : after);
      wrap.appendChild(line);
    }
    if (!any) wrap.textContent = '—';
    return wrap;
  }

  function renderInstallationDetail() {
    const inst = state.selectedInstallation;
    const panel = $('installation-detail');
    if (!panel) return;
    panel.classList.toggle('hidden', !inst);
    if (!inst) return;
    $('installation-detail-label').textContent = instLabel(inst.name, inst.id) + ' (' + (inst.customer_name || inst.customer_id) + ')';
    renderInstActions(inst);
    for (const tab of ['summary', 'activity', 'license', 'tasks']) {
      $('inst-panel-' + tab).classList.toggle('hidden', tab !== state.selectedInstallTab);
      $('inst-tab-' + tab).classList.toggle('active', tab === state.selectedInstallTab);
    }

    const meta = $('inst-summary-meta');
    clearEl(meta);
    const conn = connectionStateLabel(inst);
    const lines = [
      ['Server', inst.server_version || '—'],
      ['Agent', inst.agent_version || '—'],
      ['Status koneksi', conn[0]],
      ['Terakhir terlihat', fmtDate(inst.last_checkin_at)],
      ['Lisensi', inst.latest_license ? inst.latest_license.edition + ' (' + inst.latest_license.seats + ')' : 'Belum ada'],
      ['Seat terpakai', String(inst.seats_used || 0) + '/' + String(inst.device_count || 0)],
      ['Registrasi terakhir', inst.last_registration_at ? fmtDate(inst.last_registration_at) + (inst.last_registration_status ? ' · ' + inst.last_registration_status : '') : '—']
    ];
    for (const [label, value] of lines) {
      const row = document.createElement('div');
      row.textContent = label + ': ' + value;
      meta.appendChild(row);
    }
    meta.appendChild(pill(conn[0], conn[1]));

    const health = $('inst-summary-health');
    clearEl(health);
    if (inst.last_health) {
      const h = inst.last_health;
      const rows = [
        ['Database', h.database_ok ? 'OK' : 'Bermasalah'],
        ['Disk bebas', h.disk_free_bytes ? String(h.disk_free_bytes) + ' byte' : '—'],
        ['Sertifikat', h.certificates_ok ? 'OK' : 'Bermasalah'],
        ['Updater', h.updater_reachable ? 'Terjangkau' : 'Tidak terjangkau'],
        ['Backup terakhir', (h.last_backup_status || '—') + (h.last_backup_at ? ' · ' + fmtDate(h.last_backup_at) : '') + (h.last_backup_size_bytes ? ' · ' + String(h.last_backup_size_bytes) + ' byte' : '')]
      ];
      for (const [label, value] of rows) {
        const row = document.createElement('div');
        row.textContent = label + ': ' + value;
        health.appendChild(row);
      }
    } else {
      health.textContent = 'Belum ada laporan kesehatan. Server belum pernah check-in dengan metadata kesehatan.';
    }

    const tbody = $('inst-activity-table').querySelector('tbody');
    clearEl(tbody);
    const empty = $('inst-activity-empty');
    for (const act of state.selectedInstallationActivity) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(act.occurred_at)));
      tr.appendChild(cell(act.kind));
      tr.appendChild(cell(act.summary || '—'));
      const tdOld = document.createElement('td');
      const tdNew = document.createElement('td');
      let oldState = null;
      let newState = null;
      try { oldState = JSON.parse(act.old_state || '{}'); } catch { oldState = null; }
      try { newState = JSON.parse(act.new_state || '{}'); } catch { newState = null; }
      tdOld.appendChild(renderSnapshotDiff(oldState, null));
      tdNew.appendChild(renderSnapshotDiff(null, newState));
      tr.appendChild(tdOld);
      tr.appendChild(tdNew);
      tbody.appendChild(tr);
    }
    if (state.installActivityStatus === 'loading') empty.textContent = 'Memuat aktivitas…';
    else empty.textContent = 'Belum ada aktivitas tercatat untuk server ini.';
    empty.classList.toggle('hidden', Boolean(state.selectedInstallationActivity.length) || state.installActivityStatus === 'loading');

    const lic = $('inst-license-summary');
    clearEl(lic);
    if (inst.latest_license) {
      const l = inst.latest_license;
      const rows = [
        ['Edisi', l.edition],
        ['Seat', String(l.seats)],
        ['Jangka', l.term],
        ['Berakhir', fmtDate(l.expires_at)],
        ['Dicabut', l.revoked_at ? fmtDate(l.revoked_at) + (l.revoked_reason ? ' · ' + l.revoked_reason : '') : 'Tidak']
      ];
      for (const [label, value] of rows) {
        const row = document.createElement('div');
        row.textContent = label + ': ' + (value || '—');
        lic.appendChild(row);
      }
      if (canIssue() && !l.revoked_at) {
        const row = document.createElement('div');
        row.className = 'mt-sm';
        const btn = el('button', 'btn small danger', 'Void lisensi…');
        btn.type = 'button';
        btn.onclick = () => openVoidDialog(l, inst);
        row.appendChild(btn);
        lic.appendChild(row);
      }
    } else {
      lic.textContent = 'Belum ada lisensi diterbitkan untuk server ini.';
    }

    // Tasks tab: real queue rows, read-only. Execution happens on the MDM after its own
    // admin approves; this console never offers a run button.
    renderInstallationTasks();
  }

  // TASK_ACTIONS is the closed set this build can propose. backup_local and upgrade_official
  // are deliberately absent: their executors do not exist yet, so offering them would let an
  // operator queue work nothing can run.
  const TASK_ACTIONS = {
    refresh_status: { label: 'Refresh status', mutating: false },
    sync_license: { label: 'Sinkron lisensi', mutating: true }
  };

  // canCancelTask mirrors the server rule: only before a terminal state.
  const TASK_CANCELLABLE = ['pending_delivery', 'delivered', 'pending_customer_approval', 'approved'];

  function canCancelTask(t) {
    return Boolean(t && TASK_CANCELLABLE.includes(t.status));
  }

  function taskStatusLabel(status) {
    const labels = {
      pending_delivery: ['Menunggu pengiriman', ''],
      delivered: ['Terkirim ke MDM', ''],
      pending_customer_approval: ['Menunggu persetujuan pelanggan', 'warn'],
      approved: ['Disetujui', 'ok'],
      executing: ['Sedang dijalankan', 'warn'],
      succeeded: ['Selesai', 'ok'],
      failed: ['Gagal', 'bad'],
      rejected: ['Ditolak', 'bad'],
      expired: ['Kedaluwarsa', 'warn'],
      cancelled: ['Dibatalkan', 'bad'],
      manual_check_required: ['Perlu pemeriksaan manual', 'warn'],
      manual_recovery_required: ['Perlu pemulihan manual', 'bad']
    };
    return labels[status] || [status, ''];
  }

  // taskBackupRef reads the pre-upgrade backup the MDM reported, if any. Only a basename is
  // ever displayed; a path would be dropped rather than shown.
  function taskBackupRef(t) {
    let meta = t && t.result_meta;
    if (typeof meta === 'string') {
      try { meta = JSON.parse(meta); } catch { return ''; }
    }
    const ref = meta && typeof meta.backup_ref === 'string' ? meta.backup_ref : '';
    if (!ref || ref.includes('/') || ref.includes('\\')) return '';
    return ref;
  }

  function taskWindowValid() {
    const start = $('inst-task-window-start').value;
    const end = $('inst-task-window-end').value;
    if (!start && !end) return true;
    if (!start || !end) return false;
    return new Date(end) > new Date(start);
  }

  function renderInstallationTasks() {
    const host = $('inst-tasks-placeholder');
    if (!host) return;
    clearEl(host);
    const history = $('inst-tasks-history');
    const tbody = $('inst-tasks-table').querySelector('tbody');
    clearEl(tbody);

    if (state.installTasksStatus === 'loading') {
      host.textContent = 'Memuat tugas…';
      host.classList.remove('hidden');
      history.classList.add('hidden');
      return;
    }
    if (state.installTasksStatus === 'error') {
      host.textContent = 'Tugas gagal dimuat.';
      host.classList.remove('hidden');
      history.classList.add('hidden');
      return;
    }
    const tasks = state.selectedInstallationTasks || [];
    host.classList.toggle('hidden', tasks.length > 0);
    history.classList.toggle('hidden', tasks.length === 0);
    if (!tasks.length) {
      host.textContent = 'Belum ada tugas.';
      return;
    }
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const t of tasks) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(t.action_type, 'mono'));
      const [label, tone] = taskStatusLabel(t.status);
      const tdStatus = document.createElement('td');
      tdStatus.appendChild(pill(label, tone));
      // A recovery/check state also names the pre-upgrade backup when the MDM reported one.
      // It is read-only metadata for the runbook: there is deliberately no downgrade control.
      const backupRef = taskBackupRef(t);
      if (backupRef && (t.status === 'manual_recovery_required' || t.status === 'manual_check_required')) {
        const note = document.createElement('div');
        note.className = 'muted small';
        note.textContent = 'Backup pra-upgrade: ' + backupRef;
        tdStatus.appendChild(note);
      }
      tr.appendChild(tdStatus);
      tr.appendChild(cell(fmtDate(t.proposed_at)));
      tr.appendChild(cell(fmtDate(t.expires_at)));
      const tdAct = document.createElement('td');
      if (canWrite && canCancelTask(t)) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small danger';
        b.textContent = 'Batalkan';
        b.onclick = async () => {
          try {
            await api('POST', '/v1/installations/' + encodeURIComponent(t.installation_id) + '/tasks/' + encodeURIComponent(t.id) + '/cancel', {});
            await refreshSelectedTasks();
            showAlert('Tugas dibatalkan.', false);
          } catch (e) {
            showAlert(e.message, true);
          }
        };
        tdAct.appendChild(b);
      } else {
        tdAct.textContent = '—';
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  function refreshSelectedTasks() {
    const inst = state.selectedInstallation;
    if (!inst) return Promise.resolve();
    return api('GET', '/v1/installations/' + encodeURIComponent(inst.id) + '/tasks').then((res) => {
      if (state.selectedInstallation !== inst) return;
      state.selectedInstallationTasks = (res.data && res.data.tasks) || [];
      state.installTasksStatus = 'ready';
      renderInstallationDetail();
    });
  }

  async function proposeInstallationTask(ev) {
    ev.preventDefault();
    const inst = state.selectedInstallation;
    if (!inst) return;
    if (state.installTasksStatus === 'loading') return;
    if (!['owner', 'operator'].includes(state.operator?.role)) return;
    const action = $('inst-task-action').value;
    if (!TASK_ACTIONS[action]) return;
    const minutes = Number($('inst-task-expires').value);
    if (!Number.isInteger(minutes) || minutes < 1 || minutes > 1440) {
      showAlert('Masa berlaku tugas harus 1–1440 menit.', true);
      return;
    }
    if (!taskWindowValid()) {
      showAlert('Isi awal dan akhir jendela perawatan, atau kosongkan keduanya; akhir harus setelah awal.', true);
      return;
    }
    const body = { action_type: action, expires_in_minutes: minutes };
    if (action === 'sync_license') {
      const seats = Number($('inst-task-seats').value);
      const months = Number($('inst-task-months').value);
      if (!Number.isInteger(seats) || seats < 1 || seats > 1000000 || !Number.isInteger(months) || months < 1 || months > 120) {
        showAlert('Seat harus 1–1000000 dan bulan 1–120.', true);
        return;
      }
      body.params = {
        seats: seats,
        edition: $('inst-task-edition').value,
        term: $('inst-task-term').value,
        months: months
      };
    }
    const start = $('inst-task-window-start').value;
    const end = $('inst-task-window-end').value;
    if (start && end) {
      body.window_start = new Date(start).toISOString();
      body.window_end = new Date(end).toISOString();
    }
    clearAlert();
    try {
      await api('POST', '/v1/installations/' + encodeURIComponent(inst.id) + '/tasks', body);
      showAlert('Tugas diusulkan.', false);
      await refreshSelectedTasks();
    } catch (e) {
      showAlert(e.message, true);
    }
  }

  function syncTaskActionFields() {
    const action = $('inst-task-action').value;
    $('inst-task-sync-params').classList.toggle('hidden', action !== 'sync_license');
    $('inst-tasks-propose-warning').classList.toggle('hidden', action !== 'sync_license');
  }

  function renderCodes() {
    const tbody = $('codes-table').querySelector('tbody');
    clearEl(tbody);
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const ac of state.codes) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(ac.code_prefix + '…'));
      tr.appendChild(cell((ac.customer_name || ac.customer_id) + (ac.label ? ' · ' + ac.label : '')));
      tr.appendChild(cell(`${ac.edition} · ${ac.seats} seat · ${ac.term}`));
      const tdSt = document.createElement('td');
      if (ac.used_at) tdSt.appendChild(pill('Terpakai', 'ok'));
      else if (ac.revoked_at) tdSt.appendChild(pill('Dicabut', 'bad'));
      else if (new Date(ac.expires_at) < new Date()) tdSt.appendChild(pill('Kedaluwarsa', 'warn'));
      else tdSt.appendChild(pill('Tersedia', 'ok'));
      tr.appendChild(tdSt);

      const tdAct = document.createElement('td');
      if (canWrite && !ac.used_at && !ac.revoked_at) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small danger';
        b.textContent = 'Cabut';
        b.onclick = async () => {
          try {
            await api('POST', '/v1/activation-codes/' + ac.id + '/revoke', {});
            await loadAll();
          } catch (e) {
            showAlert(e.message, true);
          }
        };
        tdAct.appendChild(b);
      } else {
        tdAct.textContent = '—';
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  function registrationCodeStatus(rc) {
    if (rc.revoked_at) return ['Dicabut', 'bad'];
    if (rc.used_at) return ['Terpakai', 'ok'];
    if (new Date(rc.expires_at) < new Date()) return ['Kedaluwarsa', 'warn'];
    return ['Aktif', 'ok'];
  }

  // The history shows only the record label derived from the public id. It must never render
  // a fragment of the one-time code, so the label is whatever the API returned as code_prefix
  // (server-derived from the record id) and never raw code characters.
  function renderRegistrationCodes() {
    const tbody = $('reg-codes-table').querySelector('tbody');
    clearEl(tbody);
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const rc of state.registrationCodes) {
      if (state.customerFilter && rc.customer_id !== state.customerFilter) continue;
      const tr = document.createElement('tr');
      tr.appendChild(cell(rc.code_prefix || rc.id.slice(0, 8), 'mono'));
      tr.appendChild(cell((rc.customer_name || rc.customer_id) + (rc.label ? ' · ' + rc.label : '')));
      tr.appendChild(cell(new Date(rc.expires_at).toLocaleString()));
      const [label, tone] = registrationCodeStatus(rc);
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(label, tone));
      tr.appendChild(tdSt);

      const tdAct = document.createElement('td');
      if (canWrite && !rc.used_at && !rc.revoked_at && registrationCodeStatus(rc)[0] === 'Aktif') {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small danger';
        b.textContent = 'Cabut';
        b.onclick = async () => {
          try {
            await api('POST', '/v1/registration-codes/' + rc.id + '/revoke', {});
            await loadAll();
          } catch (e) {
            showAlert(e.message, true);
          }
        };
        tdAct.appendChild(b);
      } else {
        tdAct.textContent = '—';
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  function renderAuthorityFingerprint() {
    const el = $('authority-fingerprint-value');
    if (el) el.textContent = state.authorityFingerprint || '—';
    const secEl = $('keys-authority-fingerprint');
    if (secEl) secEl.textContent = state.authorityFingerprint || '—';
  }

  function renderKeys() {
    $('stale-pack-banner').classList.toggle('hidden', !state.recoveryPackStale);
    const activeKey = (state.keys || []).find((k) => k.active);
    if ($('topbar-key-chip')) $('topbar-key-chip').textContent = activeKey ? ('Key: ' + activeKey.key_id) : 'Key: —';
    if ($('keys-embedded-snippet')) {
      $('keys-embedded-snippet').textContent = state.embeddedLicenseKeys || '—';
    }
    const isOwner = state.operator && state.operator.role === 'owner';
    if ($('keys-owner-controls')) $('keys-owner-controls').classList.toggle('hidden', !isOwner);
    const tbody = $('keys-table').querySelector('tbody');
    clearEl(tbody);
    for (const k of state.keys) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(k.key_id, 'mono'));
      tr.appendChild(cell(k.public_key, 'mono'));
      const tdSt = document.createElement('td');
      const st = k.state || (k.active ? 'active' : 'retired');
      const stLabel = st === 'active' ? 'Aktif' : st === 'staged' ? 'Staged' : st === 'revoked' ? 'Dicabut Permanen' : 'Retired';
      const stTone = st === 'active' ? 'ok' : st === 'staged' ? 'warn' : st === 'revoked' ? 'bad' : '';
      tdSt.appendChild(pill(stLabel, stTone));
      tr.appendChild(tdSt);
      tr.appendChild(cell(k.min_mdm_version || '—', 'mono'));
      tr.appendChild(cell(fmtDate(k.created_at), 'mono'));
      const tdAct = document.createElement('td');
      const actWrap = document.createElement('div');
      actWrap.className = 'row-actions';
      const bReady = document.createElement('button');
      bReady.type = 'button';
      bReady.className = 'btn small';
      bReady.textContent = 'Kesiapan';
      bReady.onclick = () => checkKeyReadiness(k.key_id);
      actWrap.appendChild(bReady);
      if (isOwner && (st === 'staged' || st === 'retired')) {
        const bAct = document.createElement('button');
        bAct.type = 'button';
        bAct.className = 'btn small primary';
        bAct.textContent = 'Aktifkan';
        bAct.onclick = () => openKeyAction(k.key_id, 'activate');
        actWrap.appendChild(bAct);
      }
      if (isOwner && st === 'staged') {
        const bRet = document.createElement('button');
        bRet.type = 'button';
        bRet.className = 'btn small';
        bRet.textContent = 'Pensiunkan';
        bRet.onclick = () => openKeyAction(k.key_id, 'retire');
        actWrap.appendChild(bRet);
      }
      if (isOwner && (st === 'staged' || st === 'retired')) {
        const bRev = document.createElement('button');
        bRev.type = 'button';
        bRev.className = 'btn small danger';
        bRev.textContent = 'Cabut';
        bRev.onclick = () => openKeyAction(k.key_id, 'revoke');
        actWrap.appendChild(bRev);
      }
      tdAct.appendChild(actWrap);
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  async function checkKeyReadiness(keyID) {
    clearAlert();
    try {
      const res = await api('GET', '/v1/authority-keys/' + encodeURIComponent(keyID) + '/readiness');
      renderKeyReadiness(res.data);
    } catch (e) {
      showAlert(e.message, true);
    }
  }

  function renderKeyReadiness(data) {
    if (!data) return;
    $('key-readiness-empty').classList.add('hidden');
    $('key-readiness-panel').classList.remove('hidden');
    $('key-readiness-title').textContent = `Kesiapan Kunci ${data.key_id || 'Baru'} (${data.ready_to_activate ? 'Siap' : 'Belum Siap'})`;
    const c = data.counts || {};
    $('key-readiness-counts').textContent =
      `Total dievaluasi: ${c.total_evaluated || 0} · Siap: ${c.ready || 0} · Belum percaya: ${c.not_trusted || 0} · N-1/Stale: ${c.n_minus_1_or_stale || 0} · Offline: ${c.offline_unverified || 0}`;
    const wrap = $('key-readiness-blockers');
    clearEl(wrap);
    if (!data.blockers || data.blockers.length === 0) {
      const p = document.createElement('p');
      p.className = 'muted';
      p.textContent = 'Semua instalasi aktif siap mengaktifkan kunci ini.';
      wrap.appendChild(p);
      return;
    }
    const tbl = document.createElement('table');
    const thead = document.createElement('thead');
    const htr = document.createElement('tr');
    for (const h of ['Instalasi', 'Bucket', 'Alasan']) {
      const th = document.createElement('th');
      th.textContent = h;
      htr.appendChild(th);
    }
    thead.appendChild(htr);
    tbl.appendChild(thead);
    const tb = document.createElement('tbody');
    for (const b of data.blockers) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(b.name || b.id));
      tr.appendChild(cell(b.bucket, 'mono'));
      tr.appendChild(cell(b.reason || '—'));
      tb.appendChild(tr);
    }
    tbl.appendChild(tb);
    wrap.appendChild(tbl);
  }

  async function openKeyAction(keyID, action) {
    $('key-action-id').value = keyID;
    $('key-action-type').value = action;
    $('key-action-password').value = '';
    $('key-action-totp').value = '';
    $('key-action-force').checked = false;
    $('key-action-reason').value = '';
    const labels = {
      activate: `Aktifkan Kunci ${keyID}`,
      retire: `Pensiunkan Kunci ${keyID}`,
      revoke: `Cabut Permanen Kunci ${keyID} (Irreversible)`,
      rotate: 'Rotasi Langsung ke Kunci Baru (Step-Up & Readiness Gate)'
    };
    $('key-action-summary').textContent = labels[action] || action;
    $('key-force-wrap').classList.toggle('hidden', action === 'retire');
    $('key-action-form').classList.remove('hidden');
    if (action === 'activate') {
      await checkKeyReadiness(keyID);
    }
  }

  function renderOperators() {
    if (!state.operator || state.operator.role !== 'owner') return;
    const tbody = $('operators-table').querySelector('tbody');
    clearEl(tbody);
    for (const op of state.operators) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(op.email));
      tr.appendChild(cell(op.display_name));
      tr.appendChild(cell(op.role));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(op.active ? 'Aktif' : 'Nonaktif', op.active ? 'ok' : 'bad'));
      tr.appendChild(tdSt);

      const td2fa = document.createElement('td');
      if (op.totp_enabled) {
        td2fa.appendChild(pill('Aktif', 'ok'));
      } else if (op.role !== 'viewer') {
        td2fa.appendChild(pill('Wajib daftar 2FA saat login', 'warn'));
      } else {
        td2fa.appendChild(pill('Belum aktif', 'warn'));
      }
      tr.appendChild(td2fa);

      const tdAct = document.createElement('td');
      tdAct.className = 'row-actions';
      if (!op.totp_enabled) {
        const b2 = document.createElement('button');
        b2.type = 'button';
        b2.className = 'btn small primary';
        b2.textContent = 'Aktifkan 2FA';
        b2.onclick = async () => {
          clearAlert();
          try {
            const res = await api('POST', '/v1/operators/' + op.id + '/2fa/setup', {});
            state.pending2FASecret = res.data.totp_secret;
            $('op-2fa-id').value = op.id;
            $('op-2fa-email').textContent = op.email;
            $('op-2fa-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
            renderQr($('op-2fa-qr'), res.data.otpauth_uri);
            $('op-2fa-code').value = '';
            $('op-2fa-current-code').value = '';
            $('op-2fa-current-code').required = Boolean(state.operator && state.operator.totp_enabled);
            $('op-2fa-panel').classList.remove('hidden');
          } catch (e) {
            showAlert(e.message, true);
          }
        };
        tdAct.appendChild(b2);
      } else {
        if (op.role === 'viewer') {
          const b2 = document.createElement('button');
          b2.type = 'button';
          b2.className = 'btn small danger';
          b2.textContent = 'Nonaktifkan 2FA';
          b2.onclick = () => {
            openOperatorStepUp({
              id: op.id,
              action: 'disable_2fa',
              title: 'Nonaktifkan 2FA Viewer — ' + op.email,
              desc: 'Masukkan kata sandi dan kode Authenticator Anda untuk menonaktifkan 2FA akun viewer ini.',
              requireTotp: Boolean(state.operator && state.operator.totp_enabled)
            });
          };
          tdAct.appendChild(b2);
        }
        const bReset = document.createElement('button');
        bReset.type = 'button';
        bReset.className = 'btn small danger';
        bReset.textContent = 'Reset 2FA';
        bReset.onclick = () => {
          openOperatorStepUp({
            id: op.id,
            action: 'reset_2fa',
            title: 'Reset 2FA — ' + op.email,
            desc: 'Setelah 2FA direset, semua sesi ' + op.email + ' dicabut dan operator target harus mendaftarkan QR/secret 2FA baru saat login berikutnya.',
            requireTotp: Boolean(state.operator && state.operator.totp_enabled)
          });
        };
        tdAct.appendChild(bReset);
      }

      if (op.id !== state.operator.id) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small';
        b.textContent = op.active ? 'Nonaktifkan' : 'Aktifkan';
        b.onclick = async () => {
          clearAlert();
          if (op.role === 'owner') {
            openOperatorStepUp({
              id: op.id,
              action: 'toggle_active',
              nextActive: !op.active,
              title: (op.active ? 'Nonaktifkan Owner — ' : 'Aktifkan Owner — ') + op.email,
              desc: 'Perubahan status akun owner memerlukan verifikasi ulang kata sandi dan kode Authenticator Anda.',
              requireTotp: Boolean(state.operator && state.operator.totp_enabled)
            });
            return;
          }
          try {
            await api('PATCH', '/v1/operators/' + op.id, { active: !op.active });
            await loadAll();
          } catch (e) {
            showAlert(e.message, true);
          }
        };
        tdAct.appendChild(b);
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  function renderReleases() {
    const tbody = $('releases-table').querySelector('tbody');
    clearEl(tbody);
    const filter = $('releases-product-filter').value;
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    const bundleTargets = ['linux-amd64', 'linux-arm64', 'windows-x64', 'docker-amd64', 'docker-arm64'];
    for (const r of state.releases) {
      if (filter && r.product !== filter) continue;
      const effChan = r.effective_channel || r.channel;
      const tr = document.createElement('tr');
      const tdProd = document.createElement('td');
      const strong = document.createElement('strong');
      strong.textContent = r.product + ' v' + r.version;
      tdProd.appendChild(strong);
      if (r.release_notes) {
        const notes = document.createElement('div');
        notes.className = 'muted';
        notes.textContent = r.release_notes;
        tdProd.appendChild(notes);
      }
      tr.appendChild(tdProd);

      const tdChan = document.createElement('td');
      tdChan.appendChild(pill(effChan, effChan === 'stable' ? 'ok' : 'warn'));
      if (r.published_channel && r.published_channel !== r.channel) {
        const orig = document.createElement('div');
        orig.className = 'muted';
        orig.textContent = 'manifest: ' + r.channel;
        tdChan.appendChild(orig);
      }
      if (r.yanked_at) {
        const yPill = pill('YANKED', 'bad');
        tdChan.appendChild(yPill);
        const yWhy = document.createElement('div');
        yWhy.className = 'muted';
        yWhy.textContent = r.yanked_reason || 'Ditarik';
        tdChan.appendChild(yWhy);
      }
      if (r.min_from_version) {
        const mf = document.createElement('div');
        mf.className = 'muted';
        mf.textContent = 'min_from: ' + r.min_from_version;
        tdChan.appendChild(mf);
      }
      tr.appendChild(tdChan);

      const tdVer = document.createElement('td');
      tdVer.appendChild(pill(r.verified ? ('Terverifikasi Ed25519 (' + r.signer_key_id + ')') : 'Tidak terverifikasi', r.verified ? 'ok' : 'bad'));
      tr.appendChild(tdVer);

      const tdAnd = document.createElement('td');
      if (r.android_version_code > 0) {
        tdAnd.textContent = `code ${r.android_version_code} (${r.android_version_name || r.version})`;
        if (r.android_sig_checksum) {
          const sumEl = document.createElement('div');
          sumEl.className = 'muted';
          sumEl.textContent = 'sig: ' + r.android_sig_checksum.slice(0, 18) + '…';
          tdAnd.appendChild(sumEl);
        }
      } else {
        tdAnd.textContent = '—';
      }
      tr.appendChild(tdAnd);

      const tdArt = document.createElement('td');
      for (const a of (r.artifacts || [])) {
        const row = document.createElement('div');
        const link = document.createElement('a');
        link.href = '/v1/releases/' + encodeURIComponent(r.id) + '/artifacts/' + encodeURIComponent(a.filename);
        link.textContent = `${a.filename} (${Math.max(1, Math.round(a.size_bytes / 1024))} KiB)`;
        row.appendChild(link);
        const h = document.createElement('div');
        h.className = 'muted';
        h.textContent = 'sha256: ' + a.sha256.slice(0, 16) + '…';
        row.appendChild(h);
        tdArt.appendChild(row);
      }
      tr.appendChild(tdArt);

      tr.appendChild(cell(fmtDate(r.released_at) + (r.uploaded_by ? ' · ' + r.uploaded_by : '')));

      const tdMan = document.createElement('td');
      const actWrap = document.createElement('div');
      actWrap.className = 'row-actions';
      const mLink = document.createElement('a');
      mLink.href = '/v1/releases/' + encodeURIComponent(r.id) + '/manifest';
      mLink.className = 'btn small';
      mLink.textContent = 'Manifest';
      actWrap.appendChild(mLink);

      const targetSel = document.createElement('select');
      for (const tgt of bundleTargets) {
        const opt = document.createElement('option');
        opt.value = tgt;
        opt.textContent = tgt;
        targetSel.appendChild(opt);
      }
      const bLink = document.createElement('a');
      bLink.className = 'btn small';
      bLink.textContent = 'Bundle offline';
      const updateBundleHref = () => {
        bLink.href = '/v1/releases/' + encodeURIComponent(r.id) + '/bundle?target=' + encodeURIComponent(targetSel.value);
      };
      updateBundleHref();
      targetSel.addEventListener('change', updateBundleHref);
      actWrap.appendChild(targetSel);
      actWrap.appendChild(bLink);

      if (canWrite) {
        if (effChan !== 'stable') {
          const btnProm = document.createElement('button');
          btnProm.type = 'button';
          btnProm.className = 'btn small primary';
          btnProm.textContent = 'Promote to stable';
          btnProm.onclick = async () => {
            clearAlert();
            try {
              await api('POST', '/v1/releases/' + encodeURIComponent(r.id) + '/promote', { channel: 'stable' });
              showAlert('Rilis dipromosikan ke kanal stable.', false);
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          actWrap.appendChild(btnProm);
        }
        if (!r.yanked_at) {
          const btnYank = document.createElement('button');
          btnYank.type = 'button';
          btnYank.className = 'btn small danger';
          btnYank.textContent = 'Yank';
          btnYank.onclick = async () => {
            clearAlert();
            const reason = prompt('Alasan yank rilis ' + r.version + ' (opsional):', '');
            if (reason === null) return;
            try {
              await api('POST', '/v1/releases/' + encodeURIComponent(r.id) + '/yank', { reason });
              showAlert('Rilis di-yank.', false);
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          actWrap.appendChild(btnYank);
        } else {
          const btnUnyank = document.createElement('button');
          btnUnyank.type = 'button';
          btnUnyank.className = 'btn small';
          btnUnyank.textContent = 'Unyank';
          btnUnyank.onclick = async () => {
            clearAlert();
            try {
              await api('POST', '/v1/releases/' + encodeURIComponent(r.id) + '/unyank', {});
              showAlert('Status yank dicabut.', false);
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          actWrap.appendChild(btnUnyank);
        }
      }
      tdMan.appendChild(actWrap);
      tr.appendChild(tdMan);

      tbody.appendChild(tr);
    }

    if (state.operator && state.operator.role === 'owner') {
      const tokBody = $('release-tokens-table').querySelector('tbody');
      clearEl(tokBody);
      for (const tok of state.releaseTokens) {
        const tr = document.createElement('tr');
        tr.appendChild(cell(tok.token_prefix + '…'));
        tr.appendChild(cell(tok.label));
        tr.appendChild(cell(fmtDate(tok.last_used_at)));
        const tdSt = document.createElement('td');
        tdSt.appendChild(pill(tok.revoked_at ? 'Dicabut' : 'Aktif', tok.revoked_at ? 'bad' : 'ok'));
        tr.appendChild(tdSt);
        const tdAct = document.createElement('td');
        if (!tok.revoked_at) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'btn small danger';
          b.textContent = 'Cabut';
          b.onclick = async () => {
            try {
              await api('POST', '/v1/release-tokens/' + tok.id + '/revoke', {});
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          tdAct.appendChild(b);
        } else {
          tdAct.textContent = '—';
        }
        tr.appendChild(tdAct);
        tokBody.appendChild(tr);
      }
    }
  }

  function renderSettingsAndBackups() {
    if (!state.operator || state.operator.role !== 'owner' || !state.settings) return;
    const s = state.settings;
    $('set-public-url').value = s.public_url || '';
    $('set-trusted-proxies').value = s.trusted_proxies || '';
    $('set-release-dir').value = s.release_storage_dir || '';
    $('set-smtp-addr').value = s.smtp_addr || '';
    $('set-smtp-from').value = s.smtp_from || '';
    $('set-smtp-user').value = s.smtp_user || '';
    $('set-smtp-pass').placeholder = s.smtp_password_set ? '(tersimpan)' : '';
    $('set-alert-email').value = s.alert_email_to || '';
    $('set-tg-token').placeholder = s.telegram_bot_token_set ? '(tersimpan)' : '';
    $('set-tg-chat').value = s.telegram_chat_id || '';
    $('set-backup-time').value = s.backup_time || '02:30';
    $('set-backup-dir').value = s.backup_dir || '';
    $('set-backup-retention').value = String(s.backup_retention_count || 7);
    $('set-backup-pass').placeholder = s.backup_passphrase_set ? '(tersimpan — min 12 karakter untuk ubah)' : 'Wajib min 12 karakter';
    $('set-backup-enabled').checked = Boolean(s.backup_enabled);
    syncBackupToggleState();
    if ($('backup-run-now-btn')) $('backup-run-now-btn').disabled = !s.backup_passphrase_set;
    if ($('backup-passphrase-hint')) $('backup-passphrase-hint').classList.toggle('hidden', Boolean(s.backup_passphrase_set));
    $('set-updates-time').value = s.updates_window_time || '03:00';
    $('set-updates-channel').value = s.updates_channel || 'stable';
    $('set-updates-enabled').checked = Boolean(s.updates_window_enabled);

    const stalePill = $('settings-stale-pill');
    if (s.recovery_pack_stale) {
      stalePill.className = 'pill bad';
      stalePill.textContent = 'Perlu Unduh Ulang (kunci dirotasi)';
    } else {
      stalePill.className = 'pill ok';
      stalePill.textContent = 'Mutakhir';
    }

    const tbody = $('backups-table').querySelector('tbody');
    clearEl(tbody);
    for (const r of state.backups) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(r.started_at)));
      tr.appendChild(cell(r.trigger));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(r.status, r.status === 'succeeded' ? 'ok' : (r.status === 'failed' ? 'bad' : 'warn')));
      tr.appendChild(tdSt);
      tr.appendChild(cell(r.file_name || r.error_message || '—'));
      tbody.appendChild(tr);
    }

    const su = state.selfUpdates;
    const updPill = $('ls-updater-pill');
    if (su && su.updater) {
      updPill.className = 'pill ' + (su.updater.reachable ? 'ok' : (su.updater.configured ? 'bad' : 'warn'));
      updPill.textContent = su.updater.reachable
        ? 'Updater aktif (' + (su.updater.mode || 'native') + ')'
        : (su.updater.configured ? 'Updater tidak menjawab' : 'Updater belum dikonfigurasi');
    }
    const relBody = $('ls-updates-releases-table').querySelector('tbody');
    clearEl(relBody);
    for (const rel of (su && su.releases) || []) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(rel.version));
      tr.appendChild(cell(rel.channel));
      tr.appendChild(cell(rel.eligible ? (rel.release_notes || '—') : (rel.ineligible_reason || 'Tidak memenuhi syarat')));
      const tdAct = document.createElement('td');
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn small primary';
      btn.textContent = 'Update Sekarang';
      btn.disabled = !rel.eligible || !(su && su.updater && su.updater.reachable);
      btn.onclick = async () => {
        clearAlert();
        try {
          await api('POST', '/v1/self-updates/apply', { release_id: rel.id });
          showAlert('Self-update ke ' + rel.version + ' dimulai. Halaman akan dimuat ulang setelah restart…', false);
          void waitForSelfUpdateRestart(rel.version);
        } catch (e) {
          showAlert(e.message, true);
        }
      };
      tdAct.appendChild(btn);
      tr.appendChild(tdAct);
      relBody.appendChild(tr);
    }

    const histBody = $('ls-updates-history-table').querySelector('tbody');
    clearEl(histBody);
    for (const r of (su && su.history) || []) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(r.started_at)));
      tr.appendChild(cell((r.from_version || '?') + ' -> ' + (r.to_version || '?')));
      tr.appendChild(cell(r.trigger));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(r.status, r.status === 'succeeded' ? 'ok' : (r.status === 'rolled_back' ? 'warn' : (r.status === 'failed' ? 'bad' : ''))));
      tr.appendChild(tdSt);
      tr.appendChild(cell(r.rollback_reason || r.error_message || r.backup_path || '—'));
      histBody.appendChild(tr);
    }
  }

  function renderAudit() {
    const tbody = $('audit-table').querySelector('tbody');
    clearEl(tbody);
    for (const e of state.audit) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(e.occurred_at)));
      tr.appendChild(cell(e.actor_label || e.actor_id || e.actor_type));
      tr.appendChild(cell(e.action));
      tr.appendChild(cell(`${e.target_type}:${e.target_id}`));
      tr.appendChild(cell(JSON.stringify(e.details)));
      tbody.appendChild(tr);
    }
  }

  async function loadAll() {
    const op = state.operator;
    try {
      await fetchConsoleData(op);
      if (state.operator === op) consoleStatus = 'ready';
    } catch (e) {
      if (state.operator === op && e && e.status === 401) {
        signOutToLogin('Sesi Anda telah berakhir; silakan masuk kembali.');
        return;
      }
      if (state.operator === op) consoleStatus = 'error';
      throw e;
    } finally {
      if (state.operator === op) renderOverview();
    }
  }

  async function fetchConsoleData(op) {
    const [cust, inst, codes, regCodes, authorityInfo, keys, rels, aud, ov] = await Promise.all([
      api('GET', '/v1/customers'),
      api('GET', '/v1/installations'),
      api('GET', '/v1/activation-codes'),
      api('GET', '/v1/registration-codes'),
      api('GET', '/v1/authority/info'),
      api('GET', '/v1/authority-keys'),
      api('GET', '/v1/releases'),
      api('GET', '/v1/audit'),
      api('GET', '/v1/overview').catch(() => null)
    ]);
    if (state.operator !== op) return;
    state.customers = cust.data.customers || [];
    state.installations = inst.data.installations || [];
    state.codes = codes.data.activation_codes || [];
    state.registrationCodes = regCodes.data.registration_codes || [];
    state.authorityFingerprint = (authorityInfo.data && authorityInfo.data.authority_fingerprint) || keys.data.authority_fingerprint || '';
    state.keys = keys.data.keys || [];
    state.embeddedLicenseKeys = keys.data.embedded_license_keys || '';
    state.releases = rels.data.releases || [];
    state.recoveryPackStale = Boolean(keys.data.recovery_pack_stale);
    state.audit = aud.data.entries || [];
    state.overview = ov ? ov.data : null;
    if (state.operator && ['owner', 'operator'].includes(state.operator.role)) {
      const glSummary = await api('GET', '/v1/licenses?limit=1').catch(() => null);
      if (state.operator !== op) return;
      if (glSummary && glSummary.data) {
        state.globalLicenses.summary = glSummary.data.summary || null;
        renderNavLicensesCount();
      }
    }
    if (state.operator && state.operator.role === 'owner') {
      const [ops, sets, bks, rtoks, su] = await Promise.all([
        api('GET', '/v1/operators'),
        api('GET', '/v1/settings'),
        api('GET', '/v1/backups'),
        api('GET', '/v1/release-tokens'),
        api('GET', '/v1/self-updates').catch(() => ({ data: null }))
      ]);
      if (state.operator !== op) return;
      state.operators = ops.data.operators || [];
      state.settings = sets.data;
      state.backups = bks.data.runs || [];
      state.releaseTokens = rtoks.data.tokens || [];
      state.selfUpdates = su.data || null;
      renderOperators();
      renderSettingsAndBackups();
    }
    renderCustomers();
    syncCustomerDetail();
    renderInstallationsByCustomer();
    renderCustomerDetail();
    renderCodes();
    renderRegistrationCodes();
    renderAuthorityFingerprint();
    renderKeys();
    renderReleases();
    renderAudit();
  }

  let liveRefreshSeq = 0;
  async function refreshLiveResources(opts) {
    const op = state.operator;
    if (!op || consoleStatus !== 'ready') return false;
    const seq = ++liveRefreshSeq;
    const [cust, inst, codes, regCodes, ov] = await Promise.all([
      api('GET', '/v1/customers'),
      api('GET', '/v1/installations'),
      api('GET', '/v1/activation-codes'),
      api('GET', '/v1/registration-codes'),
      api('GET', '/v1/overview').catch(() => null)
    ]);
    if (state.operator !== op || seq !== liveRefreshSeq) return false;
    state.customers = cust.data.customers || [];
    state.installations = inst.data.installations || [];
    state.codes = codes.data.activation_codes || [];
    state.registrationCodes = regCodes.data.registration_codes || [];
    if (ov) state.overview = ov.data;
    if (['owner', 'operator'].includes(op.role)) {
      const glSummary = await api('GET', '/v1/licenses?limit=1').catch(() => null);
      if (state.operator !== op || seq !== liveRefreshSeq) return false;
      if (glSummary && glSummary.data) {
        state.globalLicenses.summary = glSummary.data.summary || null;
        renderNavLicensesCount();
      }
    }
    renderOverview();
    renderCustomers();
    syncCustomerDetail();
    renderInstallationsByCustomer();
    renderCustomerDetail();
    renderCodes();
    renderRegistrationCodes();
    if (state.customerFilter) {
      const activeCust = state.customers.find((c) => c.id === state.customerFilter);
      if (activeCust && $('section-title')) {
        $('section-title').textContent = activeCust.name;
        if ($('section-sub')) $('section-sub').textContent = [activeCust.contact_name, activeCust.contact_email, activeCust.notes].filter(Boolean).join(' · ') || ROUTES.customer.sub || '';
      }
    }
    if (state.wiz && $('tab-wizard') && !$('tab-wizard').classList.contains('hidden') && !state.wiz.result && state.wiz.step === 1 && !state.wiz.busy) {
      if (state.wiz.pendingInstId && state.wiz.pendingKind) {
        const found = state.installations.find((x) => x.id === state.wiz.pendingInstId);
        if (found) {
          state.wiz.instId = found.id;
          state.wiz.kind = state.wiz.pendingKind;
          state.wiz.pendingInstId = '';
          state.wiz.pendingKind = '';
          state.wiz.step = 2;
          seedWizard(found);
        }
      }
      renderWizard();
    }
    if (opts && opts.reloadCustomerLicenses && state.customerFilter && state.cTab === 'licenses') {
      await loadCustomerLicenses();
    }
    return true;
  }

  let clockTimer = null;
  function updateTopbarClock() {
    const el = $('topbar-clock');
    if (!el) return;
    const now = new Date();
    el.textContent = now.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
  }

  async function enterConsole(op) {
    state.operator = op;
    $('setup-view').classList.add('hidden');
    $('login-view').classList.add('hidden');
    $('console-view').classList.remove('hidden');
    $('operator-badge').textContent = `${op.email} (${op.role})`;
    if ($('operator-initials')) {
      const src = (op.display_name || op.email || 'OP').trim();
      const parts = src.split(/[\s@._-]+/).filter(Boolean);
      $('operator-initials').textContent = (parts.slice(0, 2).map((p) => p[0]).join('') || 'OP').toUpperCase();
    }
    updateTopbarClock();
    if (!clockTimer) clockTimer = setInterval(updateTopbarClock, 1000);
    const needs2FAEnroll = op.role !== 'viewer' && !op.totp_enabled && !op.totp_deferred;
    const isOwner = op.role === 'owner' && !needs2FAEnroll;
    const isViewer = op.role === 'viewer';
    document.querySelectorAll('.owner-only').forEach((el) => el.classList.toggle('hidden', !isOwner));
    document.querySelectorAll('.write-op').forEach((el) => el.classList.toggle('hidden', isViewer));
    try {
      const v = await api('GET', '/v1/version');
      setVersionBadge(v.data);
    } catch { /* ignore */ }
    if (needs2FAEnroll) {
      document.querySelectorAll('.tab-panel').forEach((p) => p.classList.add('hidden'));
      if ($('self-enroll-2fa-panel')) $('self-enroll-2fa-panel').classList.remove('hidden');
      $('section-title').textContent = 'Pendaftaran 2FA TOTP Wajib';
      try {
        const res = await api('POST', '/v1/operators/' + op.id + '/2fa/setup', {});
        state.pending2FASecret = res.data.totp_secret;
        if ($('self-enroll-secret')) $('self-enroll-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
        renderQr($('self-enroll-qr'), res.data.otpauth_uri);
      } catch (e) {
        showAlert(e.message, true);
      }
      return;
    }
    if ($('self-enroll-2fa-panel')) $('self-enroll-2fa-panel').classList.add('hidden');
    consoleStatus = 'loading';
    navigate(((window.location && window.location.hash) || '').replace(/^#\/?/, ''), false);
    renderOverview();
    await loadAll().catch(() => {});
    if (!op.totp_enabled) {
      // Deferred first owner (or any unenrolled owner reaching the console): offer the same
      // self-service enrollment from Settings instead of the forced panel.
      await setupDeferredSettings2FA(op);
    } else if ($('settings-2fa-panel')) {
      $('settings-2fa-panel').classList.add('hidden');
    }
  }

  async function setupDeferredSettings2FA(op) {
    const panel = $('settings-2fa-panel');
    if (!panel || !op) return;
    panel.classList.remove('hidden');
    try {
      const res = await api('POST', '/v1/operators/' + op.id + '/2fa/setup', {});
      state.settings2FASecret = res.data.totp_secret;
      if ($('settings-2fa-secret')) $('settings-2fa-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
      renderQr($('settings-2fa-qr'), res.data.otpauth_uri);
    } catch (e) {
      showAlert(e.message, true);
    }
  }

  if ($('settings-2fa-form')) {
    $('settings-2fa-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      clearAlert();
      const op = state.operator;
      if (!op || !state.settings2FASecret) return;
      try {
        await api('POST', '/v1/operators/' + op.id + '/2fa/enable', {
          totp_secret: state.settings2FASecret,
          totp_code: $('settings-2fa-code').value,
          password: $('settings-2fa-password').value
        });
        // The server revoked every session for this account when the factor changed;
        // send the user to login instead of rendering a raw 401 from the next request.
        state.settings2FASecret = '';
        $('settings-2fa-password').value = '';
        $('settings-2fa-code').value = '';
        signOutToLogin('2FA berhasil diaktifkan. Silakan masuk kembali dengan kode Authenticator Anda.');
      } catch (e) {
        showAlert(e.message, true);
      }
    });
  }

  function showSetupWizard(statusData) {
    $('login-view').classList.add('hidden');
    $('console-view').classList.add('hidden');
    $('setup-view').classList.remove('hidden');
    const skipRow = $('wiz-skip-2fa');
    if (skipRow) skipRow.closest('label').classList.toggle('hidden', !(statusData && statusData.totp_skip_available));
    if (statusData && statusData.recovery_pack_downloaded) {
      $('wiz-pack-status').className = 'pill ok';
      $('wiz-pack-status').textContent = 'Paket pemulihan tersimpan';
    }
  }

  function showLoginView(notice) {
    $('setup-view').classList.add('hidden');
    $('console-view').classList.add('hidden');
    $('login-view').classList.remove('hidden');
    $('login-error').classList.add('hidden');
    const noticeEl = $('login-notice');
    if (noticeEl) {
      if (notice) {
        noticeEl.textContent = notice;
        noticeEl.classList.remove('hidden');
      } else {
        noticeEl.textContent = '';
        noticeEl.classList.add('hidden');
      }
    }
  }

  function signOutToLogin(notice) {
    const prevEmail = state.operator && state.operator.email;
    state.operator = null;
    chooseMethod('');
    if (prevEmail && !$('login-email').value) {
      $('login-email').value = prevEmail;
    }
    $('login-password').value = '';
    $('login-totp').value = '';
    showLoginView(notice);
  }

  $('wiz-verify-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    showWizMsg('', false);
    const code = $('wiz-code').value.trim();
    try {
      await api('POST', '/v1/setup/verify', { code });
      state.setupCode = code;
      state.setupTotpSecret = '';
      $('wiz-verify-form').classList.add('hidden');
      $('wiz-steps').classList.remove('hidden');
      if (!$('wiz-public-url').value) {
        $('wiz-public-url').value = window.location.origin;
      }
      $('wiz-enable-2fa').checked = true;
      $('wiz-totp-box').classList.remove('hidden');
      $('wiz-totp-code').required = true;
      if ($('wiz-skip-2fa')) { $('wiz-skip-2fa').checked = false; $('wiz-skip-2fa').addEventListener('change', syncWizardSkipState); }
      const totpRes = await api('POST', '/v1/setup/totp', { email: $('wiz-email').value || '' });
      state.setupTotpSecret = totpRes.data.totp_secret;
      $('wiz-totp-secret').textContent = totpRes.data.totp_secret + ' (' + totpRes.data.otpauth_uri + ')';
      renderQr($('wiz-totp-qr'), totpRes.data.otpauth_uri);
      showWizMsg('Kode setup valid. Lanjutkan konfigurasi awal dan daftarkan 2FA TOTP Owner di bawah ini.', false);
    } catch (e) {
      showWizMsg(e.message, true);
    }
  });

  $('wiz-download-pack-btn').addEventListener('click', async () => {
    showWizMsg('', false);
    try {
      const res = await api('POST', '/v1/setup/recovery-pack', {
        code: state.setupCode,
        passphrase: $('wiz-recovery-pass').value,
        public_url: $('wiz-public-url').value
      });
      triggerDownload(res.data.filename || 'cendoryx-license-recovery-pack.json', res.data.recovery_pack);
      $('wiz-pack-status').className = 'pill ok';
      $('wiz-pack-status').textContent = 'Paket pemulihan terunduh';
      showWizMsg('Paket pemulihan terenkripsi diunduh. Simpan di lokasi aman.', false);
    } catch (e) {
      showWizMsg(e.message, true);
    }
  });

  $('wiz-restore-pack-btn').addEventListener('click', async () => {
    showWizMsg('', false);
    try {
      const parsed = JSON.parse($('wiz-restore-json').value);
      const res = await api('POST', '/v1/setup/restore-recovery', {
        code: state.setupCode,
        passphrase: $('wiz-restore-pass').value,
        recovery_pack: parsed
      });
      if (res.data.public_url && !$('wiz-public-url').value) {
        $('wiz-public-url').value = res.data.public_url;
      }
      $('wiz-pack-status').className = 'pill ok';
      $('wiz-pack-status').textContent = `Dipulihkan (${res.data.restored_keys} kunci, aktif: ${res.data.active_key_id})`;
      showWizMsg('Kunci otoritas dipulihkan dari paket pemulihan.', false);
    } catch (e) {
      showWizMsg(e.message, true);
    }
  });

  function syncWizardBackupToggle() {
    const passEl = $('wiz-backup-pass');
    const toggleEl = $('wiz-backup-enabled');
    if (!toggleEl) return;
    const ok = Boolean(passEl && passEl.value.trim().length >= 12);
    toggleEl.disabled = !ok;
    if (!ok) toggleEl.checked = false;
  }
  function syncBackupToggleState() {
    const passEl = $('set-backup-pass');
    const toggleEl = $('set-backup-enabled');
    if (!toggleEl) return;
    const s = state.settings || {};
    const ok = Boolean(s.backup_enabled || s.backup_passphrase_set || (passEl && passEl.value.trim().length >= 12));
    toggleEl.disabled = !ok;
    if (!ok) toggleEl.checked = false;
  }
  if ($('wiz-backup-pass')) {
    $('wiz-backup-pass').addEventListener('input', syncWizardBackupToggle);
    syncWizardBackupToggle();
  }
  if ($('set-backup-pass')) {
    $('set-backup-pass').addEventListener('input', syncBackupToggleState);
  }

  function syncWizardSkipState() {
    const skip = Boolean($('wiz-skip-2fa') && $('wiz-skip-2fa').checked);
    if ($('wiz-enable-2fa')) {
      $('wiz-enable-2fa').checked = !skip;
      $('wiz-enable-2fa').disabled = true;
    }
    if ($('wiz-totp-code')) $('wiz-totp-code').required = !skip;
    // Hide the secret block + code field (keep guidance + skip row) when skipped.
    const box = $('wiz-totp-box');
    if (box) {
      for (const el of box.children) {
        el.classList.toggle('hidden', skip && !(el.contains($('wiz-skip-2fa')) || el.tagName === 'P'));
      }
    }
  }

  $('wiz-complete-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    showWizMsg('', false);
    const skip2FA = Boolean($('wiz-skip-2fa') && $('wiz-skip-2fa').checked);
    const totpCode = ($('wiz-totp-code').value || '').trim();
    if (!skip2FA && (!state.setupTotpSecret || !/^\d{6}$/.test(totpCode))) {
      showWizMsg('Kode 6-digit TOTP dari aplikasi authenticator wajib diisi untuk akun Owner.', true);
      return;
    }
    const bkInput = $('wiz-backup-pass');
    const bkTrimmed = bkInput ? bkInput.value.trim() : '';
    if (bkTrimmed && bkTrimmed.length < 12) {
      showWizMsg('Frasa sandi backup minimal 12 karakter.', true);
      return;
    }
    if ($('wiz-backup-enabled').checked && bkTrimmed.length < 12) {
      showWizMsg('Frasa sandi backup minimal 12 karakter wajib diisi sebelum mengaktifkan backup otomatis.', true);
      return;
    }
    try {
      const payload = {
        code: state.setupCode,
        email: $('wiz-email').value,
        display_name: $('wiz-name').value,
        password: $('wiz-password').value,
        totp_secret: skip2FA ? '' : state.setupTotpSecret,
        totp_code: skip2FA ? '' : totpCode,
        skip_totp_enrollment: skip2FA,
        public_url: $('wiz-public-url').value,
        trusted_proxies: $('wiz-trusted-proxies').value,
        smtp_addr: $('wiz-smtp-addr').value,
        smtp_from: $('wiz-smtp-from').value,
        alert_email_to: $('wiz-alert-email').value,
        backup_enabled: $('wiz-backup-enabled').checked,
        backup_time: $('wiz-backup-time').value,
        backup_dir: $('wiz-backup-dir').value,
        backup_retention_count: Number($('wiz-backup-retention').value || 7)
      };
      if (bkTrimmed.length >= 12) {
        payload.backup_passphrase = $('wiz-backup-pass').value;
      }
      await api('POST', '/v1/setup/complete', payload);
      $('login-email').value = $('wiz-email').value;
      showLoginView();
    } catch (e) {
      showWizMsg(e.message, true);
    }
  });

  $('login-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    $('login-error').classList.add('hidden');
    if ($('login-notice')) $('login-notice').classList.add('hidden');
    try {
      const res = await api('POST', '/v1/auth/login', {
        email: $('login-email').value,
        password: $('login-password').value,
        totp_code: $('login-totp').value
      });
      await enterConsole(res.data.operator);
    } catch (e) {
      $('login-error').textContent = e.message;
      $('login-error').classList.remove('hidden');
    }
  });

  $('logout-btn').addEventListener('click', async () => {
    await api('POST', '/v1/auth/logout');
    signOutToLogin('');
  });

  let consoleStatus = 'loading';
  let method = '';
  let generation = 0;
  $('license-forms').append($('tab-codes'), $('tab-offline'));

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function setKpi(id, value, zeroMute, sub) {
    const v = $(id);
    v.textContent = value == null ? '—' : String(value);
    v.classList.toggle('zero', zeroMute && value === 0);
    if (sub != null && $(id + '-sub')) $(id + '-sub').textContent = sub;
  }

  function attentionText(a) {
    const who = a.installation_name ? `${instLabel(a.installation_name, a.installation_id)} · ${a.customer_name}` : a.customer_name;
    switch (a.kind) {
      case 'expiring': return [who, a.days < 0 ? `Dalam masa tenggang (berakhir ${fmtDay(a.at)})` : `Lisensi berakhir ${a.days === 0 ? 'hari ini' : 'dalam ' + a.days + ' hari'} (${fmtDay(a.at)})`, 'Perpanjang', 'issue'];
      case 'pending_pickup': return [who, `Lisensi terbit ${fmtDay(a.at)}, belum diambil MDM`, 'Lihat', 'customer/' + a.customer_id];
      case 'silent': return [who, `Tidak check-in selama ${a.days} hari`, 'Lihat', 'customer/' + a.customer_id];
      default: return [who, `Kode registrasi ${a.label || ''} kedaluwarsa tanpa dipakai`, 'Buat kode baru', 'customer/' + a.customer_id];
    }
  }

  function renderAttention(ov) {
    const list = $('attention-list');
    clearEl(list);
    $('attention-count').textContent = ov.attention_total ? `(${ov.attention_total})` : '';
    if (!ov.attention.length) {
      list.appendChild(el('li', 'empty-state', 'Tidak ada yang perlu perhatian saat ini.'));
      return;
    }
    for (const a of ov.attention) {
      const [title, detail, actionLabel, target] = attentionText(a);
      const li = el('li', 'attention-row');
      li.appendChild(el('span', 'attn-dot ' + (a.severity === 'danger' ? 'bad' : 'warn')));
      const body = el('div', 'attn-body');
      body.appendChild(el('strong', '', title));
      body.appendChild(el('div', 'muted', detail));
      li.appendChild(body);
      const b = el('button', 'btn small', actionLabel);
      b.type = 'button';
      b.onclick = () => (target === 'issue' ? openWizard({ customerId: a.customer_id, instId: a.installation_id, kind: 'renew' }) : navigate(target));
      li.appendChild(b);
      list.appendChild(li);
    }
  }

  function renderDelivery(ov) {
    const bar = $('delivery-bar');
    const legend = $('delivery-legend');
    clearEl(bar);
    clearEl(legend);
    const order = [['terpasang', 'ok'], ['terbit_belum_diambil', 'warn'], ['dicabut', 'bad'], ['belum_terbit', 'idle']];
    const total = order.reduce((n, [k]) => n + (ov.delivery[k] || 0), 0);
    for (const [k, tone] of order) {
      const n = ov.delivery[k] || 0;
      if (total && n) {
        const seg = el('span', 'seg ' + tone);
        seg.style.width = (n * 100 / total) + '%';
        bar.appendChild(seg);
      }
      const li = el('li');
      li.appendChild(el('span', 'seg-key ' + tone));
      li.appendChild(el('span', '', DELIVERY_LABELS[k][0]));
      li.appendChild(el('strong', 'tnum', String(n)));
      legend.appendChild(li);
    }
    if (!total) bar.appendChild(el('span', 'seg-empty', 'Belum ada instalasi'));
  }

  // Audit action -> one Indonesian sentence. Unknown actions fall back to the raw code.
  function activityText(e) {
    let d = e.details;
    if (typeof d === 'string') { try { d = JSON.parse(d); } catch { d = {}; } }
    d = d || {};
    const who = (e.actor_label || '').split('@')[0];
    const actor = who ? cap(who) : e.actor_type === 'system' ? 'Sistem' : 'Seseorang';
    const instId = e.target_type === 'installation' ? e.target_id : d.installation_id;
    const inst = state.installations.find((i) => i.id === instId);
    const cust = (inst && inst.customer_name) || (state.customers.find((c) => c.id === (e.target_type === 'customer' ? e.target_id : inst && inst.customer_id)) || {}).name || d.name || '';
    const iname = inst ? instLabel(inst.name, inst.id) : 'instalasi';
    const forCust = cust ? ' untuk ' + cust : '';
    const T = {
      'license.issue': `${actor} menerbitkan lisensi${forCust}`,
      'license.revoke': `${actor} mencabut lisensi${forCust}`,
      'license.offline_sign': `${actor} menandatangani lisensi offline${forCust}`,
      'installation.activate': `${iname}${cust ? ' (' + cust + ')' : ''} berhasil diaktivasi`,
      'installation.register': `${iname}${cust ? ' (' + cust + ')' : ''} terdaftar`,
      'installation.rekey': `${actor} mengganti identitas ${iname}`,
      'installation.pin': `${actor} mengatur versi ${iname}`,
      'installation.clear_duplicate_warning': `${actor} menghapus peringatan identitas ganda ${iname}`,
      'installation.duplicate_identity': `Identitas ganda terdeteksi pada ${iname}`,
      'customer.create': `${actor} menambahkan pelanggan ${d.name || cust}`,
      'customer.update': `${actor} mengubah data pelanggan ${d.name || cust}`,
      'registration_code.create': `${actor} membuat kode registrasi${forCust}`,
      'registration_code.revoke': `${actor} mencabut kode registrasi`,
      'activation_code.create': `${actor} membuat kode aktivasi${forCust}`,
      'activation_code.revoke': `${actor} mencabut kode aktivasi`,
      'operator.login': `${actor} masuk ke konsol`,
      'operator.create': `${actor} menambahkan operator`,
      'operator.update': `${actor} mengubah operator`,
      'release.upload': `${actor} mengunggah rilis`,
      'release.promote': `${actor} mempromosikan rilis`,
      'release.yank': `${actor} menarik rilis`,
      'backup.run': `${actor} menjalankan backup`,
      'settings.update': `${actor} mengubah pengaturan`
    };
    return T[e.action] || e.action;
  }

  function renderActivity(ov) {
    const list = $('activity-list');
    clearEl(list);
    if (!ov.activity.length) {
      list.appendChild(el('li', 'empty-state', 'Belum ada aktivitas.'));
      return;
    }
    for (const e of ov.activity) {
      const li = el('li', 'activity-row');
      li.appendChild(el('span', 'activity-text', activityText(e)));
      li.appendChild(el('span', 'muted', fmtDay(e.occurred_at) + ' ' + String(new Date(e.occurred_at).getHours()).padStart(2, '0') + ':' + String(new Date(e.occurred_at).getMinutes()).padStart(2, '0') + ' · ' + relTime(e.occurred_at)));
      list.appendChild(li);
    }
  }

  function renderSystemStatus() {
    const list = $('overview-system');
    clearEl(list);
    const rows = [
      ['Kunci otoritas', state.authorityFingerprint ? 'Aktif' : 'Belum ada', state.authorityFingerprint ? 'ok' : 'bad'],
      ['2FA operator Anda', state.operator && state.operator.totp_enabled ? 'Aktif' : 'Belum aktif', state.operator && state.operator.totp_enabled ? 'ok' : 'warn'],
      ['Paket pemulihan', state.recoveryPackStale ? 'Perlu diperbarui' : 'Terkini', state.recoveryPackStale ? 'warn' : 'ok']
    ];
    for (const [label, val, tone] of rows) {
      const li = el('li', 'row-between');
      li.appendChild(el('span', '', label));
      li.appendChild(pill(val, tone));
      list.appendChild(li);
    }
  }

  function renderOverview() {
    const ready = consoleStatus === 'ready';
    const canWrite = ['owner', 'operator'].includes(state.operator?.role);
    const activeCustomers = state.customers.filter((c) => c.active);
    const hasCustomer = activeCustomers.length > 0;
    const ov = ready ? state.overview : null;
    const failed = consoleStatus === 'error' || (ready && !ov);
    $('overview-status').textContent = failed ? 'Data ringkasan gagal dimuat.' : '';
    $('overview-error').classList.toggle('hidden', !failed);
    $('overview-data').classList.toggle('hidden', failed);
    $('overview-empty').classList.add('hidden');
    $('overview-grid').classList.add('hidden');
    $('kpi-expiring-card').classList.remove('attn');
    $('kpi-pending-card').classList.remove('attn');
    if (!ov) {
      for (const id of ['kpi-customers', 'kpi-installations', 'kpi-licenses', 'kpi-expiring', 'kpi-pending']) setKpi(id, null, false);
    } else {
      setKpi('kpi-customers', ov.customers.active, true, ov.customers.inactive ? `Aktif · ${ov.customers.inactive} nonaktif` : 'Aktif');
      setKpi('kpi-installations', ov.installations.total, true, `${ov.installations.checked_in_24h} check-in ≤ 24 jam`);
      setKpi('kpi-licenses', ov.licenses.active, true, `${ov.licenses.seats} seat`);
      setKpi('kpi-expiring', ov.licenses.expiring_30d, true);
      setKpi('kpi-pending', ov.licenses.pending_pickup, true);
      $('kpi-expiring-card').classList.toggle('attn', ov.licenses.expiring_30d > 0);
      $('kpi-pending-card').classList.toggle('attn', ov.licenses.pending_pickup > 0);
      if (ov.customers.total === 0) {
        $('overview-empty').classList.remove('hidden');
        renderSystemStatus();
      } else {
        $('overview-grid').classList.remove('hidden');
        renderAttention(ov);
        renderDelivery(ov);
        renderActivity(ov);
      }
    }
    $('license-prerequisite').textContent = !ready ? 'Data pelanggan belum tersedia.' : hasCustomer ? 'Pilih cara pelanggan mengaktifkan lisensi.' : 'Belum ada pelanggan aktif. Tambahkan pelanggan dari menu Pelanggan.';
    document.querySelectorAll('[data-method]').forEach((btn) => { btn.disabled = !ready || !hasCustomer || !canWrite; });
    for (const [id, rows, message] of [['customers-table', state.customers, 'Belum ada pelanggan terdaftar. Pakai tombol Tambah Pelanggan untuk memulai.']]) {
      const table = $(id);
      const wrap = table.closest('.table-wrap') || table;
      let empty = $(id + '-empty');
      if (!empty) {
        empty = document.createElement('p');
        empty.id = id + '-empty';
        empty.className = 'empty-state';
        wrap.before(empty);
      }
      empty.textContent = !ready ? 'Memuat data konsol…' : rows.length ? '' : message;
      empty.classList.toggle('hidden', !empty.textContent);
      wrap.classList.toggle('hidden', Boolean(empty.textContent));
    }
  }

  function clearIssueResults() {
    generation++;
    for (const [box, value] of [['code-result', 'generated-code'], ['offline-result', 'offline-license-json']]) {
      $(box).classList.add('hidden');
      $(value).textContent = '';
    }
  }

  function chooseMethod(next) {
    clearIssueResults();
    clearAlert();
    method = next;
    $('license-methods').classList.toggle('hidden', state.operator?.role === 'viewer' || Boolean(next));
    $('license-back').classList.toggle('hidden', !next);
    $('code-compose').classList.toggle('hidden', next !== 'code');
    $('tab-codes').classList.toggle('hidden', next === 'offline');
    $('tab-codes').classList.toggle('history-only', next !== 'code');
    $('tab-offline').classList.toggle('hidden', next !== 'offline');
    $('offline-req-file').value = '';
    $('offline-req-json').value = '';
  }

  // ---- Shared display helpers -------------------------------------------------------------
  const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-/i;
  const MONTHS_ID = ['Jan', 'Feb', 'Mar', 'Apr', 'Mei', 'Jun', 'Jul', 'Agu', 'Sep', 'Okt', 'Nov', 'Des'];
  const EDITIONS = ['essential', 'professional', 'enterprise'];
  const TERM_LABELS = { monthly: 'Bulanan', annual: 'Tahunan', perpetual: 'Permanen' };

  function cap(s) { s = String(s || ''); return s.charAt(0).toUpperCase() + s.slice(1); }
  function shortId(id) { id = String(id || ''); return id.length > 14 ? id.slice(0, 8) + '…' + id.slice(-4) : id; }
  // A UUID is never a name: an installation without a name shows a short id instead of 36 characters.
  function instLabel(name, id) { return name && !UUID_RE.test(name) ? name : 'Instalasi ' + String(id || name || '').slice(0, 8); }
  function licCode(id) { return 'LIC-' + String(id || '').replace(/-/g, '').slice(0, 8).toUpperCase(); }
  function fmtDay(iso) {
    if (!iso) return '—';
    const d = new Date(iso);
    return d.getDate() + ' ' + MONTHS_ID[d.getMonth()] + ' ' + d.getFullYear();
  }
  function fmtDayShort(iso) {
    if (!iso) return '—';
    const d = new Date(iso);
    return d.getDate() + ' ' + MONTHS_ID[d.getMonth()];
  }
  function fmtDayTime(iso) {
    const d = new Date(iso);
    return d.getDate() + ' ' + MONTHS_ID[d.getMonth()] + ' ' + String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
  }
  function fmtDT(iso) { return fmtDay(iso) + ' ' + String(new Date(iso).getHours()).padStart(2, '0') + ':' + String(new Date(iso).getMinutes()).padStart(2, '0'); }
  function relTime(iso) {
    const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
    if (s < 90) return 'baru saja';
    if (s < 3600) return Math.round(s / 60) + ' mnt lalu';
    if (s < 86400) return Math.round(s / 3600) + ' jam lalu';
    return Math.round(s / 86400) + ' hari lalu';
  }
  function setVersionBadge(v) {
    const ver = String((v && v.version) || '').trim();
    // Release builds carry a real number (0.2.8 -> "v0.2.8"); a dev server has none and says "dev".
    $('version-badge').textContent = /^\d/.test(ver) ? 'v' + ver : (ver || 'dev');
    if (v && (v.commit || v.built_at)) $('version-badge').title = [v.commit && 'commit ' + v.commit, v.built_at && 'build ' + v.built_at].filter(Boolean).join(' · ');
  }
  function h(tag, cls, kids) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    for (const k of [].concat(kids == null ? [] : kids)) {
      if (k == null || k === false) continue;
      if (typeof k === 'string') {
        const t = el('span');
        t.textContent = k;
        e.appendChild(t);
      } else e.appendChild(k);
    }
    return e;
  }
  const canIssue = () => ['owner', 'operator'].includes(state.operator?.role);
  const addMonths = (d, m) => { const x = new Date(d.getTime()); x.setUTCMonth(x.getUTCMonth() + m); return x; };
  // The signed term is "months from the issue date", so a target date is covered by the smallest
  // whole number of months from now that reaches it (same calendar rule the server applies).
  function monthsCover(now, target) {
    for (let m = 1; m <= 120; m++) if (addMonths(now, m) >= target) return m;
    return 120;
  }
  async function copyText(text, okMsg) {
    try { await navigator.clipboard.writeText(text); showAlert(okMsg, false); } catch { showAlert('Clipboard tidak tersedia. Pilih teks dan salin manual.', true); }
  }

  // ---- Customer detail: KPI strip, tabs, license history, license detail -------------------
  function isLive(inst) { return licLive(inst.latest_license); }
  // "Expired" needs the expiry date, not just license_state: the stored state is only refreshed on
  // write, so a license that ran out since the last write would otherwise still look active.
  function licExpired(l) {
    if (!l || l.term === 'perpetual' || !l.expires_at) return false;
    return Date.now() > new Date(l.expires_at).getTime() + 14 * 86400000; // 14-day grace, matching server/internal/license/license.go
  }
  function licLive(l) { return Boolean(l) && !l.revoked_at && !licExpired(l); }

  function renderCustomerDetail() {
    if (!state.customerFilter || !$('ck-installs')) return;
    const cid = state.customerFilter;
    const insts = state.installations.filter((i) => i.customer_id === cid);
    const live = insts.filter(isLive);
    $('ck-installs').textContent = String(insts.length);
    $('ck-installs-sub').textContent = insts.filter((i) => i.last_checkin_at && Date.now() - new Date(i.last_checkin_at) < 86400000).length + ' check-in ≤ 24 jam';
    $('ck-active').textContent = String(live.length);
    $('ck-active-sub').textContent = 'dari ' + insts.length + ' instalasi';
    const used = live.reduce((n, i) => n + (i.seats_used || 0), 0);
    const quota = live.reduce((n, i) => n + i.latest_license.seats, 0);
    $('ck-seats').textContent = live.length ? used + ' / ' + quota : '—';
    $('ck-seats-sub').textContent = live.length ? 'perangkat / kuota seat' : 'belum ada lisensi aktif';
    let soon = null;
    for (const i of live) if (i.latest_license.expires_at && (!soon || new Date(i.latest_license.expires_at) < new Date(soon.latest_license.expires_at))) soon = i;
    $('ck-expiry').textContent = soon ? fmtDay(soon.latest_license.expires_at) : '—';
    $('ck-expiry-sub').textContent = soon ? instLabel(soon.name, soon.id) : 'tidak ada masa berlaku';
    const nHist = insts.reduce((n, i) => n + ((state.licHist[i.id] && state.licHist[i.id].list.length) || 0), 0);
    $('ctab-n-installs').textContent = String(insts.length);
    $('ctab-n-licenses').textContent = String(nHist);
    $('ctab-n-codes').textContent = String(state.registrationCodes.filter((r) => r.customer_id === cid).length + state.codes.filter((c) => c.customer_id === cid).length);
    renderCustomerActivationCodes();
    renderLicenseHistory();
  }

  function renderCustomerActivationCodes() {
    const body = $('cust-act-table').querySelector('tbody');
    clearEl(body);
    const rows = state.codes.filter((c) => c.customer_id === state.customerFilter);
    $('ctab-n-codes').textContent = String(rows.length + state.registrationCodes.filter((r) => r.customer_id === state.customerFilter).length);
    $('cust-act-empty').classList.toggle('hidden', rows.length > 0);
    $('cust-act-wrap').classList.toggle('hidden', rows.length === 0);
    for (const ac of rows) {
      const tr = el('tr');
      tr.appendChild(cell((ac.code_prefix || '') + '…', 'mono'));
      tr.appendChild(cell(`${cap(ac.edition)} · ${ac.seats} seat · ${TERM_LABELS[ac.term] || ac.term}`));
      tr.appendChild(cell(ac.used_at ? 'Sekali pakai' : fmtDay(ac.expires_at)));
      const td = el('td');
      let st = ['Tersedia', 'ok'];
      if (ac.used_at) st = ['Terpakai', ''];
      else if (ac.revoked_at) st = ['Dicabut', 'bad'];
      else if (new Date(ac.expires_at) < new Date()) st = ['Kedaluwarsa', 'bad'];
      td.appendChild(pill(st[0], st[1]));
      tr.appendChild(td);
      body.appendChild(tr);
    }
  }

  function showCTab(name) {
    state.cTab = name;
    for (const b of document.querySelectorAll('#cust-tabs [data-ctab]')) {
      const on = b.dataset.ctab === name;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    }
    for (const n of ['installs', 'licenses', 'codes']) $('cpane-' + n).classList.toggle('hidden', n !== name);
    if (name === 'licenses') { renderLicenseHistory(); void loadCustomerLicenses(); }
  }

  async function loadCustomerLicenses() {
    const cid = state.customerFilter;
    if (!cid || !canIssue()) { renderLicenseHistory(); return; }
    const insts = state.installations.filter((i) => i.customer_id === cid);
    await Promise.all(insts.map(async (i) => {
      try {
        const res = await api('GET', '/v1/installations/' + encodeURIComponent(i.id) + '/licenses');
        state.licHist[i.id] = { status: 'ready', list: res.data.licenses || [] };
      } catch (e) {
        state.licHist[i.id] = { status: e.status === 403 ? 'forbidden' : 'error', list: [] };
      }
    }));
    if (state.customerFilter === cid) renderCustomerDetail();
  }

  // The kind is read off the change versus the next-older license of the same installation.
  function licKind(list, i) {
    const l = list[i];
    if (l.kind === 'trial') return 'Trial 1 bulan';
    const o = list[i + 1];
    if (!o) return 'Baru';
    if (l.edition !== o.edition) return 'Ubah edisi';
    if (l.seats > o.seats) return 'Tambah seat';
    return 'Perpanjang';
  }
  function licPeriod(l) {
    if (l.expires_at) return fmtDay(l.issued_at) + ' → ' + fmtDay(l.expires_at);
    return fmtDay(l.issued_at) + ' → permanen' + (l.maintenance_until ? ' (pemeliharaan s.d. ' + fmtDay(l.maintenance_until) + ')' : '');
  }
  function licDelivery(l, inst) {
    if (l.status === 'dicabut') return 'dicabut';
    if (licExpired(l)) return 'kedaluwarsa';
    if (l.status === 'digantikan') return 'digantikan';
    if (inst && inst.installed_issued_at && new Date(l.issued_at) <= new Date(inst.installed_issued_at)) return 'terpasang';
    return 'terbit_belum_diambil';
  }
  function licStatusPill(l, inst) {
    if (l.status === 'digantikan') return pill('Digantikan', '');
    if (l.status === 'kedaluwarsa' || licExpired(l)) return pill('Kedaluwarsa', '');
    const d = licDelivery(l, inst);
    if (d === 'dicabut') return pill('Dicabut (void)', 'bad');
    return d === 'terpasang' ? pill('Aktif · terpasang', 'ok') : pill('Terbit, belum diambil MDM', 'warn');
  }

  function renderNavLicensesCount() {
    const badge = $('nav-licenses-count');
    if (!badge) return;
    const sum = state.globalLicenses && state.globalLicenses.summary;
    if (!canIssue() || !sum) {
      badge.classList.add('hidden');
      return;
    }
    badge.textContent = String(sum.total || 0);
    badge.classList.remove('hidden');
  }

  function renderVoidBanner() {
    const box = $('void-success-banner');
    if (!box) return;
    const b = state.voidBanner;
    if (!b || b.customerId !== state.customerFilter) {
      box.classList.add('hidden');
      return;
    }
    const inst = state.installations.find((x) => x.id === b.instId);
    if (inst && inst.latest_license && !inst.latest_license.revoked_at) {
      state.voidBanner = null;
      box.classList.add('hidden');
      return;
    }
    const txt = $('void-banner-text');
    clearEl(txt);
    txt.appendChild(el('strong', '', b.licCode));
    txt.appendChild(document.createTextNode(' sudah di-void. Instalasi ' + b.instName + ' kini '));
    txt.appendChild(el('strong', '', 'tanpa lisensi aktif'));
    txt.appendChild(document.createTextNode('; MDM akan menampilkan “Dicabut” pada check-in berikutnya. Void tidak bisa dibatalkan — untuk memulihkan layanan, terbitkan lisensi baru.'));
    box.classList.remove('hidden');
    $('void-banner-issue').onclick = () => openWizard({ customerId: b.customerId, instId: b.instId, kind: 'new' });
  }

  function renderLicenseHistory() {
    renderVoidBanner();
    const sel = $('lic-hist-inst');
    if (!sel || !state.customerFilter) return;
    const insts = state.installations.filter((i) => i.customer_id === state.customerFilter);
    if (!insts.some((i) => i.id === state.licInst)) state.licInst = insts[0] ? insts[0].id : '';
    clearEl(sel);
    for (const i of insts) {
      const o = el('option', '', instLabel(i.name, i.id) + ' · ' + shortId(i.id));
      o.value = i.id;
      sel.appendChild(o);
    }
    sel.value = state.licInst;
    const body = $('lic-hist-table').querySelector('tbody');
    clearEl(body);
    const msg = $('lic-hist-msg');
    const hist = state.licHist[state.licInst];
    let text = '';
    if (!insts.length) text = 'Pelanggan ini belum punya instalasi, jadi belum ada lisensi.';
    else if (!canIssue()) text = 'Riwayat lisensi hanya tersedia untuk operator.';
    else if (!hist) text = 'Memuat riwayat lisensi…';
    else if (hist.status !== 'ready') text = 'Riwayat lisensi gagal dimuat. Muat ulang halaman atau coba lagi.';
    else if (!hist.list.length) text = 'Instalasi ini belum pernah diberi lisensi. Pakai tombol Terbitkan Lisensi.';
    msg.textContent = text;
    msg.classList.toggle('hidden', !text);
    $('lic-hist-wrap').classList.toggle('hidden', Boolean(text));
    if (text) return;
    const inst = insts.find((i) => i.id === state.licInst);
    hist.list.forEach((l, idx) => {
      const tr = el('tr', 'clickable-row' + (state.licDetailId === l.id ? ' selected' : ''));
      tr.tabIndex = 0;
      tr.onclick = () => openLicenseDetail(l, hist.list, idx, inst);
      tr.onkeydown = (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); tr.onclick(); } };
      tr.appendChild(cell(licCode(l.id), 'mono strong'));
      const tdK = el('td');
      tdK.appendChild(document.createTextNode(licKind(hist.list, idx) + ' '));
      if (l.kind === 'trial') tdK.appendChild(el('span', 'tag-trial', 'TRIAL'));
      tr.appendChild(tdK);
      tr.appendChild(cell(`${cap(l.edition)} · ${l.seats}`));
      tr.appendChild(cell(licPeriod(l)));
      tr.appendChild(cell(fmtDay(l.created_at)));
      const tdS = el('td');
      tdS.appendChild(licStatusPill(l, inst));
      if (l.status === 'dicabut' && (l.revoked_at || l.revoked_reason)) {
        const sub = el('div', 'void-reason-sub');
        const parts = [];
        if (l.revoked_at) parts.push(fmtDayShort(l.revoked_at));
        if (l.revoked_reason) parts.push('“' + l.revoked_reason + '”');
        sub.textContent = parts.join(' · ');
        tdS.appendChild(sub);
      }
      tr.appendChild(tdS);
      const tdAct = el('td');
      if (canIssue() && l.status === 'aktif') {
        const btn = el('button', 'btn small danger', 'Void');
        btn.type = 'button';
        btn.onclick = (ev) => { ev.stopPropagation(); openVoidDialog(l, inst); };
        tdAct.appendChild(btn);
      }
      tr.appendChild(tdAct);
      body.appendChild(tr);
    });
  }

  function openVoidDialog(lic, inst) {
    const modal = $('void-modal');
    if (!modal || !lic) return;
    const instObj = state.installations.find((x) => x.id === lic.installation_id) || inst;
    const isLatest = !instObj || !instObj.latest_license || instObj.latest_license.id === lic.id;
    state.voidTarget = { lic, inst: instObj, isLatest };
    $('void-modal-title').textContent = 'Void lisensi ' + licCode(lic.id);
    const expText = lic.expires_at ? 'berakhir ' + fmtDay(lic.expires_at) : 'permanen';
    $('void-modal-sub').textContent = `${instLabel(instObj && instObj.name, lic.installation_id)} · ${cap(lic.edition)} · ${lic.seats} seat · ${expText}`;
    const warnEl = $('void-modal-warn-text');
    clearEl(warnEl);
    if (isLatest) {
      warnEl.appendChild(el('strong', '', 'Void tidak bisa dibatalkan.'));
      warnEl.appendChild(document.createTextNode(' MDM instalasi ini akan menampilkan “Dicabut” pada check-in berikutnya dan pembatasan fitur berlaku. Untuk memulihkan, Anda harus menerbitkan lisensi baru.'));
      $('void-confirm-label').textContent = 'Saya mengerti lisensi ini akan dicabut dan instalasi tidak berlisensi sampai lisensi baru diterbitkan.';
      $('void-foot-hint').textContent = 'Setelah void: tombol “Terbitkan lisensi baru” muncul di halaman ini.';
    } else {
      warnEl.appendChild(el('strong', '', 'Void tidak bisa dibatalkan.'));
      warnEl.appendChild(document.createTextNode(' Lisensi lama ini dicabut permanen dari riwayat; lisensi aktif instalasi saat ini tetap berlaku.'));
      $('void-confirm-label').textContent = 'Saya mengerti lisensi lama ini akan dicabut permanen dan dicatat di Log Audit.';
      $('void-foot-hint').textContent = 'Tindakan ini dicatat permanen di Log Audit.';
    }
    $('void-modal-error').textContent = '';
    $('void-modal-error').classList.add('hidden');
    $('void-reason').value = '';
    $('void-password').value = '';
    $('void-totp').value = '';
    $('void-confirm').checked = false;
    $('void-submit').disabled = false;
    modal.classList.remove('hidden');
    $('void-reason').focus();
  }

  function closeVoidDialog() {
    const modal = $('void-modal');
    if (!modal) return;
    modal.classList.add('hidden');
    state.voidTarget = null;
  }

  async function openLicenseDetail(l, list, idx, inst) {
    state.licDetailId = l.id;
    renderLicenseHistory();
    const box = $('license-detail');
    box.classList.remove('hidden');
    $('ld-code').textContent = licCode(l.id);
    let det = null;
    try { det = (await api('GET', '/v1/licenses/' + encodeURIComponent(l.id))).data; } catch (e) { showAlert(e.message, true); }
    if (state.licDetailId !== l.id) return;
    const lic = det ? det.license : l;
    const grid = $('ld-grid');
    clearEl(grid);
    const add = (k, v) => { grid.appendChild(el('dt', '', k)); const dd = el('dd'); if (typeof v === 'string') dd.textContent = v; else dd.appendChild(v); grid.appendChild(dd); };
    add('Kode / ID lisensi', el('span', 'mono', lic.id));
    add('Instalasi', det ? instLabel(det.installation.name, det.installation.id) + ' · ' + (det.installation.customer_name || '') : instLabel(inst && inst.name, l.installation_id));
    add('Jenis', licKind(list, idx) + (lic.kind === 'trial' ? ' (label TRIAL)' : ''));
    add('Edisi · seat', `${cap(lic.edition)} · ${lic.seats} seat`);
    add('Jangka', TERM_LABELS[lic.term] || lic.term);
    add('Masa berlaku', licPeriod(lic));
    add('Maintenance', lic.maintenance_until ? 's.d. ' + fmtDay(lic.maintenance_until) : '—');
    add('Diterbitkan', fmtDT(lic.created_at));
    add('Kunci penanda tangan', lic.key_id + ' · format v' + lic.format_version);
    add('Status', licStatusPill(lic, inst));
    const dState = det ? det.delivery_state : '';
    add('Penyaluran ke MDM', dState === 'digantikan' ? 'Digantikan lisensi yang lebih baru' : (DELIVERY_LABELS[dState] || DELIVERY_LABELS.belum_terbit)[0]);
    add('Check-in terakhir MDM', det && det.installation.last_check_in_at ? fmtDT(det.installation.last_check_in_at) + ' · ' + relTime(det.installation.last_check_in_at) : 'Belum pernah');
    if (lic.revoked_at) add('Dicabut', fmtDT(lic.revoked_at) + (lic.revoked_reason ? ' · ' + lic.revoked_reason : ''));
    const hist = $('ld-history');
    clearEl(hist);
    const events = (det ? det.history : []).map((x) => [x.at, x.kind === 'issued' ? 'Diterbitkan' : x.kind === 'revoked' ? 'Dicabut (void)' + (x.note ? ' — ' + x.note : '') : x.kind]);
    if (!det) events.push([lic.created_at, 'Diterbitkan']);
    if (lic.status === 'digantikan' && idx > 0) events.push([list[idx - 1].created_at, 'Digantikan oleh ' + licCode(list[idx - 1].id)]);
    events.sort((a, b) => new Date(a[0]) - new Date(b[0]));
    for (const [at, text] of events) hist.appendChild(h('li', '', [el('span', 'tl-at', fmtDT(at)), el('span', '', text)]));
    $('ld-copy').onclick = () => copyText(lic.id, 'ID lisensi disalin.');
    $('ld-download').onclick = async () => {
      try {
        const res = await fetch('/v1/licenses/' + encodeURIComponent(lic.id) + '/file', { credentials: 'include' });
        if (!res.ok) throw new Error('Gagal mengunduh berkas lisensi (HTTP ' + res.status + ')');
        triggerDownload('cendoryx-license-' + licCode(lic.id).toLowerCase() + '.json', JSON.parse(await res.text()));
      } catch (e) { showAlert(e.message, true); }
    };
    const canRevoke = canIssue() && !lic.revoked_at;
    $('ld-revoke-open').classList.toggle('hidden', !canRevoke);
    $('ld-revoke-open').onclick = () => openVoidDialog(lic, (det && det.installation) || inst);
    if (box.scrollIntoView) box.scrollIntoView({ block: 'nearest' });
  }

  function globalKindText(l) {
    switch (l.action_kind) {
      case 'trial': return 'Trial';
      case 'baru': return 'Baru';
      case 'ubah_edisi': return 'Ubah edisi';
      case 'tambah_seat': return 'Tambah seat';
      case 'perpanjang': return 'Perpanjang';
      default: return l.kind === 'trial' ? 'Trial' : 'Baru';
    }
  }

  function globalDeliveryPill(l) {
    switch (l.delivery_state) {
      case 'terpasang': return pill('Terpasang di MDM', 'ok');
      case 'terbit_belum_diambil': return pill('Terbit, belum diambil MDM', 'warn');
      case 'dicabut': return pill('Dicabut (void)', 'bad');
      case 'kedaluwarsa': return pill('Kedaluwarsa', '');
      case 'digantikan': return pill('Digantikan', '');
      default: return pill(l.delivery_state || '—', '');
    }
  }

  async function loadGlobalLicenses() {
    if (!state.operator) return;
    const gl = state.globalLicenses;
    if (!canIssue()) {
      gl.status = 'forbidden';
      renderGlobalLicenses();
      return;
    }
    gl.status = 'loading';
    renderGlobalLicenses();
    const qs = new URLSearchParams();
    qs.set('limit', String(gl.limit));
    qs.set('offset', String(gl.offset));
    if (gl.q) qs.set('q', gl.q);
    if (gl.filterStatus) qs.set('status', gl.filterStatus);
    if (gl.expiring) qs.set('expiring', gl.expiring);
    try {
      const res = await api('GET', '/v1/licenses?' + qs.toString());
      gl.items = res.data.licenses || [];
      gl.total = res.data.total || 0;
      gl.summary = res.data.summary || null;
      gl.status = 'ready';
      renderNavLicensesCount();
    } catch (e) {
      gl.status = e.status === 403 ? 'forbidden' : 'error';
      gl.items = [];
      gl.total = 0;
    }
    renderGlobalLicenses();
  }

  function renderGlobalLicenses() {
    const table = $('global-licenses-table');
    if (!table) return;
    const gl = state.globalLicenses;
    const body = table.querySelector('tbody');
    clearEl(body);
    const msg = $('gl-msg');
    const wrap = $('gl-wrap');
    const pager = $('gl-pager');
    const controls = $('gl-controls');
    if (controls) controls.classList.toggle('hidden', !canIssue());

    let text = '';
    if (!canIssue()) text = 'Daftar lisensi lintas pelanggan hanya tersedia untuk peran operator dan owner.';
    else if (gl.status === 'loading' && !gl.items.length) text = 'Memuat daftar lisensi…';
    else if (gl.status === 'error') text = 'Daftar lisensi gagal dimuat. Muat ulang halaman atau coba lagi.';
    else if (gl.status === 'ready' && !gl.items.length) text = (gl.q || gl.filterStatus || gl.expiring) ? 'Tidak ada lisensi yang cocok dengan filter saat ini.' : 'Belum ada lisensi yang diterbitkan.';
    msg.textContent = text;
    msg.classList.toggle('hidden', !text);
    wrap.classList.toggle('hidden', Boolean(text));
    pager.classList.add('hidden');
    if (text) return;

    for (const l of gl.items) {
      const tr = el('tr', 'clickable-row');
      tr.tabIndex = 0;
      tr.onclick = () => openGlobalLicenseDetail(l);
      tr.onkeydown = (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); tr.onclick(); } };

      const tdCode = el('td');
      const codeBtn = el('button', 'link-code', licCode(l.id));
      codeBtn.type = 'button';
      codeBtn.onclick = (ev) => { ev.stopPropagation(); openGlobalLicenseDetail(l); };
      tdCode.appendChild(codeBtn);
      tr.appendChild(tdCode);

      const tdCust = el('td');
      tdCust.appendChild(el('strong', '', l.customer_name || '—'));
      tdCust.appendChild(el('div', 'muted', instLabel(l.installation_name, l.installation_id)));
      tr.appendChild(tdCust);

      const tdKind = el('td');
      tdKind.appendChild(document.createTextNode(globalKindText(l) + ' '));
      if (l.kind === 'trial') tdKind.appendChild(el('span', 'tag-trial', 'TRIAL'));
      tr.appendChild(tdKind);

      tr.appendChild(cell(`${cap(l.edition)} · ${l.seats}`));
      tr.appendChild(cell(l.revoked_at ? '—' : l.term === 'perpetual' ? 'Permanen' : fmtDay(l.expires_at)));

      const tdSt = el('td');
      tdSt.appendChild(globalDeliveryPill(l));
      tr.appendChild(tdSt);

      body.appendChild(tr);
    }

    if (gl.total > 0) {
      const from = gl.offset + 1;
      const to = Math.min(gl.offset + gl.items.length, gl.total);
      $('gl-page-info').textContent = `Menampilkan ${from}–${to} dari ${gl.total} lisensi`;
      $('gl-prev').disabled = gl.offset <= 0;
      $('gl-next').disabled = gl.offset + gl.limit >= gl.total;
      pager.classList.toggle('hidden', gl.total <= gl.limit && gl.offset === 0);
    }
  }

  async function openGlobalLicenseDetail(l) {
    navigate('customer/' + l.customer_id);
    state.licInst = l.installation_id;
    state.licDetailId = l.id;
    showCTab('licenses');
    const [directRes] = await Promise.all([
      api('GET', '/v1/installations/' + encodeURIComponent(l.installation_id) + '/licenses').catch(() => null),
      refreshLiveResources({ reloadCustomerLicenses: false }).catch(() => false)
    ]);
    if (directRes && directRes.data) {
      state.licHist[l.installation_id] = { status: 'ready', list: directRes.data.licenses || [] };
    }
    await loadCustomerLicenses();
    if (state.customerFilter !== l.customer_id || state.cTab !== 'licenses') return;
    const hist = state.licHist[l.installation_id];
    const inst = state.installations.find((x) => x.id === l.installation_id);
    if (hist && hist.list.length) {
      const idx = hist.list.findIndex((x) => x.id === l.id);
      if (idx >= 0) openLicenseDetail(hist.list[idx], hist.list, idx, inst);
    }
  }

  // ---- Wizard "Terbitkan Lisensi" ---------------------------------------------------------
  const KINDS = [
    { id: 'new', label: 'Baru', desc: 'Lisensi untuk instalasi yang belum atau tidak lagi berlisensi (belum ada, dicabut, atau kedaluwarsa).' },
    { id: 'renew', label: 'Perpanjang', desc: 'Sambung masa berlaku dari tanggal berakhir sekarang; seat dan edisi bisa disesuaikan.' },
    { id: 'seats', label: 'Tambah seat', desc: 'Naikkan kuota perangkat sekarang; masa berlaku tetap. Terbit sebagai lisensi baru yang menggantikan.' },
    { id: 'edition', label: 'Ubah edisi', desc: 'Naikkan ke edisi yang lebih tinggi; seat dan masa berlaku tetap.' },
    { id: 'trial', label: 'Trial 1 bulan', trial: true, desc: 'Hanya untuk instalasi tanpa lisensi dan hanya sekali per instalasi. Berlaku 1 bulan, diberi label TRIAL.' }
  ];
  const PERIODS = [['1', '1 bulan'], ['3', '3 bulan'], ['6', '6 bulan'], ['12', '12 bulan'], ['24', '24 bulan'], ['36', '36 bulan'], ['perpetual', 'Permanen (pemeliharaan 12 bulan)']];

  function wizInst() { return state.installations.find((i) => i.id === (state.wiz && state.wiz.instId)) || null; }

  // Returns [available, reason]. Unavailable options stay visible, dimmed, with the reason.
  function kindAvailability(kind, inst) {
    const l = inst && inst.latest_license;
    const name = inst ? instLabel(inst.name, inst.id) : 'Instalasi';
    switch (kind) {
      case 'new': return isLive(inst) ? [false, name + ' sudah berlisensi aktif. Pakai Perpanjang, Tambah seat, atau Ubah edisi.'] : [true, ''];
      case 'renew': return !l ? [false, name + ' belum punya lisensi.'] : l.revoked_at ? [false, 'Lisensi ' + name + ' sudah dicabut. Pakai Baru.'] : [true, ''];
      case 'seats': return isLive(inst) ? [true, ''] : [false, name + ' tidak punya lisensi aktif.'];
      case 'edition': return !isLive(inst) ? [false, name + ' tidak punya lisensi aktif.'] : l.edition === 'enterprise' ? [false, 'Sudah di edisi tertinggi (Enterprise).'] : [true, ''];
      default: return l ? [false, name + ' sudah pernah berlisensi; trial hanya untuk instalasi tanpa lisensi dan hanya sekali.'] : [true, ''];
    }
  }

  function openWizard(init) {
    const inst = init && init.instId ? state.installations.find((i) => i.id === init.instId) : null;
    const customerId = (init && init.customerId) || (inst && inst.customer_id) || state.customerFilter || '';
    state.wiz = { step: 1, customerId, instId: inst ? inst.id : '', kind: (init && init.kind) || '', pendingInstId: !inst && init && init.instId ? init.instId : '', pendingKind: !inst && init && init.kind ? init.kind : '', seats: 10, edition: 'professional', period: '12', addMonths: '12', delta: 10, result: null, busy: false };
    if (inst && init.kind) {
      state.wiz.step = 2;
      seedWizard(inst);
    }
    navigate('issue');
  }

  function seedWizard(inst) {
    const l = inst && inst.latest_license;
    const w = state.wiz;
    w.seats = l ? l.seats : 10;
    w.edition = l ? l.edition : 'professional';
    if (w.kind === 'edition' && l) w.edition = EDITIONS[Math.min(EDITIONS.indexOf(l.edition) + 1, 2)];
  }

  // The request and the preview come from one computation so the diff can never promise a
  // date the server will not sign.
  function wizPlan() {
    const w = state.wiz;
    const inst = wizInst();
    const l = inst && inst.latest_license;
    const now = new Date();
    const baseEnd = l ? new Date(l.expires_at || l.maintenance_until || now) : now;
    const keepFrom = baseEnd > now ? baseEnd : now;
    let seats = Number(w.seats); let edition = w.edition; let term = 'annual'; let months = 12; let maint = 0;
    let end;
    if (w.kind === 'trial') { term = 'monthly'; months = 1; end = addMonths(now, 1); }
    else if (w.kind === 'new') {
      if (w.period === 'perpetual') { term = 'perpetual'; months = 0; maint = 12; end = addMonths(now, 12); }
      else { months = Number(w.period); term = months < 12 ? 'monthly' : 'annual'; end = addMonths(now, months); }
    } else {
      term = l ? l.term : 'annual';
      let target = keepFrom;
      if (w.kind === 'renew') target = addMonths(keepFrom, Number(w.addMonths));
      if (w.kind === 'seats') { seats = (l ? l.seats : 0) + Number(w.delta); edition = l ? l.edition : edition; }
      if (w.kind === 'edition') seats = l ? l.seats : seats;
      const m = monthsCover(now, target);
      if (w.kind === 'renew' && term !== 'perpetual') term = m >= 12 ? 'annual' : 'monthly';
      if (term === 'perpetual') { months = 0; maint = m; } else months = m;
      end = addMonths(now, m);
    }
    return { seats, edition, term, months, maint, end, kind: w.kind };
  }

  function wizBody() {
    const w = state.wiz;
    const body = $('lw-body');
    clearEl(body);
    const fld = (label, node, help) => h('div', 'field', [h('label', '', label), node, help ? el('span', 'muted', help) : null]);
    const sel = (opts, val, onch) => { const s = el('select'); for (const [v, t] of opts) { const o = el('option', '', t); o.value = v; s.appendChild(o); } s.value = val; s.onchange = () => onch(s.value); return s; };
    const num = (val, min, max, onch) => { const i = el('input', 'tnum'); i.type = 'number'; i.min = min; i.max = max; i.value = val; i.oninput = () => onch(i.value); return i; };
    if (w.step === 1) {
      const actives = state.customers.filter((c) => c.active);
      if (!w.customerId && actives[0]) w.customerId = actives[0].id;
      const csel = sel(actives.map((c) => [c.id, c.name]), w.customerId, (v) => { w.customerId = v; w.instId = ''; w.kind = ''; wizBody(); });
      const insts = state.installations.filter((i) => i.customer_id === w.customerId);
      const list = el('div', 'opt-list');
      for (const i of insts) {
        const l = i.latest_license;
        const row = el('label', 'opt inst-opt' + (w.instId === i.id ? ' on' : ''));
        const r = el('input'); r.type = 'radio'; r.name = 'lw-inst'; r.value = i.id; r.checked = w.instId === i.id;
        r.onchange = () => { w.instId = i.id; w.kind = ''; seedWizard(i); wizBody(); };
        const t = h('div', 'opt-t', [
          h('div', '', [el('strong', '', instLabel(i.name, i.id)), el('span', 'mono muted', ' ' + shortId(i.id))]),
          el('div', 'muted', l ? `Lisensi saat ini: ${licCode(l.id)} ${cap(l.edition)} · ${l.seats} seat · ${l.revoked_at ? 'dicabut' : l.expires_at ? 'berakhir ' + fmtDay(l.expires_at) : 'permanen'}` : 'Belum ada lisensi')
        ]);
        row.appendChild(r); row.appendChild(t); row.appendChild(deliveryPill(i));
        list.appendChild(row);
      }
      if (!insts.length) list.appendChild(el('p', 'empty-state', actives.length ? 'Pelanggan ini belum punya instalasi. Buat kode registrasi di halaman pelanggan, atau pakai kode aktivasi / file offline.' : 'Belum ada pelanggan aktif. Tambahkan pelanggan dari menu Pelanggan.'));
      const top = el('div', 'form-grid-2');
      top.appendChild(fld('Pelanggan', csel));
      top.appendChild(h('div', 'field', [h('label', '', 'Instalasi'), el('span', 'muted', insts.length ? insts.length + ' instalasi — pilih satu' : '—')]));
      body.appendChild(top);
      body.appendChild(list);
      const alt = el('p', 'muted mt-sm');
      alt.appendChild(el('span', '', 'Instalasi yang belum terdaftar? Gunakan '));
      const a = el('button', 'btn small link-btn', 'kode aktivasi atau file offline');
      a.type = 'button'; a.onclick = () => navigate('activate');
      alt.appendChild(a);
      body.appendChild(alt);
    } else if (w.step === 2) {
      const inst = wizInst();
      const list = el('div', 'opt-grid');
      for (const k of KINDS) {
        const [ok, why] = kindAvailability(k.id, inst);
        const row = el('label', 'opt' + (ok ? '' : ' dim') + (w.kind === k.id ? ' on' : ''));
        const r = el('input'); r.type = 'radio'; r.name = 'lw-kind'; r.disabled = !ok; r.checked = w.kind === k.id;
        r.onchange = () => { w.kind = k.id; seedWizard(inst); wizBody(); };
        const t = el('div', 'opt-t');
        t.appendChild(el('strong', '', k.label));
        if (k.trial) t.appendChild(el('span', 'tag-trial', 'TRIAL'));
        t.appendChild(el('div', 'muted', k.desc));
        if (!ok) t.appendChild(el('div', 'muted why', 'Tidak tersedia: ' + why));
        row.appendChild(r); row.appendChild(t);
        list.appendChild(row);
      }
      body.appendChild(list);
    } else if (w.step === 3) {
      const inst = wizInst();
      const l = inst && inst.latest_license;
      const g = el('div', 'form-grid-3');
      const kind = w.kind;
      if (kind === 'seats') {
        g.appendChild(fld('Tambah seat', num(w.delta, 1, 1000000, (v) => { w.delta = v; wizPreview(); }), 'Seat sekarang ' + (l ? l.seats : 0) + ' · terpakai ' + (inst ? inst.seats_used || 0 : 0)));
      } else if (kind === 'edition') {
        const higher = EDITIONS.slice(EDITIONS.indexOf(l.edition) + 1);
        g.appendChild(fld('Edisi baru', sel(higher.map((e) => [e, cap(e)]), w.edition, (v) => { w.edition = v; wizPreview(); }), 'Hanya naik edisi. Sekarang: ' + cap(l.edition)));
      } else {
        g.appendChild(fld('Jumlah seat', num(w.seats, 1, 1000000, (v) => { w.seats = v; wizPreview(); }), l ? 'Seat sekarang ' + l.seats + ' · terpakai ' + (inst.seats_used || 0) : ''));
        g.appendChild(fld('Edisi', sel(EDITIONS.map((e) => [e, cap(e)]), w.edition, (v) => { w.edition = v; wizPreview(); })));
        if (kind === 'trial') g.appendChild(fld('Masa berlaku', sel([['1', '1 bulan (Trial)']], '1', () => {})));
        else if (kind === 'renew') g.appendChild(fld('Tambah masa berlaku', sel(PERIODS.slice(0, 6).map(([v, t]) => [v, '+ ' + t]), w.addMonths, (v) => { w.addMonths = v; wizPreview(); }), l && l.term === 'perpetual' ? 'Menambah masa pemeliharaan' : ''));
        else g.appendChild(fld('Masa berlaku', sel(PERIODS, w.period, (v) => { w.period = v; wizPreview(); })));
      }
      body.appendChild(g);
      if (kind !== 'new' && kind !== 'trial') body.appendChild(el('div', 'notice info mt-sm', 'Masa berlaku dihitung dalam bulan penuh sejak tanggal terbit. Tanggal berakhir disambung dari lisensi sekarang dan dibulatkan ke atas ke bulan penuh, jadi bisa maju hingga sebulan.' + (l && l.kind === 'trial' ? ' Trial yang diperpanjang/diubah menjadi lisensi reguler (bukan trial).' : '')));
      const pv = el('div', 'notice mt-sm');
      pv.id = 'lw-preview';
      body.appendChild(pv);
      wizPreview();
    } else {
      wizSummary(body);
    }
  }

  function wizPreview() {
    const pv = $('lw-preview');
    if (!pv) return;
    const p = wizPlan();
    const inst = wizInst();
    const bad = !(Number(p.seats) >= 1 && Number(p.seats) <= 1000000);
    const used = inst ? inst.seats_used || 0 : 0;
    pv.className = 'notice mt-sm' + (!bad && p.seats < used ? ' warn' : ' info');
    pv.textContent = bad ? 'Jumlah seat harus 1 sampai 1.000.000.' :
      (p.term === 'perpetual' ? 'Pemeliharaan sampai ' : 'Berakhir ') + fmtDay(p.end.toISOString()) + '. ' +
      (p.seats < used ? `Seat ${p.seats} lebih kecil dari ${used} perangkat terdaftar.` : `Seat ${p.seats} cukup untuk ${used} perangkat terdaftar (sisa ${p.seats - used}).`);
  }

  function wizSummary(body) {
    const w = state.wiz;
    const inst = wizInst();
    const l = inst.latest_license;
    const p = wizPlan();
    const k = KINDS.find((x) => x.id === w.kind);
    const cust = state.customers.find((c) => c.id === w.customerId);
    body.appendChild(el('p', '', 'Periksa perubahan di bawah. Setelah diterbitkan, lisensi tidak dapat diubah — hanya bisa dicabut (void) lalu diterbitkan ulang.'));
    const t = el('table', 'diff-table');
    const thead = el('thead'); const hr = el('tr');
    for (const x of ['Item', 'Sekarang' + (l ? ' (' + licCode(l.id) + ')' : ''), '', 'Lisensi baru']) hr.appendChild(el('th', '', x));
    thead.appendChild(hr); t.appendChild(thead);
    const tb = el('tbody');
    const endLabel = p.term === 'perpetual' ? 'Pemeliharaan' : 'Berakhir';
    const curEnd = l ? fmtDay(l.expires_at || l.maintenance_until) : '—';
    const rows = [
      ['Pelanggan', cust ? cust.name : '—', cust ? cust.name : '—'],
      ['Instalasi', instLabel(inst.name, inst.id), instLabel(inst.name, inst.id)],
      ['Jenis', '—', k.label + (p.kind === 'trial' ? ' (TRIAL)' : (l && l.kind === 'trial' ? ' (Konversi Trial → Reguler)' : ''))],
      ['Edisi', l ? cap(l.edition) : '—', cap(p.edition)],
      ['Seat', l ? String(l.seats) : '—', String(p.seats) + (l && l.seats === Number(p.seats) ? ' (tidak berubah)' : '')],
      [endLabel, curEnd, fmtDay(p.end.toISOString())]
    ];
    for (const [item, a, b] of rows) {
      const tr = el('tr');
      tr.appendChild(el('td', 'muted', item));
      tr.appendChild(el('td', a !== b && a !== '—' && item !== 'Jenis' ? 'was' : '', a));
      tr.appendChild(el('td', 'arrow', '→'));
      tr.appendChild(el('td', 'now', b));
      tb.appendChild(tr);
    }
    t.appendChild(tb);
    const wrap = el('div', 'table-wrap');
    wrap.appendChild(t);
    body.appendChild(wrap);
    const used = inst.seats_used || 0;
    if (p.seats < used) body.appendChild(el('div', 'notice warn mt-sm', `Seat ${p.seats} lebih kecil dari ${used} perangkat terdaftar; MDM akan membatasi penambahan perangkat baru.`));
    body.appendChild(el('div', 'notice mt-sm', 'Setelah terbit, status instalasi menjadi “Terbit, belum diambil MDM” sampai MDM check-in berikutnya.'));
  }

  function wizValidate() {
    const w = state.wiz;
    const inst = wizInst();
    if (w.step === 1) return !w.customerId ? 'Pilih pelanggan.' : !inst ? 'Pilih satu instalasi.' : '';
    if (w.step === 2) {
      if (!w.kind) return 'Pilih jenis lisensi.';
      const [ok, why] = kindAvailability(w.kind, inst);
      return ok ? '' : why;
    }
    if (w.step === 3) {
      const p = wizPlan();
      if (!Number.isInteger(Number(p.seats)) || p.seats < 1 || p.seats > 1000000) return 'Jumlah seat harus bilangan bulat 1 sampai 1.000.000.';
      if (w.kind === 'seats' && !(Number.isInteger(Number(w.delta)) && Number(w.delta) >= 1)) return 'Tambahan seat minimal 1.';
      if (w.kind === 'edition' && EDITIONS.indexOf(w.edition) <= EDITIONS.indexOf(inst.latest_license.edition)) return 'Pilih edisi yang lebih tinggi.';
    }
    return '';
  }

  function renderWizard() {
    const w = state.wiz;
    if (!w) return;
    const done = Boolean(w.result);
    $('lw-flow').classList.toggle('hidden', done);
    $('lw-done').classList.toggle('hidden', !done);
    if (done) { renderWizardDone(); return; }
    document.querySelectorAll('#lw-stepper [data-step]').forEach((li) => {
      const n = Number(li.dataset.step);
      li.classList.toggle('active', n === w.step);
      li.classList.toggle('done', n < w.step);
      li.firstElementChild.textContent = n < w.step ? '✓' : String(n);
    });
    $('lw-title').textContent = ['Pelanggan & instalasi', 'Jenis lisensi', 'Seat, edisi & masa berlaku', 'Ringkasan & terbit'][w.step - 1];
    wizError('');
    $('lw-count').textContent = 'Langkah ' + w.step + ' dari 4';
    $('lw-back').textContent = w.step === 1 ? 'Batal' : '‹ Kembali';
    const next = $('lw-next');
    next.textContent = w.step === 4 ? '✓ Terbitkan lisensi' : 'Lanjut';
    next.disabled = w.busy;
    wizBody();
  }

  function wizError(msg) { const e = $('lw-error'); e.textContent = msg; e.classList.toggle('hidden', !msg); }

  function wizBack() {
    const w = state.wiz;
    if (w.step > 1) { w.step--; renderWizard(); return; }
    navigate(w.customerId ? 'customer/' + w.customerId : 'overview');
  }

  async function wizNext() {
    const w = state.wiz;
    const err = wizValidate();
    if (err) { wizError(err); return; }
    wizError('');
    if (w.step < 4) { w.step++; renderWizard(); return; }
    if (w.busy) return;
    const p = wizPlan();
    w.busy = true; $('lw-next').disabled = true;
    try {
      const body = { seats: Number(p.seats), edition: p.edition, term: p.term, months: p.months, maintenance_months: p.maint };
      if (p.kind === 'trial') body.kind = 'trial';
      const res = await api('POST', '/v1/installations/' + encodeURIComponent(w.instId) + '/licenses', body);
      w.result = res.data;
      state.licHist = {};
      if (state.voidBanner && state.voidBanner.instId === w.instId) state.voidBanner = null;
      await loadAll().catch(() => {});
      renderWizard();
    } catch (e) {
      wizError(e.code === 'trial_not_allowed' ? 'Trial hanya untuk instalasi tanpa lisensi dan hanya sekali per instalasi.' : e.message);
    } finally {
      w.busy = false; $('lw-next').disabled = false;
    }
  }

  function renderWizardDone() {
    const w = state.wiz;
    const lic = w.result;
    const box = $('lw-done');
    clearEl(box);
    const inst = wizInst();
    box.appendChild(el('div', 'done-ico', '✓'));
    box.appendChild(el('h2', 'center', 'Lisensi ' + licCode(lic.id) + ' diterbitkan'));
    box.appendChild(el('p', 'muted center', `${instLabel(inst && inst.name, w.instId)} · ${cap(lic.edition)} · ${lic.seats} seat · ${lic.expires_at ? 'berlaku sampai ' + fmtDay(lic.expires_at) : 'permanen'}${lic.kind === 'trial' ? ' · TRIAL' : ''}`));
    const row = el('div', 'center');
    row.appendChild(pill('Terbit, belum diambil MDM', 'warn'));
    row.appendChild(el('span', 'muted', ' MDM akan mengambilnya saat check-in berikutnya'));
    box.appendChild(row);
    const idRow = el('div', 'row-actions center mt-sm');
    const codeBtn = el('button', 'btn small mono', licCode(lic.id) + ' — lihat detail');
    codeBtn.type = 'button';
    codeBtn.onclick = () => openIssuedDetail(lic);
    const cp = el('button', 'btn small', 'Salin ID lisensi'); cp.type = 'button'; cp.onclick = () => copyText(lic.id, 'ID lisensi disalin.');
    const dl = el('button', 'btn small', 'Unduh berkas'); dl.type = 'button';
    dl.onclick = () => triggerDownload('cendoryx-license-' + licCode(lic.id).toLowerCase() + '.json', typeof lic.signed_file === 'string' ? JSON.parse(lic.signed_file) : lic.signed_file);
    for (const b of [codeBtn, cp, dl]) idRow.appendChild(b);
    box.appendChild(idRow);
    const act = el('div', 'row-actions center mt-md');
    const a1 = el('button', 'btn primary', 'Lihat riwayat lisensi'); a1.type = 'button'; a1.onclick = () => openIssuedDetail(lic);
    const a2 = el('button', 'btn', 'Kembali ke Ringkasan'); a2.type = 'button'; a2.onclick = () => navigate('overview');
    act.appendChild(a1); act.appendChild(a2);
    box.appendChild(act);
  }

  async function openIssuedDetail(lic) {
    const inst = state.installations.find((i) => i.id === lic.installation_id);
    navigate('customer/' + (inst ? inst.customer_id : state.wiz.customerId));
    state.licInst = lic.installation_id;
    showCTab('licenses');
    await loadCustomerLicenses();
    const hist = state.licHist[lic.installation_id];
    const idx = hist ? hist.list.findIndex((x) => x.id === lic.id) : -1;
    if (idx >= 0) openLicenseDetail(hist.list[idx], hist.list, idx, inst);
  }

  // Hash router (no dependencies). Route = "name" or "customer/<id>". `nav` is the sidebar item
  // highlighted; `panels` are the existing sections shown for that page.
  const ROUTES = {
    overview: { nav: 'overview', panels: ['tab-overview'], title: 'Ringkasan', sub: 'Kondisi lisensi dan instalasi MDM saat ini.', issue: true },
    customers: { nav: 'customers', panels: ['tab-customers'], title: 'Pelanggan', sub: 'Organisasi pelanggan, instalasi, dan lisensinya.', issue: true },
    customer: { nav: 'customers', panels: ['tab-installations'], title: 'Detail Pelanggan', sub: 'Instalasi, kode registrasi, dan lisensi pelanggan.', crumbs: [['Pelanggan', 'customers']], issue: true },
    issue: { nav: 'customers', panels: ['tab-wizard'], title: 'Terbitkan Lisensi', sub: 'Empat langkah: instalasi, jenis, seat dan masa berlaku, lalu ringkasan.', kicker: 'WIZARD' },
    licenses: { nav: 'licenses', panels: ['tab-licenses-global'], title: 'Lisensi', sub: 'Semua lisensi lintas pelanggan. Untuk riwayat per instalasi, buka detail pelanggan.', issue: true },
    activate: { nav: 'customers', panels: ['tab-licenses'], title: 'Kode aktivasi & file offline', sub: 'Untuk instalasi yang belum terdaftar atau tidak bisa terhubung langsung.', crumbs: [['Pelanggan', 'customers']] },
    security: { nav: 'security', panels: ['tab-operators', 'tab-keys'], title: 'Keamanan', sub: 'Operator konsol dan kunci otoritas penanda tangan lisensi.' },
    releases: { nav: 'releases', panels: ['tab-releases'], title: 'Rilis', sub: 'Paket rilis MDM yang ditandatangani.' },
    settings: { nav: 'settings', panels: ['tab-settings'], title: 'Pengaturan', sub: '2FA saya, paket pemulihan, backup, dan pembaruan server.' },
    audit: { nav: 'audit', panels: ['tab-audit'], title: 'Log Audit', sub: 'Jejak tindakan operator dan sistem.' }
  };
  let hashSuppress = false;

  function syncCustomerDetail() {
    const c = state.customers.find((x) => x.id === state.customerFilter);
    if (c) for (const selId of ['code-customer', 'reg-code-customer']) if ([...$(selId).options].some((o) => o.value === c.id)) $(selId).value = c.id;
  }

  function navigate(path, focus = true) {
    const [name0, arg] = String(path).split('/');
    let name = ROUTES[name0] ? name0 : 'overview';
    const buttons = [...document.querySelectorAll('#nav-tabs [data-tab]')];
    const navBtn = (n) => buttons.find((b) => b.dataset.tab === n && !b.classList.contains('hidden'));
    // Fake/limited DOMs in tests have no nav buttons; real consoles always do.
    if (buttons.length && !navBtn(ROUTES[name].nav)) name = 'overview';
    if ((name === 'issue' || name === 'activate') && !canIssue()) name = 'overview';
    const route = ROUTES[name];
    const isOwner = state.operator?.role === 'owner';
    chooseMethod('');
    const prevCustomer = state.customerFilter;
    state.customerFilter = name === 'customer' && arg ? arg : '';
    if (name === 'customer' && prevCustomer !== state.customerFilter) { state.licDetailId = ''; state.cTab = 'installs'; if (state.voidBanner && state.voidBanner.customerId !== state.customerFilter) state.voidBanner = null; $('license-detail').classList.add('hidden'); selectInstallation(''); }
    if (name === 'issue') { if (!state.wiz) state.wiz = { step: 1, customerId: '', instId: '', kind: '', seats: 10, edition: 'professional', period: '12', addMonths: '12', delta: 10, result: null, busy: false }; renderWizard(); }
    if (name === 'customer') { renderInstallationsByCustomer(); renderRegistrationCodes(); syncCustomerDetail(); renderCustomerDetail(); showCTab(state.cTab); }
    if (name === 'licenses') { renderGlobalLicenses(); void loadGlobalLicenses(); }
    if (consoleStatus === 'ready' && state.operator && ['overview', 'customers', 'customer', 'issue'].includes(name)) {
      void refreshLiveResources({ reloadCustomerLicenses: name === 'customer' && state.cTab === 'licenses' }).catch(() => {});
    }
    for (const other of buttons) {
      const on = other.dataset.tab === route.nav;
      other.classList.toggle('active', on);
      if (on) other.setAttribute('aria-current', 'page');
      else other.removeAttribute('aria-current');
    }
    document.querySelectorAll('.tab-panel').forEach((p) => {
      const show = route.panels.includes(p.id) && (p.id !== 'tab-operators' || isOwner);
      p.classList.toggle('hidden', !show);
    });
    const cust = name === 'customer' ? state.customers.find((c) => c.id === arg) : null;
    $('section-title').textContent = cust ? cust.name : route.title;
    $('section-sub').textContent = cust ? [cust.contact_name, cust.contact_email, cust.notes].filter(Boolean).join(' · ') || route.sub : route.sub || '';
    // Breadcrumb: group label › parent pages › current page (parents are links).
    const crumb = $('breadcrumb');
    clearEl(crumb);
    const groupLabel = route.kicker || buttons.find((b) => b.dataset.tab === route.nav)?.closest('.nav-group')?.querySelector('.nav-label')?.textContent.trim() || 'OPERASIONAL';
    crumb.appendChild(el('span', 'label-mech', groupLabel));
    let crumbs = route.crumbs || [];
    if (name === 'issue') {
      const wc = state.wiz && state.customers.find((c) => c.id === state.wiz.customerId);
      crumbs = [['Pelanggan', 'customers']].concat(wc ? [[wc.name, 'customer/' + wc.id]] : []);
    }
    for (const [label, target] of crumbs) {
      crumb.appendChild(el('span', 'crumb-sep', '›'));
      const a = el('button', 'crumb-link', label);
      a.type = 'button';
      a.dataset.go = target;
      crumb.appendChild(a);
    }
    if (name === 'issue' || route.crumbs) {
      crumb.appendChild(el('span', 'crumb-sep', '›'));
      crumb.appendChild(el('span', 'crumb-current', cust ? cust.name : route.title));
    }
    $('header-issue').classList.toggle('hidden', !(route.issue && ['owner', 'operator'].includes(state.operator?.role)));
    const hash = '#' + (name === 'customer' && arg ? 'customer/' + arg : name);
    if (window.location && window.location.hash !== hash) {
      hashSuppress = true;
      window.location.hash = hash;
    }
    if (focus) $('section-title').focus();
  }

  if (window.addEventListener) {
    window.addEventListener('hashchange', () => {
      if (hashSuppress) { hashSuppress = false; return; }
      if (state.operator) navigate((window.location.hash || '').replace(/^#\/?/, ''), false);
    });
  }

  $('console-view').addEventListener('click', (ev) => {
    const button = ev.target.closest('button[data-tab], button[data-go], button[data-method], button[data-ctab], button[data-ctab-go]');
    if (!button || button.disabled) return;
    if (button.dataset.ctab || button.dataset.ctabGo) showCTab(button.dataset.ctab || button.dataset.ctabGo);
    else if (button.dataset.go === 'issue') openWizard({ customerId: state.customerFilter });
    else if (button.dataset.method) {
      chooseMethod(button.dataset.method);
      $(method + '-customer').focus();
    } else navigate(button.dataset.tab || button.dataset.go);
  });
  $('license-back').addEventListener('click', () => {
    chooseMethod('');
    document.querySelector('[data-method]').focus();
  });
  $('customer-add-open').addEventListener('click', () => { $('customer-add-card').classList.remove('hidden'); $('cust-name').focus(); });
  $('customer-add-close').addEventListener('click', () => $('customer-add-card').classList.add('hidden'));
  $('customer-search').addEventListener('input', renderCustomers);
  $('retry-console').addEventListener('click', () => loadAll().catch(() => {}));
  $('copy-activation-code').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('generated-code').textContent);
      showAlert('Kode disalin.', false);
    } catch { showAlert('Clipboard tidak tersedia. Pilih teks kode dan salin manual.', true); }
  });
  $('inst-task-action').addEventListener('change', syncTaskActionFields);
  $('inst-task-form').addEventListener('submit', proposeInstallationTask);
  syncTaskActionFields();
  for (const btn of document.querySelectorAll('[data-inst-tab]')) {
    btn.addEventListener('click', () => switchInstallTab(btn.dataset.instTab));
  }
  $('installation-detail-close').addEventListener('click', () => selectInstallation(''));
  $('copy-authority-fingerprint').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(state.authorityFingerprint || '');
      showAlert('Fingerprint disalin. Bandingkan melalui kanal tepercaya.', false);
    } catch { showAlert('Clipboard tidak tersedia. Pilih teks fingerprint dan salin manual.', true); }
  });
  if ($('copy-keys-authority-fingerprint')) {
    $('copy-keys-authority-fingerprint').addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(state.authorityFingerprint || '');
        showAlert('Fingerprint disalin. Bandingkan melalui kanal tepercaya.', false);
      } catch { showAlert('Clipboard tidak tersedia. Pilih teks fingerprint dan salin manual.', true); }
    });
  }
  $('copy-registration-code').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('reg-code-value').textContent);
      showAlert('Kode registrasi disalin.', false);
    } catch { showAlert('Clipboard tidak tersedia. Pilih teks kode dan salin manual.', true); }
  });
  $('reg-code-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    if (consoleStatus !== 'ready' || !['owner', 'operator'].includes(state.operator?.role)) return;
    const submit = ev.currentTarget.querySelector('button[type="submit"]');
    if (submit.disabled) return;
    submit.disabled = true;
    clearAlert();
    $('reg-code-result').classList.add('hidden');
    $('reg-code-value').textContent = '';
    try {
      const res = await api('POST', '/v1/registration-codes', {
        customer_id: $('reg-code-customer').value,
        label: $('reg-code-label').value,
        valid_minutes: Number($('reg-code-valid-minutes').value)
      });
      $('reg-code-value').textContent = res.data.code;
      $('reg-code-result').classList.remove('hidden');
      showAlert('Kode registrasi dibuat. Salin sekarang; kode tidak ditampilkan lagi.', false);
      $('reg-code-label').value = '';
      await loadAll().catch(() => {});
    } catch (e) {
      showAlert(e.message, true);
    } finally {
      submit.disabled = false;
    }
  });
  $('download-offline-license').addEventListener('click', () => {
    const json = $('offline-license-json').textContent;
    if (json) triggerDownload('cendoryx-license.json', JSON.parse(json));
  });
  $('offline-req-json').addEventListener('input', () => { $('offline-req-file').value = ''; });
  $('offline-req-file').addEventListener('change', () => { $('offline-req-json').value = ''; });

  $('customer-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      await api('POST', '/v1/customers', {
        name: $('cust-name').value,
        contact_name: $('cust-contact').value,
        contact_email: $('cust-email').value,
        notes: $('cust-notes').value
      });
      $('customer-form').reset();
      $('customer-add-card').classList.add('hidden');
      showAlert('Pelanggan disimpan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('code-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    if (method !== 'code' || consoleStatus !== 'ready' || !['owner', 'operator'].includes(state.operator?.role)) return;
    const submit = ev.currentTarget.querySelector('button[type="submit"]');
    if (submit.disabled) return;
    submit.disabled = true;
    clearIssueResults();
    const requestGeneration = generation;
    clearAlert();
    try {
      const res = await api('POST', '/v1/activation-codes', {
        customer_id: $('code-customer').value,
        label: $('code-label').value,
        seats: Number($('code-seats').value),
        edition: $('code-edition').value,
        term: $('code-term').value,
        duration_months: Number($('code-months').value),
        valid_hours: Number($('code-valid-hours').value)
      });
      if (requestGeneration !== generation) return;
      $('generated-code').textContent = res.data.code;
      $('code-result').classList.remove('hidden');
      showAlert('Kode aktivasi dibuat.', false);
      await loadAll().catch(() => {});
    } catch (e) {
      if (requestGeneration === generation) showAlert(e.message, true);
    } finally {
      submit.disabled = false;
    }
  });

  $('lw-back').addEventListener('click', wizBack);
  $('lw-next').addEventListener('click', wizNext);
  $('ld-close').addEventListener('click', () => { state.licDetailId = ''; $('license-detail').classList.add('hidden'); renderLicenseHistory(); });
  $('lic-hist-inst').addEventListener('change', () => { state.licInst = $('lic-hist-inst').value; state.licDetailId = ''; $('license-detail').classList.add('hidden'); renderLicenseHistory(); });

  $('pin-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const id = $('pin-inst-id').value;
      const version = $('pin-version').value.trim();
      await api('PUT', '/v1/installations/' + encodeURIComponent(id) + '/pin', { version });
      $('pin-panel').classList.add('hidden');
      showAlert(version ? ('Instalasi di-pin ke v' + version + '.') : 'Pin versi dilepas.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });
  $('pin-cancel').addEventListener('click', () => $('pin-panel').classList.add('hidden'));

  $('rekey-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const id = $('rekey-inst-id').value;
      const file = $('rekey-req-file').files[0];
      if (file && file.size > 128 * 1024) throw new Error('File permintaan JSON maksimal 128 KiB.');
      const source = file ? await file.text() : $('rekey-req-json').value.trim();
      const body = {
        customer_id: $('rekey-customer').value,
        reason: $('rekey-reason').value.trim(),
        password: $('rekey-password').value,
        totp_code: $('rekey-totp').value.trim()
      };
      if (source) {
        let parsedReq;
        try { parsedReq = JSON.parse(source); } catch { throw new Error('File permintaan offline bukan JSON yang valid.'); }
        if (!parsedReq || typeof parsedReq !== 'object' || Array.isArray(parsedReq)) throw new Error('Isi file permintaan JSON tidak valid.');
        body.offline_request = parsedReq;
      } else {
        body.public_key = $('rekey-public-key').value.trim();
        body.key_fingerprint = $('rekey-fingerprint').value.trim();
      }
      await api('POST', '/v1/installations/' + encodeURIComponent(id) + '/rekey', body);
      $('rekey-panel').classList.add('hidden');
      $('rekey-password').value = '';
      $('rekey-totp').value = '';
      showAlert('Identitas instalasi berhasil di-rekey.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });
  $('rekey-cancel').addEventListener('click', () => {
    $('rekey-panel').classList.add('hidden');
    $('rekey-password').value = '';
    $('rekey-totp').value = '';
  });
  $('rekey-req-json').addEventListener('input', () => { $('rekey-req-file').value = ''; });
  $('rekey-req-file').addEventListener('change', () => { $('rekey-req-json').value = ''; });

  $('offline-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    if (method !== 'offline' || consoleStatus !== 'ready' || !['owner', 'operator'].includes(state.operator?.role)) return;
    const submit = ev.currentTarget.querySelector('button[type="submit"]');
    if (submit.disabled) return;
    submit.disabled = true;
    clearIssueResults();
    const requestGeneration = generation;
    clearAlert();
    try {
      const file = $('offline-req-file').files[0];
      if (file && file.size > 128 * 1024) throw new Error('File permintaan JSON maksimal 128 KiB.');
      const source = file ? await file.text() : $('offline-req-json').value;
      let parsedReq;
      try { parsedReq = JSON.parse(source); } catch { throw new Error('File permintaan bukan JSON yang valid. Unduh ulang dari MDM.'); }
      if (!parsedReq || typeof parsedReq !== 'object' || Array.isArray(parsedReq)) throw new Error('Isi file permintaan JSON tidak valid.');
      if (requestGeneration !== generation) return;
      const term = $('offline-term').value;
      const m = Number($('offline-months').value);
      const res = await api('POST', '/v1/offline/sign', {
        customer_id: $('offline-customer').value,
        seats: Number($('offline-seats').value),
        edition: $('offline-edition').value,
        term,
        months: term === 'perpetual' ? 0 : m,
        maintenance_months: term === 'perpetual' ? m : 0,
        request: parsedReq
      });
      if (requestGeneration !== generation) return;
      $('offline-license-json').textContent = JSON.stringify(res.data.license, null, 2);
      $('offline-result').classList.remove('hidden');
      showAlert('Lisensi offline ditandatangani.', false);
      await loadAll().catch(() => {});
    } catch (e) {
      if (requestGeneration === generation) {
        if (e.status === 409 && e.code === 'rekey_required') {
          showAlert('Instalasi sudah terdaftar dengan kunci atau pelanggan berbeda. Pemilik (owner) harus melakukan rekey terlebih dahulu melalui tab Instalasi → Rekey.', true);
        } else {
          showAlert(e.message, true);
        }
      }
    } finally {
      submit.disabled = false;
    }
  });

  function syncOpCreate2FAState() {
    if (!$('op-role') || !$('op-enable-2fa')) return;
    const role = $('op-role').value;
    const mandatory = role === 'owner' || role === 'operator';
    if (mandatory) {
      $('op-enable-2fa').checked = true;
      $('op-enable-2fa').disabled = true;
    } else {
      $('op-enable-2fa').disabled = false;
    }
  }
  if ($('op-role')) {
    $('op-role').addEventListener('change', syncOpCreate2FAState);
    syncOpCreate2FAState();
  }

  function openOperatorStepUp(cfg) {
    clearAlert();
    $('op-stepup-id').value = cfg.id;
    $('op-stepup-action').value = cfg.action;
    $('op-stepup-next-active').value = cfg.nextActive ? '1' : '0';
    $('op-stepup-title').textContent = cfg.title;
    $('op-stepup-desc').textContent = cfg.desc;
    $('op-stepup-password').value = '';
    $('op-stepup-totp').value = '';
    $('op-stepup-totp').required = Boolean(cfg.requireTotp);
    $('op-stepup-panel').classList.remove('hidden');
  }

  if ($('self-enroll-2fa-form')) {
    $('self-enroll-2fa-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      clearAlert();
      const op = state.operator;
      if (!op) return;
      try {
        await api('POST', '/v1/operators/' + op.id + '/2fa/enable', {
          totp_secret: state.pending2FASecret,
          totp_code: $('self-enroll-code').value,
          password: $('self-enroll-password').value
        });
        $('self-enroll-password').value = '';
        $('self-enroll-code').value = '';
        state.pending2FASecret = '';
        signOutToLogin('2FA berhasil diaktifkan. Silakan masuk kembali dengan kode Authenticator Anda.');
      } catch (e) {
        showAlert(e.message, true);
      }
    });
  }

  $('operator-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const res = await api('POST', '/v1/operators', {
        email: $('op-email').value,
        display_name: $('op-name').value,
        role: $('op-role').value,
        password: $('op-password').value,
        enable_2fa: $('op-enable-2fa').checked
      });
      $('operator-form').reset();
      syncOpCreate2FAState();
      if (res.data.totp_secret) {
        $('new-operator-totp').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
        renderQr($('new-operator-totp-qr'), res.data.otpauth_uri);
        $('operator-totp-box').classList.remove('hidden');
      } else {
        $('operator-totp-box').classList.add('hidden');
      }
      showAlert('Operator dibuat.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  if ($('op-stepup-form')) {
    $('op-stepup-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      clearAlert();
      const targetId = $('op-stepup-id').value;
      const action = $('op-stepup-action').value;
      const password = $('op-stepup-password').value;
      const totpCode = $('op-stepup-totp').value;
      const isSelf = Boolean(state.operator && targetId === state.operator.id);
      try {
        if (action === 'reset_2fa') {
          await api('PATCH', '/v1/operators/' + targetId, {
            reset_2fa: true,
            password,
            totp_code: totpCode
          });
          $('op-stepup-panel').classList.add('hidden');
          if (isSelf) {
            signOutToLogin('2FA Anda direset. Silakan masuk kembali untuk mendaftarkan 2FA baru.');
            return;
          }
          showAlert('2FA direset. Sesi target dicabut dan target harus mendaftarkan 2FA baru saat login berikutnya.', false);
          await loadAll();
        } else if (action === 'disable_2fa') {
          await api('POST', '/v1/operators/' + targetId + '/2fa/disable', {
            password,
            totp_code: totpCode
          });
          $('op-stepup-panel').classList.add('hidden');
          showAlert('2FA dinonaktifkan untuk viewer.', false);
          await loadAll();
        } else if (action === 'toggle_active') {
          const nextActive = $('op-stepup-next-active').value === '1';
          await api('PATCH', '/v1/operators/' + targetId, {
            active: nextActive,
            password,
            totp_code: totpCode
          });
          $('op-stepup-panel').classList.add('hidden');
          showAlert('Status operator diperbarui.', false);
          await loadAll();
        }
      } catch (e) {
        showAlert(e.message, true);
      }
    });
    $('op-stepup-cancel-btn').addEventListener('click', () => {
      $('op-stepup-panel').classList.add('hidden');
    });
  }

  $('op-2fa-enable-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    const targetId = $('op-2fa-id').value;
    const isSelf = Boolean(state.operator && targetId === state.operator.id);
    try {
      await api('POST', '/v1/operators/' + targetId + '/2fa/enable', {
        totp_secret: state.pending2FASecret,
        totp_code: $('op-2fa-code').value,
        password: $('op-2fa-password').value,
        current_totp_code: $('op-2fa-current-code').value
      });
      $('op-2fa-panel').classList.add('hidden');
      $('op-2fa-password').value = '';
      $('op-2fa-current-code').value = '';
      $('op-2fa-code').value = '';
      state.pending2FASecret = '';
      if (isSelf) {
        signOutToLogin('2FA berhasil diaktifkan. Sesi Anda dicabut; silakan masuk kembali.');
        return;
      }
      showAlert('2FA berhasil diaktifkan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('op-2fa-cancel-btn').addEventListener('click', () => {
    $('op-2fa-panel').classList.add('hidden');
    state.pending2FASecret = '';
  });

  $('release-upload-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    const manifestFile = $('rel-manifest-file').files[0];
    const artFiles = $('rel-artifact-files').files;
    if (!manifestFile || !artFiles.length) return;
    const fd = new FormData();
    fd.append('manifest', manifestFile);
    for (const f of artFiles) fd.append('artifact', f, f.name);
    try {
      const res = await api('POST', '/v1/releases', fd);
      $('release-upload-form').reset();
      showAlert('Rilis terverifikasi & tersimpan: ' + res.data.release.product + ' v' + res.data.release.version, false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('release-token-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const res = await api('POST', '/v1/release-tokens', { label: $('rel-tok-label').value });
      $('release-token-form').reset();
      $('generated-release-token').textContent = res.data.raw_token;
      $('rel-tok-result').classList.remove('hidden');
      showAlert('Token unggah rilis dibuat.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('releases-product-filter').addEventListener('change', renderReleases);
  $('refresh-releases').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));

  $('rotate-key-btn').addEventListener('click', () => {
    clearAlert();
    openKeyAction('', 'rotate');
  });

  if ($('prepare-key-form')) {
    $('prepare-key-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      clearAlert();
      try {
        const res = await api('POST', '/v1/authority-keys/prepare', {
          min_mdm_version: $('prep-min-mdm').value.trim(),
          password: $('prep-password').value,
          totp_code: $('prep-totp').value.trim()
        });
        $('prepare-key-form').reset();
        showAlert('Kunci staged ' + res.data.key_id + ' disiapkan. Tanam CENDORYX_EMBEDDED_LICENSE_KEYS ke rilis MDM sebelum aktivasi.', false);
        await loadAll();
      } catch (e) {
        showAlert(e.message, true);
      }
    });
  }

  if ($('key-action-cancel')) {
    $('key-action-cancel').addEventListener('click', () => {
      $('key-action-form').classList.add('hidden');
    });
  }

  if ($('key-action-form')) {
    $('key-action-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      clearAlert();
      const keyID = $('key-action-id').value;
      const action = $('key-action-type').value;
      const payload = {
        password: $('key-action-password').value,
        totp_code: $('key-action-totp').value.trim()
      };
      if (action === 'activate' || action === 'rotate') {
        payload.force = $('key-action-force').checked;
        if (payload.force) payload.force_reason = $('key-action-reason').value.trim();
      } else if (action === 'revoke') {
        payload.reason = $('key-action-reason').value.trim();
      }
      const endpoint = action === 'rotate'
        ? '/v1/authority-keys/rotate'
        : '/v1/authority-keys/' + encodeURIComponent(keyID) + '/' + action;
      try {
        const res = await api('POST', endpoint, payload);
        $('key-action-form').classList.add('hidden');
        if (res.data && res.data.readiness) renderKeyReadiness(res.data.readiness);
        if (action === 'rotate') {
          showAlert('Kunci otoritas dirotasi ke ' + res.data.key_id + '. Segera unduh ulang paket pemulihan!', false);
        } else {
          showAlert(`Aksi ${action} pada kunci ${keyID} berhasil. Segera unduh ulang paket pemulihan!`, false);
        }
        await loadAll();
      } catch (e) {
        const readiness = e && e.data ? (e.data.readiness || (e.data.counts ? e.data : null)) : null;
        if (readiness) renderKeyReadiness(readiness);
        showAlert(e.message, true);
      }
    });
  }

  $('settings-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    const payload = {
      public_url: $('set-public-url').value,
      trusted_proxies: $('set-trusted-proxies').value,
      release_storage_dir: $('set-release-dir').value,
      smtp_addr: $('set-smtp-addr').value,
      smtp_from: $('set-smtp-from').value,
      smtp_user: $('set-smtp-user').value,
      alert_email_to: $('set-alert-email').value,
      telegram_chat_id: $('set-tg-chat').value,
      backup_enabled: $('set-backup-enabled').checked,
      backup_time: $('set-backup-time').value,
      backup_dir: $('set-backup-dir').value,
      backup_retention_count: Number($('set-backup-retention').value || 7),
      updates_window_enabled: $('set-updates-enabled').checked,
      updates_window_time: $('set-updates-time').value,
      updates_channel: $('set-updates-channel').value
    };
    if ($('set-smtp-pass').value) payload.smtp_password = $('set-smtp-pass').value;
    if ($('set-tg-token').value) payload.telegram_bot_token = $('set-tg-token').value;
    if ($('set-backup-pass').value) {
      if ($('set-backup-pass').value.trim().length < 12) {
        showAlert('Frasa sandi backup minimal 12 karakter.', true);
        return;
      }
      payload.backup_passphrase = $('set-backup-pass').value;
    }
    if (payload.backup_enabled && !(state.settings && (state.settings.backup_enabled || state.settings.backup_passphrase_set)) && !$('set-backup-pass').value) {
      showAlert('Frasa sandi backup minimal 12 karakter wajib diisi sebelum mengaktifkan backup otomatis.', true);
      return;
    }
    try {
      await api('PUT', '/v1/settings', payload);
      $('set-smtp-pass').value = '';
      $('set-tg-token').value = '';
      $('set-backup-pass').value = '';
      showAlert('Pengaturan disimpan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('settings-recovery-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const res = await api('POST', '/v1/recovery-pack', {
        passphrase: $('settings-recovery-pass').value,
        password: $('settings-recovery-actor-pass').value,
        totp_code: $('settings-recovery-actor-totp').value
      });
      triggerDownload(res.data.filename || 'cendoryx-license-recovery-pack.json', res.data.recovery_pack);
      $('settings-recovery-pass').value = '';
      $('settings-recovery-actor-pass').value = '';
      $('settings-recovery-actor-totp').value = '';
      showAlert('Paket pemulihan terenkripsi terbaru diunduh.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('backup-run-now-btn').addEventListener('click', async () => {
    clearAlert();
    try {
      const res = await api('POST', '/v1/backups/run', {});
      showAlert('Backup selesai: ' + (res.data.file_name || res.data.id), false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
      await loadAll();
    }
  });

  $('ls-updates-refresh-btn').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));

  async function waitForSelfUpdateRestart(targetVer) {
    const deadline = Date.now() + 90000;
    while (Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 1500));
      try {
        const [suRes, verRes] = await Promise.all([api('GET', '/v1/self-updates'), api('GET', '/v1/version')]);
        const latest = suRes.data && suRes.data.history && suRes.data.history[0];
        if (!latest || latest.status !== 'running') {
          if (verRes.data && verRes.data.version) setVersionBadge(verRes.data);
          await loadAll();
          if (latest && latest.status === 'rolled_back') {
            showAlert('Self-update ke ' + (targetVer || latest.to_version || '?') + ' di-rollback otomatis: ' + (latest.rollback_reason || latest.error_message || 'healthcheck gagal'), true);
          } else if (latest && latest.status === 'failed') {
            showAlert(latest.error_message || 'Self-update gagal', true);
          } else {
            showAlert('Self-update selesai. Versi berjalan: ' + ((verRes.data && verRes.data.version) || targetVer || '?'), false);
          }
          return;
        }
      } catch {
        // Server restarting in the middle of update; keep polling
      }
    }
  }

  $('ls-selfupdate-upload-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    const f = $('ls-selfupdate-file').files && $('ls-selfupdate-file').files[0];
    if (!f) return;
    const fd = new FormData();
    fd.append('bundle', f);
    try {
      const res = await api('POST', '/v1/self-updates/upload', fd);
      const targetVer = (res.data.run && res.data.run.to_version) || f.name;
      showAlert('Self-update ke ' + targetVer + ' dimulai.', false);
      $('ls-selfupdate-file').value = '';
      void waitForSelfUpdateRestart(targetVer);
    } catch (e) {
      showAlert(e.message, true);
      await loadAll();
    }
  });

  $('refresh-audit').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));

  if ($('gl-search')) {
    let glTimer = null;
    $('gl-search').addEventListener('input', () => {
      clearTimeout(glTimer);
      glTimer = setTimeout(() => {
        state.globalLicenses.q = ($('gl-search').value || '').trim();
        state.globalLicenses.offset = 0;
        void loadGlobalLicenses();
      }, 180);
    });
  }
  if ($('gl-status')) {
    $('gl-status').addEventListener('change', () => {
      state.globalLicenses.filterStatus = $('gl-status').value || '';
      state.globalLicenses.offset = 0;
      void loadGlobalLicenses();
    });
  }
  if ($('gl-expiring')) {
    $('gl-expiring').addEventListener('change', () => {
      state.globalLicenses.expiring = $('gl-expiring').value || '';
      state.globalLicenses.offset = 0;
      void loadGlobalLicenses();
    });
  }
  if ($('gl-prev')) {
    $('gl-prev').addEventListener('click', () => {
      state.globalLicenses.offset = Math.max(0, state.globalLicenses.offset - state.globalLicenses.limit);
      void loadGlobalLicenses();
    });
  }
  if ($('gl-next')) {
    $('gl-next').addEventListener('click', () => {
      state.globalLicenses.offset += state.globalLicenses.limit;
      void loadGlobalLicenses();
    });
  }
  if ($('void-totp')) {
    $('void-totp').addEventListener('input', () => {
      const clean = $('void-totp').value.replace(/\D/g, '').slice(0, 6);
      if ($('void-totp').value !== clean) $('void-totp').value = clean;
    });
  }
  if ($('void-modal-x')) $('void-modal-x').addEventListener('click', closeVoidDialog);
  if ($('void-cancel')) $('void-cancel').addEventListener('click', closeVoidDialog);
  if ($('void-modal')) {
    $('void-modal').addEventListener('click', (ev) => {
      if (ev.target === $('void-modal') && !$('void-submit').disabled) closeVoidDialog();
    });
  }
  if (document.addEventListener) {
    document.addEventListener('keydown', (ev) => {
      if (ev.key === 'Escape' && $('void-modal') && !$('void-modal').classList.contains('hidden') && !$('void-submit').disabled) {
        closeVoidDialog();
      }
    });
  }
  if ($('void-form')) {
    $('void-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const target = state.voidTarget;
      if (!target || $('void-submit').disabled) return;
      const errBox = $('void-modal-error');
      const setModalErr = (msg) => {
        errBox.textContent = msg || '';
        errBox.classList.toggle('hidden', !msg);
      };
      setModalErr('');
      const reason = ($('void-reason').value || '').trim();
      const password = $('void-password').value || '';
      const totpCode = ($('void-totp').value || '').replace(/\D/g, '');
      if (!reason) { setModalErr('Alasan void wajib diisi.'); $('void-reason').focus(); return; }
      if (!password) { setModalErr('Kata sandi Anda wajib diisi.'); $('void-password').focus(); return; }
      if (!/^\d{6}$/.test(totpCode)) { setModalErr('Kode TOTP harus 6 digit angka.'); $('void-totp').focus(); return; }
      if (!$('void-confirm').checked) { setModalErr('Centang kotak konfirmasi sebelum melanjutkan.'); $('void-confirm').focus(); return; }

      $('void-submit').disabled = true;
      try {
        await api('POST', '/v1/licenses/' + encodeURIComponent(target.lic.id) + '/revoke', {
          reason,
          password,
          totp_code: totpCode
        });
        const licId = target.lic.id;
        const code = licCode(licId);
        const instId = target.lic.installation_id;
        const instName = instLabel(target.inst && target.inst.name, instId);
        const customerId = (target.inst && target.inst.customer_id) || state.customerFilter;
        const isLatest = target.isLatest;
        closeVoidDialog();
        if (isLatest) {
          state.voidBanner = { licId, licCode: code, instId, instName, customerId };
        } else {
          showAlert('Lisensi ' + code + ' sudah di-void. Lisensi aktif instalasi saat ini tetap berlaku.', false);
        }
        state.licDetailId = '';
        $('license-detail').classList.add('hidden');
        state.licHist = {};
        await loadAll();
        if (state.customerFilter) await loadCustomerLicenses();
        if ((window.location.hash || '').startsWith('#licenses')) await loadGlobalLicenses();
      } catch (e) {
        setModalErr(e.message || 'Gagal melakukan void lisensi.');
      } finally {
        $('void-submit').disabled = false;
      }
    });
  }

  (async () => {
    try {
      const st = await api('GET', '/v1/setup');
      if (st.data && st.data.required) {
        showSetupWizard(st.data);
        return;
      }
    } catch { /* fallback to auth check */ }
    try {
      const me = await api('GET', '/v1/auth/me');
      await enterConsole(me.data.operator);
    } catch {
      showLoginView();
    }
  })();
})();
