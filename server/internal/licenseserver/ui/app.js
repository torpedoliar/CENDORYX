(function () {
  const state = {
    operator: null,
    customers: [],
    installations: [],
    codes: [],
    keys: [],
    operators: [],
    audit: []
  };

  const $ = (id) => document.getElementById(id);

  function showAlert(msg, isError) {
    const el = $('global-alert');
    el.textContent = msg;
    el.className = 'alert ' + (isError ? 'error' : 'ok');
    el.classList.remove('hidden');
  }

  function clearAlert() {
    $('global-alert').classList.add('hidden');
  }

  async function api(method, path, body) {
    const opts = {
      method,
      credentials: 'include',
      headers: { Accept: 'application/json' }
    };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(path, opts);
    if (res.status === 204) return { ok: true, status: 204, data: null };
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.reason || ('HTTP ' + res.status));
    }
    return { ok: true, status: res.status, data };
  }

  function fmtDate(iso) {
    if (!iso) return '—';
    return new Date(iso).toLocaleString();
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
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

  function renderCustomers() {
    const tbody = $('customers-table').querySelector('tbody');
    clearEl(tbody);
    for (const c of state.customers) {
      const tr = document.createElement('tr');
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
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(c.active ? 'Aktif' : 'Nonaktif', c.active ? 'ok' : 'bad'));
      tr.appendChild(tdSt);
      tbody.appendChild(tr);
    }

    for (const selId of ['code-customer', 'offline-customer']) {
      const sel = $(selId);
      const prev = sel.value;
      clearEl(sel);
      for (const c of state.customers) {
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
      tr.appendChild(cell(`Server: ${inst.server_version || '—'} · Agent: ${inst.agent_version || '—'} · Seat ${inst.seats_used}/${inst.device_count}`));
      tr.appendChild(cell(fmtDate(inst.last_checkin_at)));

      const tdLic = document.createElement('td');
      if (inst.latest_license) {
        const l = inst.latest_license;
        const statusPill = l.revoked_at ? pill('Dicabut', 'bad') : pill(`${l.edition} (${l.seats}) · ${l.term}`, 'ok');
        tdLic.appendChild(statusPill);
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
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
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

  function renderKeys() {
    const tbody = $('keys-table').querySelector('tbody');
    clearEl(tbody);
    for (const k of state.keys) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(k.key_id));
      tr.appendChild(cell(k.public_key));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(k.active ? 'Aktif' : 'Arsip', k.active ? 'ok' : ''));
      tr.appendChild(tdSt);
      tr.appendChild(cell(fmtDate(k.created_at)));
      tbody.appendChild(tr);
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
      const tdAct = document.createElement('td');
      if (op.id !== state.operator.id) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small';
        b.textContent = op.active ? 'Nonaktifkan' : 'Aktifkan';
        b.onclick = async () => {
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
    const [cust, inst, codes, keys, aud] = await Promise.all([
      api('GET', '/v1/customers'),
      api('GET', '/v1/installations'),
      api('GET', '/v1/activation-codes'),
      api('GET', '/v1/authority-keys'),
      api('GET', '/v1/audit')
    ]);
    state.customers = cust.data.customers || [];
    state.installations = inst.data.installations || [];
    state.codes = codes.data.activation_codes || [];
    state.keys = keys.data.keys || [];
    state.audit = aud.data.entries || [];
    if (state.operator && state.operator.role === 'owner') {
      const ops = await api('GET', '/v1/operators');
      state.operators = ops.data.operators || [];
      renderOperators();
    }
    renderCustomers();
    renderInstallations();
    renderCodes();
    renderKeys();
    renderAudit();
  }

  async function enterConsole(op) {
    state.operator = op;
    $('login-view').classList.add('hidden');
    $('console-view').classList.remove('hidden');
    $('operator-badge').textContent = `${op.email} (${op.role})`;
    const isOwner = op.role === 'owner';
    const isViewer = op.role === 'viewer';
    document.querySelectorAll('.owner-only').forEach((el) => el.classList.toggle('hidden', !isOwner));
    document.querySelectorAll('.write-op').forEach((el) => el.classList.toggle('hidden', isViewer));
    try {
      const v = await api('GET', '/v1/version');
      $('version-badge').textContent = 'v' + (v.data.version || 'dev');
    } catch { /* ignore */ }
    await loadAll();
  }

  $('login-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    $('login-error').classList.add('hidden');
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
    state.operator = null;
    $('console-view').classList.add('hidden');
    $('login-view').classList.remove('hidden');
    $('login-password').value = '';
    $('login-totp').value = '';
  });

  $('nav-tabs').addEventListener('click', (ev) => {
    const btn = ev.target.closest('.tab');
    if (!btn) return;
    const name = btn.dataset.tab;
    document.querySelectorAll('.tab').forEach((b) => b.classList.toggle('active', b === btn));
    document.querySelectorAll('.tab-panel').forEach((p) => p.classList.toggle('hidden', p.id !== 'tab-' + name));
  });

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
      showAlert('Pelanggan disimpan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('code-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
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
      $('generated-code').textContent = res.data.code;
      $('code-result').classList.remove('hidden');
      showAlert('Kode aktivasi dibuat.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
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

  $('offline-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const parsedReq = JSON.parse($('offline-req-json').value);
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
      $('offline-license-json').textContent = JSON.stringify(res.data.license, null, 2);
      $('offline-result').classList.remove('hidden');
      showAlert('Lisensi offline ditandatangani.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('operator-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    clearAlert();
    try {
      const res = await api('POST', '/v1/operators', {
        email: $('op-email').value,
        display_name: $('op-name').value,
        role: $('op-role').value,
        password: $('op-password').value
      });
      $('operator-form').reset();
      $('new-operator-totp').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
      $('operator-totp-box').classList.remove('hidden');
      showAlert('Operator dibuat.', false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('rotate-key-btn').addEventListener('click', async () => {
    clearAlert();
    try {
      const res = await api('POST', '/v1/authority-keys/rotate', {});
      showAlert('Kunci otoritas dirotasi ke ' + res.data.key_id, false);
      await loadAll();
    } catch (e) {
      showAlert(e.message, true);
    }
  });

  $('refresh-installations').addEventListener('click', loadAll);
  $('refresh-audit').addEventListener('click', loadAll);

  api('GET', '/v1/auth/me').then((r) => enterConsole(r.data.operator)).catch(() => {});
})();
