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
      const err = new Error(data.reason || data.message || ('HTTP ' + res.status));
      err.status = res.status;
      err.code = data.status || '';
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
    dicabut: ['Dicabut', 'bad']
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
      const active = state.installations.filter((i) => i.customer_id === c.id && i.latest_license && !i.latest_license.revoked_at).length;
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

  function renderInstallations() {
    const tbody = $('installations-table').querySelector('tbody');
    clearEl(tbody);
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const inst of state.installations) {
      if (state.customerFilter && inst.customer_id !== state.customerFilter) continue;
      const tr = document.createElement('tr');
      const tdId = document.createElement('td');
      const nameEl = document.createElement('strong');
      nameEl.textContent = inst.name || inst.id;
      tdId.appendChild(nameEl);
      const meta = document.createElement('div');
      meta.className = 'muted';
      meta.textContent = inst.id + (inst.platform ? ' · ' + inst.platform : '') + (inst.region ? ' · ' + inst.region : '');
      tdId.appendChild(meta);
      tr.appendChild(tdId);

      tr.appendChild(cell(inst.customer_name || inst.customer_id));

      const tdVer = document.createElement('td');
      const verLine = document.createElement('div');
      verLine.textContent = `Server: ${inst.server_version || '—'} · Agent: ${inst.agent_version || '—'} · Seat ${inst.seats_used}/${inst.device_count}`;
      tdVer.appendChild(verLine);
      if (inst.pinned_version) {
        tdVer.appendChild(pill('Pin v' + inst.pinned_version, 'warn'));
      }
      if (inst.last_update_status || inst.last_update_version || inst.last_update_at) {
        const updLine = document.createElement('div');
        updLine.className = 'muted';
        updLine.textContent = `Update: ${inst.last_update_status || '—'}${inst.last_update_version ? ' v' + inst.last_update_version : ''}${inst.last_update_at ? ' (' + fmtDate(inst.last_update_at) + ')' : ''}`;
        tdVer.appendChild(updLine);
      }
      tr.appendChild(tdVer);

      tr.appendChild(cell(fmtDate(inst.last_checkin_at)));

      const tdLic = document.createElement('td');
      if (inst.latest_license) {
        const l = inst.latest_license;
        const statusPill = l.revoked_at ? pill('Dicabut', 'bad') : pill(`${l.edition} (${l.seats}) · ${l.term}`, 'ok');
        tdLic.appendChild(statusPill);
        if (!l.revoked_at && inst.license_state && inst.license_state !== 'valid') {
          tdLic.appendChild(pill(inst.license_state, inst.license_state === 'expired' ? 'bad' : 'warn'));
        }
        const exp = document.createElement('div');
        exp.className = 'muted';
        exp.textContent = l.revoked_at ? ('Alasan: ' + l.revoked_reason) : (l.expires_at ? 'Exp: ' + fmtDate(l.expires_at) : 'Maint: ' + fmtDate(l.maintenance_until));
        tdLic.appendChild(exp);
      } else {
        tdLic.appendChild(pill('Belum ada', ''));
      }
      tr.appendChild(tdLic);

      const tdWarn = document.createElement('td');
      if (inst.duplicate_warning) {
        tdWarn.appendChild(pill('Identitas Ganda', 'bad'));
        const wr = document.createElement('div');
        wr.className = 'muted';
        wr.textContent = inst.duplicate_warning_reason || '';
        tdWarn.appendChild(wr);
      }
      if (inst.expiring_soon) {
        tdWarn.appendChild(pill('Segera Habis', 'warn'));
      }
      if (!inst.duplicate_warning && !inst.expiring_soon) tdWarn.textContent = '—';
      tr.appendChild(tdWarn);

      const tdAct = document.createElement('td');
      tdAct.className = 'row-actions';
      if (canWrite) {
        const btnIssue = document.createElement('button');
        btnIssue.type = 'button';
        btnIssue.className = 'btn small primary';
        btnIssue.textContent = 'Lisensi Baru';
        btnIssue.onclick = () => {
          $('issue-inst-id').value = inst.id;
          $('issue-inst-label').textContent = (inst.name || inst.id) + ' (' + (inst.customer_name || '') + ')';
          if (inst.latest_license) {
            $('issue-seats').value = inst.latest_license.seats;
            $('issue-edition').value = inst.latest_license.edition;
            $('issue-term').value = inst.latest_license.term;
          }
          $('issue-panel').classList.remove('hidden');
        };
        tdAct.appendChild(btnIssue);

        const btnPin = document.createElement('button');
        btnPin.type = 'button';
        btnPin.className = 'btn small';
        btnPin.textContent = 'Pin versi';
        btnPin.onclick = () => {
          $('pin-inst-id').value = inst.id;
          $('pin-inst-label').textContent = (inst.name || inst.id) + ' (' + (inst.customer_name || '') + ')';
          $('pin-version').value = inst.pinned_version || '';
          $('pin-inst-meta').textContent =
            `Server aktif: ${inst.server_version || '—'} | Pin: ${inst.pinned_version ? 'v' + inst.pinned_version : 'tidak di-pin'} | ` +
            `Update terakhir: ${inst.last_update_status || '—'}${inst.last_update_version ? ' v' + inst.last_update_version : ''}${inst.last_update_at ? ' (' + fmtDate(inst.last_update_at) + ')' : ''}`;
          $('pin-panel').classList.remove('hidden');
        };
        tdAct.appendChild(btnPin);

        if (inst.latest_license && !inst.latest_license.revoked_at) {
          const btnRev = document.createElement('button');
          btnRev.type = 'button';
          btnRev.className = 'btn small danger';
          btnRev.textContent = 'Cabut';
          btnRev.onclick = async () => {
            try {
              await api('POST', '/v1/licenses/' + inst.latest_license.id + '/revoke', { reason: 'Dicabut operator via konsol' });
              showAlert('Lisensi dicabut.', false);
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          tdAct.appendChild(btnRev);
        }
        if (inst.duplicate_warning) {
          const btnClr = document.createElement('button');
          btnClr.type = 'button';
          btnClr.className = 'btn small';
          btnClr.textContent = 'Hapus Peringatan';
          btnClr.onclick = async () => {
            try {
              await api('POST', '/v1/installations/' + inst.id + '/clear-warning', {});
              await loadAll();
            } catch (e) {
              showAlert(e.message, true);
            }
          };
          tdAct.appendChild(btnClr);
        }
        if (state.operator && state.operator.role === 'owner') {
          const btnRekey = document.createElement('button');
          btnRekey.type = 'button';
          btnRekey.className = 'btn small';
          btnRekey.textContent = 'Rekey';
          btnRekey.onclick = () => {
            $('rekey-inst-id').value = inst.id;
            $('rekey-inst-label').textContent = (inst.name || inst.id) + ' (' + (inst.customer_name || '') + ')';
            $('rekey-customer').value = inst.customer_id || '';
            $('rekey-req-file').value = '';
            $('rekey-req-json').value = '';
            $('rekey-public-key').value = inst.public_key || '';
            $('rekey-fingerprint').value = inst.key_fingerprint || '';
            $('rekey-reason').value = '';
            $('rekey-password').value = '';
            $('rekey-totp').value = '';
            $('rekey-panel').classList.remove('hidden');
          };
          tdAct.appendChild(btnRekey);
        }
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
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

  // Customer -> server drill-down. Each group is built from the customers the server already
  // scoped for this operator; counts and connection pills come from the same installation
  // rows the detail panel uses, so a disconnected server is never called dead.
  function renderInstallationsByCustomer() {
    const host = $('installations-by-customer');
    if (!host) return;
    clearEl(host);
    if (!state.customers.length) {
      const empty = document.createElement('p');
      empty.className = 'empty-state';
      empty.textContent = 'Belum ada pelanggan terdaftar.';
      host.appendChild(empty);
      return;
    }
    for (const cust of state.customers) {
      if (state.customerFilter && cust.id !== state.customerFilter) continue;
      const group = document.createElement('section');
      group.className = 'customer-group';
      const head = document.createElement('div');
      head.className = 'row-between';
      const title = document.createElement('h3');
      title.textContent = cust.name;
      head.appendChild(title);
      const insts = state.installations.filter((i) => i.customer_id === cust.id);
      head.appendChild(pill(insts.length + ' server', insts.length ? 'ok' : ''));
      group.appendChild(head);

      if (!insts.length) {
        const none = document.createElement('p');
        none.className = 'muted';
        none.textContent = 'Belum ada server terdaftar untuk pelanggan ini.';
        group.appendChild(none);
      } else {
        const tableWrap = document.createElement('div');
        tableWrap.className = 'table-wrap';
        const table = document.createElement('table');
        const thead = document.createElement('thead');
        const hr = document.createElement('tr');
        for (const label of ['Server', 'Status', 'Check-in terakhir', 'Lisensi', 'Penyaluran', 'Peringatan']) hr.appendChild(cell(label));
        thead.appendChild(hr);
        table.appendChild(thead);
        const tbody = document.createElement('tbody');
        for (const inst of insts) {
          const tr = document.createElement('tr');
          tr.className = 'clickable-row';
          tr.onclick = () => selectInstallation(inst.id);
          const tdName = document.createElement('td');
          const nameEl = document.createElement('strong');
          nameEl.textContent = inst.name || inst.id;
          tdName.appendChild(nameEl);
          const meta = document.createElement('div');
          meta.className = 'muted';
          meta.textContent = inst.id;
          tdName.appendChild(meta);
          tr.appendChild(tdName);

          const conn = connectionStateLabel(inst);
          const tdConn = document.createElement('td');
          tdConn.appendChild(pill(conn[0], conn[1]));
          tr.appendChild(tdConn);

          tr.appendChild(cell(fmtDate(inst.last_checkin_at)));
          tr.appendChild(cell(inst.latest_license
            ? inst.latest_license.edition + ' (' + inst.latest_license.seats + ')' + (inst.latest_license.revoked_at ? ' · dicabut' : '')
            : 'Belum ada'));
          const tdDel = document.createElement('td');
          tdDel.appendChild(deliveryPill(inst));
          tr.appendChild(tdDel);
          const tdWarn = document.createElement('td');
          if (inst.duplicate_warning) tdWarn.appendChild(pill('Identitas Ganda', 'bad'));
          if (inst.expiring_soon) tdWarn.appendChild(pill('Segera Habis', 'warn'));
          if (!inst.duplicate_warning && !inst.expiring_soon) tdWarn.textContent = '—';
          tr.appendChild(tdWarn);
          tbody.appendChild(tr);
        }
        table.appendChild(tbody);
        tableWrap.appendChild(table);
        group.appendChild(tableWrap);
      }
      host.appendChild(group);
    }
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
    $('installation-detail-label').textContent = (inst.name || inst.id) + ' (' + (inst.customer_name || inst.customer_id) + ')';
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
    renderInstallations();
    renderInstallationsByCustomer();
    renderCodes();
    renderRegistrationCodes();
    renderAuthorityFingerprint();
    renderKeys();
    renderReleases();
    renderAudit();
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
      $('version-badge').textContent = 'v' + (v.data.version || 'dev');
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
    const who = a.installation_name ? `${a.installation_name} · ${a.customer_name}` : a.customer_name;
    switch (a.kind) {
      case 'expiring': return [who, `Lisensi berakhir ${a.days <= 0 ? 'hari ini' : 'dalam ' + a.days + ' hari'} (${fmtDate(a.at)})`, 'Perpanjang', 'issue'];
      case 'pending_pickup': return [who, `Lisensi terbit ${fmtDate(a.at)}, belum diambil MDM`, 'Lihat', 'customer/' + a.customer_id];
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
      b.onclick = () => navigate(target);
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

  function renderActivity(ov) {
    const list = $('activity-list');
    clearEl(list);
    if (!ov.activity.length) {
      list.appendChild(el('li', 'empty-state', 'Belum ada aktivitas.'));
      return;
    }
    for (const e of ov.activity) {
      const li = el('li', 'activity-row');
      li.appendChild(el('code', '', e.action));
      li.appendChild(el('span', 'muted', `${e.actor_label || e.actor_type || '—'} · ${fmtDate(e.occurred_at)}`));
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
    for (const [id, rows, message] of [['customers-table', state.customers, 'Belum ada pelanggan terdaftar. Pakai tombol Tambah Pelanggan untuk memulai.'], ['installations-table', state.installations, 'Belum ada instalasi. Instalasi online muncul setelah kode aktivasi digunakan.']]) {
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

  // Hash router (no dependencies). Route = "name" or "customer/<id>". `nav` is the sidebar item
  // highlighted; `panels` are the existing sections shown for that page.
  const ROUTES = {
    overview: { nav: 'overview', panels: ['tab-overview'], title: 'Ringkasan', sub: 'Kondisi lisensi dan instalasi MDM saat ini.', issue: true },
    customers: { nav: 'customers', panels: ['tab-customers'], title: 'Pelanggan', sub: 'Organisasi pelanggan, instalasi, dan lisensinya.', issue: true },
    customer: { nav: 'customers', panels: ['tab-installations'], title: 'Detail Pelanggan', sub: 'Instalasi, kode registrasi, dan lisensi pelanggan.', crumbs: [['Pelanggan', 'customers']], issue: true },
    licenses: { nav: 'licenses', panels: ['tab-licenses-global'], title: 'Lisensi', sub: 'Semua lisensi yang diterbitkan.', issue: true },
    issue: { nav: 'licenses', panels: ['tab-licenses'], title: 'Terbitkan Lisensi', sub: 'Pilih cara pelanggan mengaktifkan lisensi.', crumbs: [['Lisensi', 'licenses']] },
    security: { nav: 'security', panels: ['tab-operators', 'tab-keys'], title: 'Keamanan', sub: 'Operator konsol dan kunci otoritas penanda tangan lisensi.' },
    releases: { nav: 'releases', panels: ['tab-releases'], title: 'Rilis', sub: 'Paket rilis MDM yang ditandatangani.' },
    settings: { nav: 'settings', panels: ['tab-settings'], title: 'Pengaturan', sub: '2FA saya, paket pemulihan, backup, dan pembaruan server.' },
    audit: { nav: 'audit', panels: ['tab-audit'], title: 'Log Audit', sub: 'Jejak tindakan operator dan sistem.' }
  };
  let hashSuppress = false;

  function syncCustomerDetail() {
    const c = state.customers.find((x) => x.id === state.customerFilter);
    $('customer-detail-name').textContent = c ? c.name : 'Semua pelanggan';
    $('customer-detail-meta').textContent = c ? [c.contact_name, c.contact_email, c.notes].filter(Boolean).join(' · ') : '';
    if (c) for (const selId of ['code-customer', 'reg-code-customer']) if ([...$(selId).options].some((o) => o.value === c.id)) $(selId).value = c.id;
  }

  function navigate(path, focus = true) {
    const [name0, arg] = String(path).split('/');
    let name = ROUTES[name0] ? name0 : 'overview';
    const buttons = [...document.querySelectorAll('#nav-tabs [data-tab]')];
    const navBtn = (n) => buttons.find((b) => b.dataset.tab === n && !b.classList.contains('hidden'));
    // Fake/limited DOMs in tests have no nav buttons; real consoles always do.
    if (buttons.length && !navBtn(ROUTES[name].nav)) name = 'overview';
    const route = ROUTES[name];
    const isOwner = state.operator?.role === 'owner';
    chooseMethod('');
    state.customerFilter = name === 'customer' && arg ? arg : '';
    if (name === 'customer') { renderInstallationsByCustomer(); renderInstallations(); renderRegistrationCodes(); syncCustomerDetail(); }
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
    $('section-sub').textContent = route.sub || '';
    // Breadcrumb: group label › parent pages › current page (parents are links).
    const crumb = $('breadcrumb');
    clearEl(crumb);
    const groupLabel = buttons.find((b) => b.dataset.tab === route.nav)?.closest('.nav-group')?.querySelector('.nav-label')?.textContent.trim() || 'OPERASIONAL';
    crumb.appendChild(el('span', 'label-mech', groupLabel));
    for (const [label, target] of route.crumbs || []) {
      crumb.appendChild(el('span', 'crumb-sep', '›'));
      const a = el('button', 'crumb-link', label);
      a.type = 'button';
      a.dataset.go = target;
      crumb.appendChild(a);
    }
    if (route.crumbs) {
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
    const button = ev.target.closest('button[data-tab], button[data-go], button[data-method]');
    if (!button || button.disabled) return;
    if (button.dataset.method) {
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
  $('refresh-installations-by-customer').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));
  $('installation-detail-close').addEventListener('click', () => selectInstallation(''));
  $('copy-authority-fingerprint').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(state.authorityFingerprint || '');
      showAlert('Fingerprint disalin. Bandingkan melalui kanal tepercaya.', false);
    } catch { showAlert('Clipboard tidak tersedia. Pilih teks fingerprint dan salin manual.', true); }
  });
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

  $('issue-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const id = $('issue-inst-id').value;
      const term = $('issue-term').value;
      const m = Number($('issue-months').value);
      await api('POST', '/v1/installations/' + id + '/licenses', {
        seats: Number($('issue-seats').value),
        edition: $('issue-edition').value,
        term,
        months: term === 'perpetual' ? 0 : m,
        maintenance_months: term === 'perpetual' ? m : 0
      });
      $('issue-panel').classList.add('hidden');
      showAlert('Lisensi baru diterbitkan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });
  $('issue-cancel').addEventListener('click', () => $('issue-panel').classList.add('hidden'));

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
          if (verRes.data && verRes.data.version) $('version-badge').textContent = 'v' + verRes.data.version;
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

  $('refresh-installations').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));
  $('refresh-audit').addEventListener('click', () => loadAll().catch((e) => showAlert(e.message, true)));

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
