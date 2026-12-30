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
    selectedInstallationPackages: null,
    selectedInstallationSets: [],
    installPkgStatus: '',
    installTasksStatus: '',
    selectedInstallTab: 'summary',
    licHist: {},
    licInst: '',
    licDetailId: '',
    voidBanner: null,
    voidTarget: null,
    globalLicenses: { items: [], total: 0, limit: 50, offset: 0, summary: null, status: 'idle', q: '', filterStatus: '', expiring: '' },
    wiz: null,
    wizPackages: {},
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

  // Satu bentuk untuk semua pesan gagal: apa yang terjadi, apa yang harus dilakukan, lalu "Detail"
  // berisi kode teknis saja (tidak pernah isi permintaan atau pesan mentah server).
  function showFail(box, problem) {
    clearEl(box);
    if (!problem || typeof problem === 'string') { box.textContent = problem || ''; return; }
    let { what, todo, tech } = problem;
    if (!what) {
      if (!problem.name || problem.name === 'Error') what = problem.message || 'Tindakan gagal.';
      else {
        // Galat bawaan browser bisa memuat potongan isi berkas, jadi pesannya tidak ditampilkan.
        what = problem.name === 'SyntaxError' ? 'Isi berkas atau teks tidak bisa dibaca.' : 'Tindakan gagal.';
        todo = problem.name === 'SyntaxError' ? 'Salin ulang seluruh isinya, lalu coba lagi.' : 'Muat ulang halaman, lalu coba lagi.';
        tech = 'kode: ' + problem.name;
      }
    }
    box.textContent = '';
    box.appendChild(el('strong', 'fail-what', what));
    if (todo) box.appendChild(el('div', '', todo));
    if (tech) {
      const d = el('details', 'fail-detail');
      d.append(el('summary', '', 'Detail'), el('code', '', tech));
      box.appendChild(d);
    }
  }

  function showAlert(msg, isError) {
    const el = $('global-alert');
    showFail(el, msg);
    el.className = 'alert ' + (isError ? 'error' : 'ok');
    el.classList.remove('hidden');
    // The alert sits at the top of the page; a failed row action may be far below it.
    if (isError) el.scrollIntoView?.({ block: 'nearest' });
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
    showFail(target, msg);
    target.classList.remove('hidden');
  }

  function translateLsError(status, code, reason) {
    const raw = String(reason || '').trim();
    const low = raw.toLowerCase();
    if (code === 'backup_failed') {
      if (low.includes('pg_dump binary not found')) return ['Backup gagal: alat pg_dump tidak ada di server ini.', 'Perbarui License Server ke image yang memuat klien PostgreSQL 16.'];
      return ['Backup gagal.', 'Penyebab: ' + raw.slice(0, 300)];
    }
    if (low.includes('recovery pack')) return ['Paket pemulihan belum diunduh.', 'Unduh paket pemulihan dulu, lalu selesaikan setup.'];
    if (low.includes('valid authenticator code is required') || low.includes('current authenticator code')) return ['Kode 6 angka ditolak.', 'Tunggu kode berikutnya di aplikasi pengaman, lalu ketik lagi. Pastikan jam ponsel otomatis.'];
    if (low.includes('current password is required')) return ['Kata sandi salah atau belum diisi.', 'Isi kata sandi akun Anda yang benar, lalu coba lagi.'];
    if (low.includes('invalid credentials')) return ['Email, kata sandi, atau kode 6 angka salah.', 'Periksa isiannya, tunggu kode berikutnya di aplikasi pengaman, lalu coba lagi.'];
    if (low.includes('license already revoked') || code === 'already_revoked') return ['Sudah dibatalkan sebelumnya.', 'Muat ulang halaman untuk melihat status terbaru.'];
    if (low.includes('customer is inactive') || code === 'customer_inactive') return ['Pelanggan sedang nonaktif.', 'Aktifkan kembali pelanggan, lalu coba lagi.'];
    if (low.includes('cannot deactivate your own')) return ['Akun sendiri tidak bisa dinonaktifkan.', 'Minta Pemilik lain melakukannya.'];
    if (low.includes('last owner') || low.includes('last active owner') || code === 'last_owner') return ['Ini Pemilik aktif terakhir.', 'Jadikan operator lain sebagai Pemilik lebih dulu.'];
    if (low.includes('operator email already exists') || code === 'duplicate') return ['Email itu sudah dipakai operator lain.', 'Pakai email yang berbeda.'];
    if (low.includes('2fa totp is mandatory')) return ['Kode pengaman wajib untuk peran ini.', 'Pemilik dan Operator harus memasang kode pengaman.'];
    if (low.includes('setup code') || low.includes('invalid setup')) return ['Kode setup salah atau sudah dipakai.', 'Salin ulang dari layar pemasangan atau berkas setup-code.txt.'];
    if (low.includes('passphrase')) return ['Frasa sandi ditolak.', 'Pakai minimal 12 karakter; untuk pemulihan, pakai frasa yang sama dengan saat paket dibuat.'];
    if (code === 'trial_not_allowed' || low.includes('trial')) return ['Uji coba tidak bisa diberikan.', 'Uji coba hanya untuk server yang belum pernah berlisensi, sekali per server. Pilih jenis Baru.'];
    if (code === 'sequence_conflict') return ['Lisensi server ini baru saja diubah orang lain.', 'Periksa ringkasan yang baru, lalu kirim lagi.'];
    if (code === 'plan_changed') return ['Keadaan server berubah setelah ringkasan dibuat.', 'Periksa ringkasan yang baru, lalu kirim lagi.'];
    if (code === 'downgrade_requires_confirm') return ['Jatah atau edisi turun dan belum disetujui.', 'Centang persetujuan penurunan, lalu kirim lagi.'];
    if (code === 'confirm_conversion_required') return ['Sisa masa tenggang akan hangus dan belum disetujui.', 'Centang persetujuannya, lalu kirim lagi.'];
    if (code === 'legacy_mdm_single_package') return ['MDM server ini di bawah 0.3.0 dan hanya memakai satu lisensi.', 'Pakai Ganti atau Perpanjang, atau perbarui MDM dulu.'];
    if (code === 'edition_package_conflict') return ['Tambahan edisi yang aktif menghalangi perubahan ini.', 'Batalkan tambahan edisi dulu.'];
    if (code === 'edition_not_above_base') return ['Edisi tambahan tidak lebih tinggi dari lisensi utama.', 'Pilih edisi yang lebih tinggi.'];
    if (code === 'edition_package_exists') return ['Tambahan edisi sudah aktif.', 'Perpanjang atau batalkan yang ada.'];
    if (code === 'base_required') return ['Server ini belum punya lisensi utama yang aktif.', 'Beri lisensi Baru lebih dulu.'];
    if (code === 'seats_not_editable') return ['Jatah perangkat tidak bisa diubah pada tambahan edisi.', 'Ubah jatah pada lisensi utama atau tambahan jatah.'];
    if (code === 'edition_not_editable') return ['Edisi tidak bisa diubah pada tambahan jatah.', 'Ubah edisi pada lisensi utama.'];
    if (code === 'term_change_not_allowed') return ['Perpanjangan tidak bisa mengubah berjangka menjadi tanpa batas waktu, atau sebaliknya.', 'Batalkan lisensi lama, lalu beri lisensi Baru.'];
    if (code === 'no_change') return ['Belum ada yang diubah.', 'Ubah masa berlaku, jatah, atau edisi.'];
    if (code === 'license_is_packaged') return ['Server ini memakai paket lisensi.', 'Paket terkirim otomatis saat server check-in; tidak perlu disinkronkan. Ubah lisensi lewat "Beri lisensi".'];
    if (code === 'package_voided') return ['Lisensi ini sudah dibatalkan.', 'Muat ulang halaman untuk melihat status terbaru.'];
    if (code === 'unauthenticated') return ['Sesi berakhir atau isian masuk ditolak.', 'Masuk lagi, lalu ulangi.'];
    if (code === 'forbidden') return ['Peran Anda tidak boleh melakukan ini.', 'Minta Pemilik melakukannya.'];
    if (code === 'not_found') return ['Data tidak ditemukan.', 'Muat ulang halaman; data mungkin sudah berubah.'];
    if (code === 'code_used') return ['Kode sudah pernah dipakai.', 'Buat kode baru.'];
    if (code === 'code_expired') return ['Kode sudah kedaluwarsa.', 'Buat kode baru.'];
    if (code === 'code_revoked') return ['Kode sudah dibatalkan.', 'Buat kode baru.'];
    if (code === 'customer_mismatch') return ['Server ini terdaftar pada pelanggan lain.', 'Periksa pelanggan yang dipilih.'];
    if (code === 'key_mismatch' || code === 'rekey_required') return ['Identitas server tidak cocok dengan yang terdaftar.', 'Minta Pemilik memakai "Ganti identitas server".'];
    if (code === 'totp_required') return ['Kode 6 angka belum diisi.', 'Isi kode dari aplikasi pengaman.'];
    if (code === 'rate_limited' || code === 'too_many_requests' || status === 429) return ['Terlalu banyak percobaan.', 'Tunggu beberapa menit, lalu coba lagi.'];
    if (code === 'setup_required') return ['Setup awal License Server belum selesai.', 'Muat ulang halaman untuk membuka setup.'];
    if (code === 'setup_complete') return ['Setup awal sudah selesai.', 'Muat ulang halaman, lalu masuk.'];
    if (code === 'invalid_code') return ['Kode ditolak.', 'Periksa kode setup atau kode 6 angka, lalu coba lagi.'];
    if (code === 'payload_too_large' || status === 413) return ['Berkas terlalu besar.', 'Pilih berkas yang lebih kecil.'];
    if (code === 'release_yanked') return ['Rilis ini sudah ditarik.', 'Pilih rilis lain.'];
    if (code === 'network_error') return ['Server lisensi tidak bisa dihubungi.', 'Periksa sambungan jaringan, lalu coba lagi.'];
    if (code === 'not_ready' || status === 503) return ['Server lisensi belum siap.', 'Coba lagi sebentar lagi.'];
    if (code === 'conflict' || code === 'invalid_operation' || status === 409) return ['Data sudah berubah atau bertabrakan.', 'Muat ulang halaman, lalu coba lagi.'];
    if (code === 'invalid_request' || status === 400 || status === 422) return ['Ada isian yang ditolak.', 'Periksa isiannya, lalu coba lagi.'];
    if (status === 401) return ['Sesi berakhir.', 'Masuk lagi, lalu ulangi.'];
    if (status === 403) return ['Akses ditolak.', 'Peran Anda tidak boleh melakukan ini; minta Pemilik.'];
    if (status === 404) return ['Data tidak ditemukan.', 'Muat ulang halaman.'];
    if (status >= 500) return ['Server lisensi mengalami masalah.', 'Coba lagi. Bila terus gagal, kirim Detail ini ke tim teknis.'];
    return ['Permintaan gagal diproses.', 'Coba lagi. Bila terus gagal, kirim Detail ini ke tim teknis.'];
  }

  function apiError(status, code, reason, data) {
    const [what, todo] = translateLsError(status, code, reason);
    const err = new Error(what + ' ' + todo);
    const tech = 'kode: ' + (code || 'tidak ada') + (status ? ' · HTTP ' + status : '');
    Object.assign(err, { what, todo, tech, status, code, rawReason: reason, data });
    return err;
  }

  // Every password, key, and 6-digit code field; emptied on every way out of its form.
  const SECRET_INPUTS = [
    'login-password', 'login-totp', 'lw-password', 'lw-totp', 'void-password', 'void-totp', 'rekey-password', 'rekey-totp',
    'offline-password', 'offline-totp', 'op-password', 'op-stepup-password', 'op-stepup-totp', 'op-2fa-password', 'op-2fa-code',
    'op-2fa-current-code', 'prep-password', 'prep-totp', 'key-action-password', 'key-action-totp', 'self-enroll-password',
    'self-enroll-code', 'settings-2fa-password', 'settings-2fa-code', 'settings-recovery-pass', 'settings-recovery-actor-pass',
    'settings-recovery-actor-totp', 'set-smtp-pass', 'set-tg-token', 'set-backup-pass', 'wiz-password', 'wiz-totp-code',
    'wiz-recovery-pass', 'wiz-restore-pass'
  ];

  function clearSecrets() {
    for (const id of SECRET_INPUTS) if ($(id)) $(id).value = '';
  }

  async function api(method, path, body) {
    // A re-verification request uses its secrets once, whether it succeeds or fails.
    // Login keeps them for a retry; setup reuses them across steps.
    const stepUp = body && !(body instanceof FormData) && path !== '/v1/auth/login' && !path.startsWith('/v1/setup') &&
      (body.password !== undefined || body.totp_code !== undefined);
    try { return await request(method, path, body); } finally { if (stepUp) clearSecrets(); }
  }

  async function request(method, path, body) {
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
    let res;
    try { res = await fetch(path, opts); } catch { throw apiError(0, 'network_error', ''); }
    if (res.status === 204) return { ok: true, status: 204, data: null };
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      const errCode = data.error || data.status || '';
      const rawMsg = data.reason || data.message || '';
      throw apiError(res.status, errCode, rawMsg, data);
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

  const STATE_LABELS = { valid: 'Aktif', grace: 'Masa tenggang', expired: 'Habis', revoked: 'Dicabut', unlicensed: 'Belum berlisensi' };

  const PKG_LABELS = { base: 'Utama', seats: 'Tambahan jatah', edition: 'Tambahan edisi', trial: 'Uji coba' };
  // Why a new license set was written; the raw code never reaches the screen.
  const SET_REASONS = {
    trial: 'Uji coba', issue: 'Lisensi diterbitkan', add_package: 'Tambah paket', upgrade: 'Naik edisi', renew: 'Perpanjangan',
    void: 'Paket dibatalkan', convert_v3: 'Format lisensi diperbarui', rekey: 'Kunci tanda tangan diganti', rollback_v2: 'Kembali ke format lama'
  };
  const FEATURE_LABELS = {
    kiosk_multi: 'kiosk banyak aplikasi', app_catalog: 'katalog aplikasi', web_filter: 'kontrol situs web',
    shift_mode: 'Shift Mode dan laporan serah terima', oem_config: 'pengaturan pabrikan (OEMConfig)', location: 'lokasi GPS',
    file_push: 'kirim berkas', export: 'unduh laporan CSV', windows_agent: 'pendaftaran PC Windows baru',
    remote_view: 'lihat layar', geofence: 'geofence'
  };

  function lockedText(plan) {
    const lost = (plan.downgrade && plan.downgrade.removed_features) || [];
    if (!lost.length) return '';
    return 'Terkunci sesudahnya: ' + lost.map((f) => FEATURE_LABELS[f] || f).join(', ') + '. Pengaturan yang sudah terpasang tetap jalan, tetapi tidak bisa ditambah.';
  }

  // What the customer is left with after a cancel, from the server's own plan.
  function cancelEffect(plan) {
    const a = plan.after;
    if (a.state !== 'valid') {
      return ['Sesudah dibatalkan tidak ada lisensi yang berlaku: MDM hanya bisa dibaca dan HP baru tidak bisa ditambah. HP yang sudah terdaftar tetap jalan.'];
    }
    const b = plan.before;
    const lines = [`Sesudah dibatalkan: edisi ${cap(a.edition)} (sekarang ${cap(b.edition)}), jatah ${a.seats_total} HP (sekarang ${b.seats_total}).`];
    if (a.devices_used > a.seats_total) lines.push(`${a.devices_used} HP sudah terdaftar, lebih dari jatah: MDM hanya bisa dibaca sampai jatah ditambah atau HP dilepas.`);
    lines.push(lockedText(plan) || 'Tidak ada fitur yang tambah terkunci.');
    return lines;
  }

  // The combined end date is the first package to end; say so when others run longer,
  // so a renewal of one package does not look like it failed.
  function expiryNote(packages) {
    const counted = (packages || []).filter((p) => p.counted);
    const dated = counted.filter((p) => p.expires_at).sort((a, b) => new Date(a.expires_at) - new Date(b.expires_at));
    if (!dated.length) return '';
    const first = fmtDay(dated[0].expires_at);
    const later = counted.filter((p) => !p.expires_at || fmtDay(p.expires_at) !== first);
    if (!later.length) return '';
    const name = (p) => `${PKG_LABELS[p.kind] || p.kind} (${p.kind === 'edition' ? cap(p.edition) : p.seats + ' jatah'})`;
    const ending = counted.filter((p) => !later.includes(p)).map(name).join(', ');
    const rest = later.map((p) => `${name(p)} ${p.expires_at ? 'sampai ' + fmtDay(p.expires_at) : 'tanpa batas waktu'}`).join(', ');
    return `Tanggal ${first} adalah akhir paket yang habis paling dulu: ${ending}. Paket lain tetap berlaku: ${rest}.`;
  }

  function fmtDate(iso) {
    if (!iso) return '—';
    return new Date(iso).toLocaleString('id-ID');
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  // A list with nothing in it says why instead of showing column headings over nothing.
  // Call only after the data arrived; '' leaves the table as it is.
  function emptyTable(tbody, why) {
    const wrap = tbody.closest?.('.table-wrap');
    if (wrap) wrap.dataset.empty = tbody.firstChild ? '' : why;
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
      svg.innerHTML = qr.createSvgTag({ cellSize: 4, margin: 4, scalable: true, alt: 'QR kode pengaman' });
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

  const WORDS = { owner: 'Pemilik', operator: 'Operator', viewer: 'Hanya lihat', stable: 'Stabil', pilot: 'Uji coba', manual: 'Manual', scheduled: 'Jadwal', pending: 'Menunggu', running: 'Berjalan', succeeded: 'Berhasil', failed: 'Gagal', rolled_back: 'Dikembalikan' };
  const word = (v) => WORDS[v] || v;
  const DELIVERY_LABELS = {
    belum_terbit: ['Belum terbit', ''],
    terbit_belum_diambil: ['Belum diambil MDM', 'warn'],
    terpasang: ['Terpasang di MDM', 'ok'],
    dicabut: ['Dibatalkan', 'bad'],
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
    const nomatch = Boolean(q && state.customers.length && !shown);
    $('customers-nomatch').classList.toggle('hidden', !nomatch);
    tbody.closest?.('.table-wrap')?.classList.toggle('hidden', nomatch);
    emptyTable(tbody, state.customers.length ? '' : 'Belum ada pelanggan. Tambahkan pelanggan dulu, lalu beri lisensi.');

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
      `Server aktif: ${inst.server_version || '—'} | Kunci versi: ${inst.pinned_version ? 'v' + inst.pinned_version : 'tidak dikunci'} | ` +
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
    $('rekey-ack').checked = false;
    $('rekey-panel').classList.remove('hidden');
  }

  function renderInstActions(inst) {
    const host = $('inst-actions');
    if (!host) return;
    clearEl(host);
    if (inst.duplicate_warning) $('inst-advanced').open = true;
    const mk = (text, cls, fn) => { const b = el('button', 'btn small ' + cls, text); b.type = 'button'; b.onclick = fn; host.appendChild(b); };
    mk('Kunci di versi tertentu', '', () => openPin(inst));
    if (inst.duplicate_warning) {
      mk('Hapus peringatan identitas ganda', '', async () => {
        try { await api('POST', '/v1/installations/' + inst.id + '/clear-warning', {}); await loadAll(); } catch (e) { showAlert(e, true); }
      });
    }
    if (state.operator && state.operator.role === 'owner') mk('Ganti identitas server…', '', () => openRekey(inst));
  }

  const CONNECTION_LABELS = {
    connected: ['Terhubung', 'ok'],
    disconnected: ['Terputus', 'warn'],
    never_connected: ['Belum pernah terhubung', '']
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
      const empty = el('p', 'empty-state');
      setEmpty(empty, state.customers.length ? 'Belum ada server MDM. Server MDM adalah komputer di kantor pelanggan yang mengatur HP mereka; sambungkan supaya lisensi terkirim otomatis.' : 'Belum ada pelanggan terdaftar.',
        canIssue() && state.customerFilter ? 'Buat Kode Koneksi' : '', () => openKoneksi(state.customerFilter));
      host.appendChild(empty);
      return;
    }
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    const group = el('section', 'customer-group');
    const tableWrap = el('div', 'table-wrap');
    const table = el('table');
    const thead = el('thead');
    const hr = el('tr');
    for (const label of ['Server', 'Lisensi saat ini', 'Status', 'Terakhir terhubung', '']) hr.appendChild(el('th', '', label));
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
      const agg = inst.aggregate && inst.latest_set_format >= 3 ? inst.aggregate : null;
      const tdLic = el('td');
      if (agg) {
        tdLic.appendChild(el('div', '', `${cap(agg.edition)} · ${agg.seats_total} jatah`));
        tdLic.appendChild(el('div', 'muted', agg.state === 'revoked' ? 'dicabut / kosong' : agg.expires_at ? 'berakhir ' + fmtDay(agg.expires_at) : agg.maintenance_until ? 'pemeliharaan ' + fmtDay(agg.maintenance_until) : STATE_LABELS[agg.state] || agg.state));
      } else if (l) {
        tdLic.appendChild(el('div', '', `${cap(l.edition)} · ${l.seats} jatah`));
        tdLic.appendChild(el('div', 'muted', l.revoked_at ? 'dicabut ' + fmtDay(l.revoked_at) : l.expires_at ? 'berakhir ' + fmtDay(l.expires_at) : 'permanen'));
      } else {
        tdLic.textContent = '—';
      }
      tr.appendChild(tdLic);

      const tdDel = el('td');
      if (agg && agg.state === 'expired') tdDel.appendChild(pill('Kedaluwarsa', ''));
      else if (l && licExpired(l) && !l.revoked_at && !agg) tdDel.appendChild(pill('Kedaluwarsa', ''));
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
        const hasLic = agg ? (agg.state === 'valid' || agg.state === 'expired') : (l && !l.revoked_at);
        const b = el('button', 'btn small', 'Beri lisensi');
        b.type = 'button';
        b.onclick = (ev) => { ev.stopPropagation(); openWizard({ customerId: inst.customer_id, instId: inst.id, kind: hasLic ? 'renew' : 'new' }); };
        tdAct.appendChild(b);
        if (l && !l.revoked_at && !agg) {
          const v = el('button', 'btn small danger', 'Batalkan');
          v.type = 'button';
          v.onclick = (ev) => { ev.stopPropagation(); openVoidDialog(l, inst); };
          tdAct.appendChild(v);
        }
        const r = el('button', 'btn small link-btn', 'Riwayat');
        r.type = 'button';
        r.onclick = (ev) => { ev.stopPropagation(); state.licInst = inst.id; showCustomerSection('licenses'); };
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
    state.selectedInstallationPackages = null;
    state.selectedInstallationSets = [];
    state.installPkgStatus = inst ? 'loading' : '';
    state.installActivityStatus = inst ? 'loading' : '';
    state.installTasksStatus = inst ? 'loading' : '';
    renderInstallationDetail();
    if (!inst) return;
    api('GET', '/v1/installations/' + encodeURIComponent(inst.id) + '/packages')
      .then((res) => {
        if (state.selectedInstallation !== inst) return;
        state.selectedInstallationPackages = res.data || null;
        state.installPkgStatus = 'ready';
        if (res.data) state.wizPackages[inst.id] = res.data;
        renderInstallationDetail();
      })
      .catch(() => {
        if (state.selectedInstallation !== inst) return;
        state.installPkgStatus = 'error';
        state.selectedInstallationPackages = null;
        renderInstallationDetail();
      });
    if (canIssue()) {
      api('GET', '/v1/installations/' + encodeURIComponent(inst.id) + '/license-sets')
        .then((res) => {
          if (state.selectedInstallation !== inst) return;
          state.selectedInstallationSets = (res.data && res.data.sets) || [];
          renderInstallationDetail();
        })
        .catch(() => {
          if (state.selectedInstallation !== inst) return;
          state.selectedInstallationSets = [];
        });
    }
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
        showAlert(e, true);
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

  function customerSubtitle(c) {
    const support = [c.support_name, c.support_phone].filter(Boolean).join(', ');
    return [c.contact_name, c.contact_email, c.notes, support && 'Kontak bantuan: ' + support].filter(Boolean).join(' · ');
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
    if (inst.update_failed) meta.appendChild(el('div', 'notice', 'Pembaruan server gagal: server belum memakai versi baru. Hubungi pelanggan.'));
    const lines = [
      ['Server', inst.server_version || '—'],
      ['Agent', inst.agent_version || '—'],
      ['Status koneksi', conn[0]],
      ['Terakhir terlihat', fmtDate(inst.last_checkin_at)],
      ['Lisensi', inst.aggregate && inst.latest_set_format >= 3 ? cap(inst.aggregate.edition) + ' (' + inst.aggregate.seats_total + ' jatah)'
        : inst.latest_license ? cap(inst.latest_license.edition) + ' (' + inst.latest_license.seats + ' jatah)' : 'Belum ada'],
      ['Jatah terpakai', String(inst.seats_used || 0) + '/' + String(inst.device_count || 0)],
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
        ['Pembaru', h.updater_reachable ? 'Terjangkau' : 'Tidak terjangkau'],
        ['Backup terakhir', (h.last_backup_status || '—') + (h.last_backup_at ? ' · ' + fmtDate(h.last_backup_at) : '') + (h.last_backup_size_bytes ? ' · ' + String(h.last_backup_size_bytes) + ' byte' : '')]
      ];
      for (const [label, value] of rows) {
        const row = document.createElement('div');
        row.textContent = label + ': ' + value;
        health.appendChild(row);
      }
    } else {
      health.textContent = 'Belum ada laporan kesehatan. Server belum pernah mengirim laporan kesehatan.';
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
      // Server mengirim objek; data lama bisa berupa teks JSON.
      const parse = (v) => (typeof v === 'string' ? JSON.parse(v || '{}') : v || {});
      try { oldState = parse(act.old_state); } catch { oldState = null; }
      try { newState = parse(act.new_state); } catch { newState = null; }
      tdOld.appendChild(renderSnapshotDiff(oldState, null));
      tdNew.appendChild(renderSnapshotDiff(null, newState));
      tr.appendChild(tdOld);
      tr.appendChild(tdNew);
      tbody.appendChild(tr);
    }
    if (state.installActivityStatus === 'loading') empty.textContent = 'Memuat aktivitas…';
    else empty.textContent = 'Belum ada aktivitas tercatat untuk server ini.';
    empty.classList.toggle('hidden', Boolean(state.selectedInstallationActivity.length) || state.installActivityStatus === 'loading');

    const banners = $('inst-license-banners');
    if (banners) {
      clearEl(banners);
      if (inst.legacy_mdm_on_v3) {
        banners.appendChild(el('div', 'notice warn', 'MDM < 0.3.0 terdeteksi saat server ini sudah memiliki paket set v3. Upgrade MDM ke >= 0.3.0 atau void paket tambahan hingga tersisa 1 paket dasar.'));
      }
      if (inst.grace_forfeited_until) {
        banners.appendChild(el('div', 'notice info', 'Konversi ke v3 menghanguskan sisa masa tenggang v2 (sebelumnya hingga ' + fmtDate(inst.grace_forfeited_until) + ').'));
      }
      if (inst.mdm_installed_sequence && inst.last_sequence && inst.mdm_installed_sequence > inst.last_sequence) {
        banners.appendChild(el('div', 'notice warn', `MDM melaporkan sequence terpasang (${inst.mdm_installed_sequence}) lebih tinggi dari License Server (${inst.last_sequence}) — mdm_ahead.`));
      }
      if (inst.mdm_installed_sha256 && inst.latest_set_sha256 && inst.mdm_installed_sequence === inst.last_sequence && inst.mdm_installed_sha256 !== inst.latest_set_sha256) {
        banners.appendChild(el('div', 'notice warn', 'Hash set lisensi di MDM berbeda dari License Server pada sequence yang sama (set_conflict).'));
      }
    }

    const pkgView = state.selectedInstallationPackages;
    const agg = (pkgView && pkgView.aggregate) || (inst.aggregate && inst.latest_set_format >= 3 ? inst.aggregate : null);
    if (banners && agg && agg.over_capacity) {
      banners.appendChild(el('div', 'notice warn', `Kapasitas terlampaui: perangkat terdaftar (${inst.device_count || 0}) melebihi total jatah efektif (${agg.seats_total}).${agg.writes_blocked ? ' MDM dalam mode baca-saja.' : ''}`));
    }

    const lic = $('inst-license-summary');
    clearEl(lic);
    if (agg) {
      const rows = [
        ['Edisi efektif', cap(agg.edition)],
        ['Total jatah aktif', String(agg.seats_total)],
        ['Status agregat', STATE_LABELS[agg.state] || agg.state],
        ['Format set', 'v' + (inst.latest_set_format || 3) + ' (sequence ' + String(inst.last_sequence || 0) + ')'],
        ['MDM terpasang', inst.mdm_installed_sequence != null ? 'sequence ' + String(inst.mdm_installed_sequence) : 'Belum dilaporkan'],
        ['Berakhir / pemeliharaan', fmtDate(agg.expires_at || agg.maintenance_until)]
      ];
      for (const [label, value] of rows) {
        const row = document.createElement('div');
        row.textContent = label + ': ' + (value || '—');
        lic.appendChild(row);
      }
      const note = expiryNote(pkgView && pkgView.packages);
      if (note) lic.appendChild(el('div', 'notice mt-sm', note));
      if (canIssue()) {
        const actRow = el('div', 'row-actions mt-sm');
        const addBtn = el('button', 'btn small primary', 'Beri lisensi');
        addBtn.type = 'button';
        addBtn.onclick = () => openWizard({ customerId: inst.customer_id, instId: inst.id });
        actRow.appendChild(addBtn);
        lic.appendChild(actRow);
      }
    } else if (inst.latest_license) {
      const l = inst.latest_license;
      const rows = [
        ['Edisi', cap(l.edition)],
        ['Jatah', String(l.seats)],
        ['Jangka', TERM_LABELS[l.term] || l.term],
        ['Berakhir', fmtDate(l.expires_at)],
        ['Dibatalkan', l.revoked_at ? fmtDate(l.revoked_at) + (l.revoked_reason ? ' · ' + l.revoked_reason : '') : 'Tidak']
      ];
      for (const [label, value] of rows) {
        const row = document.createElement('div');
        row.textContent = label + ': ' + (value || '—');
        lic.appendChild(row);
      }
      if (canIssue() && !l.revoked_at) {
        const row = document.createElement('div');
        row.className = 'mt-sm';
        const btn = el('button', 'btn small danger', 'Batalkan lisensi…');
        btn.type = 'button';
        btn.onclick = () => openVoidDialog(l, inst);
        row.appendChild(btn);
        lic.appendChild(row);
      }
    } else {
      lic.textContent = 'Belum ada lisensi untuk server ini.';
    }

    const pkgTbl = $('inst-packages-table');
    const pkgEmpty = $('inst-packages-empty');
    if (pkgTbl && pkgEmpty) {
      const pkgBody = pkgTbl.querySelector('tbody');
      clearEl(pkgBody);
      const pkgs = (pkgView && pkgView.packages) || [];
      const activeCount = pkgs.filter((p) => !p.ended_at).length;
      pkgEmpty.classList.toggle('hidden', pkgs.length > 0);
      pkgEmpty.textContent = state.installPkgStatus === 'loading' ? 'Memuat paket lisensi…' : 'Belum ada paket lisensi.';
      for (const p of pkgs) {
        const tr = el('tr');
        const tdKind = el('td');
        tdKind.appendChild(el('span', 'badge-kind ' + p.kind, PKG_LABELS[p.kind] || p.kind));
        tr.appendChild(tdKind);
        tr.appendChild(cell(p.kind === 'edition' ? '1 (penanda)' : String(p.seats)));
        tr.appendChild(cell(cap(p.edition)));
        const expText = p.term === 'perpetual'
          ? 'Tanpa batas waktu' + (p.maintenance_until ? ' · maint. ' + fmtDay(p.maintenance_until) : '')
          : (p.expires_at ? fmtDay(p.expires_at) : '—');
        tr.appendChild(cell(expText));
        const tdSt = el('td');
        if (p.ended_at) tdSt.appendChild(pill(p.ended_reason === 'trial_superseded' ? 'Diganti paket berbayar' : 'Dibatalkan', 'bad'));
        else if (p.status === 'active') tdSt.appendChild(pill('Aktif', 'ok'));
        else tdSt.appendChild(pill('Kedaluwarsa', 'warn'));
        tr.appendChild(tdSt);
        const tdBtns = el('td', 'row-actions end');
        if (canIssue() && !p.ended_at) {
          const rBtn = el('button', 'btn small', 'Perpanjang');
          rBtn.type = 'button';
          rBtn.onclick = () => openWizard({ customerId: inst.customer_id, instId: inst.id, kind: 'renew', packageId: p.package_id });
          const vBtn = el('button', 'btn small danger', 'Batalkan');
          vBtn.type = 'button';
          vBtn.onclick = () => openPackageVoidDialog(p, inst, activeCount);
          tdBtns.appendChild(rBtn);
          tdBtns.appendChild(vBtn);
        }
        tr.appendChild(tdBtns);
        pkgBody.appendChild(tr);
      }
    }

    const setsSec = $('inst-sets-section');
    const setsTbl = $('inst-sets-table');
    if (setsSec && setsTbl) {
      const sets = canIssue() ? (state.selectedInstallationSets || []) : [];
      setsSec.classList.toggle('hidden', !canIssue() || sets.length === 0);
      const setsBody = setsTbl.querySelector('tbody');
      clearEl(setsBody);
      for (const s of sets) {
        const tr = el('tr');
        tr.appendChild(cell('#' + String(s.sequence), 'mono'));
        tr.appendChild(cell('v' + String(s.format_version)));
        tr.appendChild(cell(s.reason ? SET_REASONS[s.reason] || 'Perubahan lisensi' : '—'));
        tr.appendChild(cell(fmtDT(s.issued_at)));
        setsBody.appendChild(tr);
      }
    }

    // Tasks tab: real queue rows, read-only. Execution happens on the MDM after its own
    // admin approves; this console never offers a run button.
    renderInstallationTasks();
  }

  // TASK_ACTIONS is the closed set this build can propose. backup_local and upgrade_official
  // are deliberately absent: their executors do not exist yet, so offering them would let an
  // operator queue work nothing can run.
  const TASK_ACTIONS = {
    refresh_status: { label: 'Segarkan status', mutating: false },
    sync_license: { label: 'Sinkronkan lisensi', mutating: true }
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

  // Why a task did not succeed, as far as the MDM reported it.
  function taskFailureReason(t) {
    if (!['failed', 'manual_check_required', 'manual_recovery_required'].includes(t.status)) return '';
    return t.error_message || t.result_summary || '';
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

    // A package server gets its license at check-in, so there is nothing to sync.
    const packaged = state.selectedInstallation?.latest_set_format >= 3;
    const sync = $('inst-task-action-sync');
    sync.disabled = packaged;
    sync.textContent = packaged ? 'Sinkronkan lisensi (tidak perlu: paket terkirim otomatis)' : 'Sinkronkan lisensi (perlu persetujuan pelanggan)';
    if (packaged && $('inst-task-action').value === 'sync_license') {
      $('inst-task-action').value = 'refresh_status';
      syncTaskActionFields();
    }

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
      tr.appendChild(cell(TASK_ACTIONS[t.action_type]?.label || t.action_type));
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
      const reason = taskFailureReason(t);
      if (reason) {
        const note = document.createElement('div');
        note.className = 'muted small';
        note.textContent = 'Sebab: ' + reason;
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
            showAlert(e, true);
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
        showAlert('Jatah harus 1–1000000 dan bulan 1–120.', true);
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
      showAlert(e, true);
    }
  }

  // The MDM asks for this address together with the code.
  function showActivationServerUrl() {
    $('code-server-url').textContent = state.publicUrl || 'Alamat publik belum diisi. Minta Pemilik mengisinya di Pengaturan.';
    $('copy-code-server-url').classList.toggle('hidden', !state.publicUrl);
  }

  function syncTaskActionFields() {
    const action = $('inst-task-action').value;
    $('inst-task-sync-params').classList.toggle('hidden', action !== 'sync_license');
    $('inst-tasks-propose-warning').classList.toggle('hidden', action !== 'sync_license');
    $('inst-task-approval').textContent = action === 'sync_license'
      ? 'Sinkronkan lisensi baru dijalankan sesudah admin pelanggan menyetujuinya di MDM.'
      : 'Segarkan status hanya membaca: MDM menjalankannya sendiri, tanpa persetujuan.';
  }

  function renderCodes() {
    fillCodes('codes-table');
    fillCodes('all-codes-table');
    setEmpty($('all-codes-empty'), state.codes.length ? '' : 'Belum ada kode aktivasi. Dipakai untuk server yang tidak bisa disambungkan dengan Kode Koneksi.',
      canIssue() ? 'Buat kode aktivasi' : '', () => openMethod('code', ''));
  }

  function fillCodes(tableId) {
    const tbody = $(tableId).querySelector('tbody');
    clearEl(tbody);
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const ac of state.codes) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(ac.code_prefix + '…'));
      tr.appendChild(cell((ac.customer_name || ac.customer_id) + (ac.label ? ' · ' + ac.label : '')));
      tr.appendChild(cell(`${cap(ac.edition)} · ${ac.seats} jatah · ${TERM_LABELS[ac.term] || ac.term}`));
      const tdSt = document.createElement('td');
      if (ac.used_at) tdSt.appendChild(pill('Terpakai', 'ok'));
      else if (ac.revoked_at) tdSt.appendChild(pill('Dibatalkan', 'bad'));
      else if (new Date(ac.expires_at) < new Date()) tdSt.appendChild(pill('Kedaluwarsa', 'warn'));
      else tdSt.appendChild(pill('Tersedia', 'ok'));
      tr.appendChild(tdSt);

      const tdAct = document.createElement('td');
      if (canWrite && !ac.used_at && !ac.revoked_at) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small danger';
        b.textContent = 'Batalkan';
        b.onclick = async () => {
          try {
            await api('POST', '/v1/activation-codes/' + ac.id + '/revoke', {});
            await loadAll();
          } catch (e) {
            showAlert(e, true);
          }
        };
        tdAct.appendChild(b);
      } else {
        tdAct.textContent = '—';
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
    emptyTable(tbody, tableId === 'codes-table' ? 'Belum ada kode aktivasi.' : '');
  }

  function registrationCodeStatus(rc) {
    if (rc.revoked_at) return ['Dibatalkan', 'bad'];
    if (rc.used_at) return ['Terpakai', 'ok'];
    if (new Date(rc.expires_at) < new Date()) return ['Kedaluwarsa', 'warn'];
    return ['Aktif', 'ok'];
  }

  // The history shows only the record label derived from the public id. It must never render
  // a fragment of the one-time code, so the label is whatever the API returned as code_prefix
  // (server-derived from the record id) and never raw code characters.
  function renderRegistrationCodes() {
    fillRegistrationCodes('reg-codes-table', state.customerFilter);
    fillRegistrationCodes('all-reg-codes-table', '');
    setEmpty($('all-reg-codes-empty'), state.registrationCodes.length ? '' : 'Belum ada Kode Koneksi. Dibuat di halaman pelanggan untuk menyambungkan server MDM mereka.',
      canIssue() ? 'Pilih pelanggan' : '', () => navigate('customers'));
  }

  function fillRegistrationCodes(tableId, customerId) {
    const tbody = $(tableId).querySelector('tbody');
    clearEl(tbody);
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    for (const rc of state.registrationCodes) {
      if (customerId && rc.customer_id !== customerId) continue;
      const tr = document.createElement('tr');
      tr.appendChild(cell(rc.code_prefix || rc.id.slice(0, 8), 'mono'));
      tr.appendChild(cell((rc.customer_name || rc.customer_id) + (rc.label ? ' · ' + rc.label : '')));
      tr.appendChild(cell(fmtDayTime(rc.expires_at)));
      const [label, tone] = registrationCodeStatus(rc);
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(label, tone));
      tr.appendChild(tdSt);

      const tdAct = document.createElement('td');
      if (canWrite && !rc.used_at && !rc.revoked_at && registrationCodeStatus(rc)[0] === 'Aktif') {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'btn small danger';
        b.textContent = 'Batalkan';
        b.onclick = async () => {
          try {
            await api('POST', '/v1/registration-codes/' + rc.id + '/revoke', {});
            await loadAll();
          } catch (e) {
            showAlert(e, true);
          }
        };
        tdAct.appendChild(b);
      } else {
        tdAct.textContent = '—';
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
    emptyTable(tbody, !customerId ? '' : 'Belum ada Kode Koneksi untuk pelanggan ini. Kode Koneksi dipakai untuk menyambungkan server MDM mereka.');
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
    if ($('topbar-key-chip')) $('topbar-key-chip').textContent = activeKey ? ('ID kunci: ' + activeKey.key_id) : 'ID kunci: —';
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
      const stLabel = st === 'active' ? 'Aktif' : st === 'staged' ? 'Disiapkan' : st === 'revoked' ? 'Dicabut Permanen' : 'Dipensiunkan';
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
        bRev.textContent = 'Batalkan';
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
      showAlert(e, true);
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
      p.textContent = 'Semua server aktif siap mengaktifkan kunci ini.';
      wrap.appendChild(p);
      return;
    }
    const tbl = document.createElement('table');
    const thead = document.createElement('thead');
    const htr = document.createElement('tr');
    for (const h of ['Server', 'Kelompok', 'Alasan']) {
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

  const KEY_COMMON = ['Paket pemulihan harus diunduh ulang sesudahnya.', 'Dicatat di riwayat aktivitas.'];
  const KEY_EFFECTS = {
    activate: ['Lisensi berikutnya ditandatangani dengan kunci ini; kunci yang sekarang aktif dipensiunkan.', 'Server MDM yang belum siap bisa menolak lisensi baru.', ...KEY_COMMON],
    rotate: ['Kunci baru dibuat dan langsung dipakai untuk lisensi berikutnya.', 'Server MDM yang belum siap bisa menolak lisensi baru.', ...KEY_COMMON],
    retire: ['Kunci ini tidak dipakai untuk menandatangani; masih bisa diaktifkan lagi.', ...KEY_COMMON],
    revoke: ['Kunci dibuang dari daftar yang dipercaya dan tidak bisa dikembalikan.', 'Server MDM bisa berhenti menerima lisensi yang ditandatangani kunci ini.', ...KEY_COMMON]
  };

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
      revoke: `Cabut Permanen Kunci ${keyID} (tidak bisa diurungkan)`,
      rotate: 'Ganti langsung ke kunci baru'
    };
    $('key-action-summary').textContent = labels[action] || action;
    const effects = $('key-action-effects');
    clearEl(effects);
    for (const t of KEY_EFFECTS[action] || []) effects.appendChild(el('li', '', t));
    $('key-action-ack').checked = false;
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
      tr.appendChild(cell(word(op.role)));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(op.active ? 'Aktif' : 'Nonaktif', op.active ? 'ok' : 'bad'));
      tr.appendChild(tdSt);

      const td2fa = document.createElement('td');
      if (op.totp_enabled) {
        td2fa.appendChild(pill('Aktif', 'ok'));
      } else if (op.role !== 'viewer') {
        td2fa.appendChild(pill('Wajib pasang kode pengaman saat masuk', 'warn'));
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
        b2.textContent = 'Pasang kode pengaman';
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
            showAlert(e, true);
          }
        };
        tdAct.appendChild(b2);
      } else {
        if (op.role === 'viewer') {
          const b2 = document.createElement('button');
          b2.type = 'button';
          b2.className = 'btn small danger';
          b2.textContent = 'Matikan kode pengaman';
          b2.onclick = () => {
            openOperatorStepUp({
              id: op.id,
              action: 'disable_2fa',
              title: 'Matikan kode pengaman — ' + op.email,
              desc: 'Masukkan kata sandi dan kode 6 angka Anda untuk mematikan kode pengaman akun Hanya lihat ini.',
              requireTotp: Boolean(state.operator && state.operator.totp_enabled)
            });
          };
          tdAct.appendChild(b2);
        }
        const bReset = document.createElement('button');
        bReset.type = 'button';
        bReset.className = 'btn small danger';
        bReset.textContent = 'Reset kode pengaman';
        bReset.onclick = () => {
          openOperatorStepUp({
            id: op.id,
            action: 'reset_2fa',
            title: 'Reset kode pengaman — ' + op.email,
            desc: 'Setelah kode pengaman direset, semua sesi ' + op.email + ' dicabut dan operator itu harus memasang kode pengaman baru saat masuk berikutnya.',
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
              title: (op.active ? 'Nonaktifkan Pemilik — ' : 'Aktifkan Pemilik — ') + op.email,
              desc: 'Perubahan status akun Pemilik memerlukan kata sandi dan kode 6 angka Anda lagi.',
              requireTotp: Boolean(state.operator && state.operator.totp_enabled)
            });
            return;
          }
          try {
            await api('PATCH', '/v1/operators/' + op.id, { active: !op.active });
            await loadAll();
          } catch (e) {
            showAlert(e, true);
          }
        };
        tdAct.appendChild(b);
      }
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
  }

  // Akibat ditulis dulu di dialog, baru tombol merah.
  function openYank(r) {
    clearAlert();
    state.yankId = r.id;
    $('yank-title').textContent = 'Tarik rilis ' + r.product + ' v' + r.version + '?';
    $('yank-reason').value = '';
    $('yank-ack').checked = false;
    $('yank-error').classList.add('hidden');
    $('yank-dialog').showModal?.();
  }

  function renderReleases() {
    const tbody = $('releases-table').querySelector('tbody');
    clearEl(tbody);
    const filter = $('releases-product-filter').value;
    const canWrite = state.operator && (state.operator.role === 'owner' || state.operator.role === 'operator');
    const bundleTargets = ['linux-amd64', 'linux-arm64', 'windows-x64', 'docker-amd64', 'docker-arm64'];
    setEmpty($('releases-empty'), state.releases.length ? '' : 'Belum ada rilis. Rilis adalah paket pembaruan MDM bertanda tangan yang diunduh server pelanggan.',
      canWrite ? 'Unggah rilis pertama' : '', () => { const f = $('release-upload-form'); f.scrollIntoView?.({ block: 'center' }); f.querySelector?.('input')?.focus(); });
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
      tdChan.appendChild(pill(word(effChan), effChan === 'stable' ? 'ok' : 'warn'));
      if (r.published_channel && r.published_channel !== r.channel) {
        const orig = document.createElement('div');
        orig.className = 'muted';
        orig.textContent = 'daftar isi: ' + word(r.channel);
        tdChan.appendChild(orig);
      }
      if (r.yanked_at) {
        const yPill = pill('Ditarik', 'bad');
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
        // A Docker image is pulled from its registry; there is no file to download here.
        const image = a.kind === 'docker';
        const link = document.createElement(image ? 'span' : 'a');
        if (!image) link.href = '/v1/releases/' + encodeURIComponent(r.id) + '/artifacts/' + encodeURIComponent(a.filename);
        link.textContent = image ? `${a.filename} (image Docker)` : `${a.filename} (${Math.max(1, Math.round(a.size_bytes / 1024))} KiB)`;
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
      mLink.textContent = 'Daftar isi';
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
      bLink.textContent = 'Paket tanpa internet';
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
          btnProm.textContent = 'Jadikan stabil';
          btnProm.onclick = async () => {
            clearAlert();
            try {
              await api('POST', '/v1/releases/' + encodeURIComponent(r.id) + '/promote', { channel: 'stable' });
              showAlert('Rilis dipromosikan ke saluran Stabil.', false);
              await loadAll();
            } catch (e) {
              showAlert(e, true);
            }
          };
          actWrap.appendChild(btnProm);
        }
        if (!r.yanked_at) {
          const btnYank = document.createElement('button');
          btnYank.type = 'button';
          btnYank.className = 'btn small danger';
          btnYank.textContent = 'Tarik rilis';
          btnYank.onclick = () => openYank(r);
          actWrap.appendChild(btnYank);
        } else {
          const btnUnyank = document.createElement('button');
          btnUnyank.type = 'button';
          btnUnyank.className = 'btn small';
          btnUnyank.textContent = 'Batal tarik';
          btnUnyank.onclick = async () => {
            clearAlert();
            try {
              await api('POST', '/v1/releases/' + encodeURIComponent(r.id) + '/unyank', {});
              showAlert('Penarikan rilis dibatalkan.', false);
              await loadAll();
            } catch (e) {
              showAlert(e, true);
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
        tdSt.appendChild(pill(tok.revoked_at ? 'Dibatalkan' : 'Aktif', tok.revoked_at ? 'bad' : 'ok'));
        tr.appendChild(tdSt);
        const tdAct = document.createElement('td');
        if (!tok.revoked_at) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'btn small danger';
          b.textContent = 'Batalkan';
          b.onclick = async () => {
            try {
              await api('POST', '/v1/release-tokens/' + tok.id + '/revoke', {});
              await loadAll();
            } catch (e) {
              showAlert(e, true);
            }
          };
          tdAct.appendChild(b);
        } else {
          tdAct.textContent = '—';
        }
        tr.appendChild(tdAct);
        tokBody.appendChild(tr);
      }
      emptyTable(tokBody, 'Belum ada kunci unggah otomatis. Dibuat hanya bila rilis dikirim oleh skrip.');
    }
    emptyTable(tbody, state.releases.length ? 'Tidak ada rilis untuk produk ini.' : '');
  }

  function renderSettingsAndBackups() {
    if (!state.operator || state.operator.role !== 'owner' || !state.settings) return;
    const s = state.settings;
    $('set-public-url').value = s.public_url || '';
    warnNonHttps('set-public-url');
    $('set-backup-schedule').textContent = `Jam mengikuti zona waktu server: ${s.server_timezone || '—'}. ` +
      (s.next_backup_at ? `Jadwal berikutnya: ${fmtDate(s.next_backup_at)} (waktu browser Anda).` : 'Backup terjadwal belum aktif.');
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
      tr.appendChild(cell(word(r.trigger)));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(word(r.status), r.status === 'succeeded' ? 'ok' : (r.status === 'failed' ? 'bad' : 'warn')));
      tr.appendChild(tdSt);
      tr.appendChild(cell(r.file_name || r.error_message || '—'));
      tbody.appendChild(tr);
    }
    emptyTable(tbody, 'Belum ada backup. Salinan data muncul di sini setelah backup dijalankan.');

    const su = state.selfUpdates;
    const updPill = $('ls-updater-pill');
    if (su && su.updater) {
      updPill.className = 'pill ' + (su.updater.reachable ? 'ok' : (su.updater.configured ? 'bad' : 'warn'));
      updPill.textContent = su.updater.reachable
        ? 'Pembaru aktif (' + (su.updater.mode || 'native') + ')'
        : (su.updater.configured ? 'Pembaru tidak menjawab' : 'Pembaru belum dikonfigurasi');
    }
    const relBody = $('ls-updates-releases-table').querySelector('tbody');
    clearEl(relBody);
    for (const rel of (su && su.releases) || []) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(rel.version));
      tr.appendChild(cell(word(rel.channel)));
      tr.appendChild(cell(rel.eligible ? (rel.release_notes || '—') : (rel.ineligible_reason || 'Tidak memenuhi syarat')));
      const tdAct = document.createElement('td');
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn small primary';
      btn.textContent = 'Perbarui sekarang';
      btn.disabled = !rel.eligible || !(su && su.updater && su.updater.reachable);
      btn.onclick = async () => {
        clearAlert();
        try {
          await api('POST', '/v1/self-updates/apply', { release_id: rel.id });
          showAlert('Pembaruan ke ' + rel.version + ' dimulai. Halaman akan dimuat ulang setelah restart…', false);
          void waitForSelfUpdateRestart(rel.version);
        } catch (e) {
          showAlert(e, true);
        }
      };
      tdAct.appendChild(btn);
      tr.appendChild(tdAct);
      relBody.appendChild(tr);
    }
    // su is null when the updater could not be read: claim nothing then.
    emptyTable(relBody, su ? 'Belum ada versi baru yang bisa dipasang dari sini.' : '');

    const histBody = $('ls-updates-history-table').querySelector('tbody');
    clearEl(histBody);
    for (const r of (su && su.history) || []) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(r.started_at)));
      tr.appendChild(cell((r.from_version || '?') + ' -> ' + (r.to_version || '?')));
      tr.appendChild(cell(word(r.trigger)));
      const tdSt = document.createElement('td');
      tdSt.appendChild(pill(word(r.status), r.status === 'succeeded' ? 'ok' : (r.status === 'rolled_back' ? 'warn' : (r.status === 'failed' ? 'bad' : ''))));
      tr.appendChild(tdSt);
      tr.appendChild(cell(r.rollback_reason || r.error_message || r.backup_path || '—'));
      histBody.appendChild(tr);
    }
    emptyTable(histBody, su ? 'Server lisensi ini belum pernah diperbarui.' : '');
  }

  function renderAudit() {
    const tbody = $('audit-table').querySelector('tbody');
    clearEl(tbody);
    for (const e of state.audit) {
      const tr = document.createElement('tr');
      tr.appendChild(cell(fmtDate(e.occurred_at)));
      tr.appendChild(cell(e.actor_label || e.actor_id || e.actor_type));
      tr.appendChild(cell(activityText(e)));
      const detail = el('details');
      detail.append(el('summary', '', 'Detail'), el('div', 'mono', `${e.action} · ${e.target_type}:${e.target_id} · ${JSON.stringify(e.details)}`));
      const tdDetail = el('td');
      tdDetail.appendChild(detail);
      tr.appendChild(tdDetail);
      tbody.appendChild(tr);
    }
    emptyTable(tbody, 'Belum ada kegiatan yang tercatat.');
  }

  // Baris hilang hanya bila server menyatakan sudah terisi. Setelan hanya terbaca oleh Pemilik.
  function renderLater() {
    const s = state.operator?.role === 'owner' ? state.settings : null;
    const rows = !s || s.backup_enabled ? [] : [
      ['Jadwal backup', 'Tanpa backup terjadwal, data bisa hilang bila disk rusak.', 'backup']
    ];
    $('later-card').classList.toggle('hidden', !rows.length);
    const list = $('later-list');
    clearEl(list);
    for (const [title, why, route] of rows) {
      const li = el('li', 'attention-row');
      const text = el('div', 'attn-body');
      text.append(el('strong', '', title), el('div', 'muted', why));
      li.append(text, actionButton('Atur', 'small', () => navigate(route)));
      list.appendChild(li);
    }
  }

  async function loadAll() {
    const op = state.operator;
    try {
      await fetchConsoleData(op);
      if (state.operator === op) {
        consoleStatus = 'ready';
        setDataStatus(Boolean(state.overview));
      }
    } catch (e) {
      if (state.operator === op && e && e.status === 401) {
        signOutToLogin('Sesi Anda telah berakhir; silakan masuk kembali.');
        return;
      }
      if (state.operator === op) {
        consoleStatus = 'error';
        setDataStatus(false);
      }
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
    state.publicUrl = regCodes.data.public_url || '';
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
    renderLater();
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
    ]).catch((e) => {
      if (state.operator === op) setDataStatus(false);
      throw e;
    });
    if (state.operator !== op || seq !== liveRefreshSeq) return false;
    setDataStatus(Boolean(ov));
    state.customers = cust.data.customers || [];
    state.installations = inst.data.installations || [];
    state.codes = codes.data.activation_codes || [];
    state.registrationCodes = regCodes.data.registration_codes || [];
    state.publicUrl = regCodes.data.public_url || '';
    // Gagal dimuat: jangan tampilkan hasil lama seolah masih benar.
    state.overview = ov ? ov.data : null;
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
        if ($('section-sub')) $('section-sub').textContent = customerSubtitle(activeCust) || ROUTES.customer.sub || '';
      }
    }
    if (state.wiz && $('tab-wizard') && !$('tab-wizard').classList.contains('hidden') && !state.wiz.result && !state.wiz.instId && !state.wiz.busy) {
      if (state.wiz.pendingInstId && state.wiz.pendingKind) {
        const found = state.installations.find((x) => x.id === state.wiz.pendingInstId);
        if (found) {
          state.wiz.instId = found.id;
          state.wiz.kind = state.wiz.pendingKind;
          state.wiz.pendingInstId = '';
          state.wiz.pendingKind = '';
          seedWizard(found);
        }
      }
      renderWizard();
    }
    if (opts && opts.reloadCustomerLicenses && state.customerFilter) {
      await loadCustomerLicenses();
    }
    // Something may just have been fixed here; do not leave its card up for a minute.
    bell?.reload();
    return true;
  }

  // The lamp says what is really known: when the data last loaded, or that it cannot be checked.
  // true = new data just arrived, false = could not check, null = reachable again.
  let dataLoadedAt = null;
  function setDataStatus(ok) {
    if (ok === true) dataLoadedAt = new Date();
    const text = ok === false ? 'Belum bisa diperiksa'
      : dataLoadedAt ? `Data dimuat ${dataLoadedAt.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}` : 'Memuat data…';
    // The top bar, and the account row that replaces it on narrow screens.
    for (const copy of ['', '-m']) {
      const box = $('data-status' + copy);
      if (!box) continue;
      box.classList.toggle('fail', ok === false);
      box.classList.toggle('wait', ok !== false && !dataLoadedAt);
      $('data-status-text' + copy).textContent = text;
    }
  }

  // The bell lives in notifications.js; here it only opens the page a card points at.
  let bell = null;
  function openNotification(dest) {
    if (dest.installationId) openServer(dest.customerId, dest.installationId);
    else navigate(dest.path);
  }

  async function enterConsole(op) {
    state.operator = op;
    if (!bell) bell = window.CendoryxNotifications?.create({ host: $('bell-root'), go: openNotification, onStatus: setDataStatus });
    // Not before a mandatory 2FA enrolment: the console is closed until then.
    if (mustEnroll(op)) bell?.stop();
    else bell?.start(op.role);
    $('setup-view').classList.add('hidden');
    $('login-view').classList.add('hidden');
    $('console-view').classList.remove('hidden');
    $('operator-badge').textContent = `${op.email} (${word(op.role)})`;
    if ($('operator-initials')) {
      const src = (op.display_name || op.email || 'OP').trim();
      const parts = src.split(/[\s@._-]+/).filter(Boolean);
      $('operator-initials').textContent = (parts.slice(0, 2).map((p) => p[0]).join('') || 'OP').toUpperCase();
    }
    const needs2FAEnroll = mustEnroll(op);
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
      $('section-title').textContent = 'Pasang kode pengaman (wajib)';
      try {
        const res = await api('POST', '/v1/operators/' + op.id + '/2fa/setup', {});
        state.pending2FASecret = res.data.totp_secret;
        if ($('self-enroll-secret')) $('self-enroll-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';
        renderQr($('self-enroll-qr'), res.data.otpauth_uri);
      } catch (e) {
        showAlert(e, true);
      }
      return;
    }
    if ($('self-enroll-2fa-panel')) $('self-enroll-2fa-panel').classList.add('hidden');
    consoleStatus = 'loading';
    navigate(((window.location && window.location.hash) || '').replace(/^#\/?/, ''), false);
    renderOverview();
    await loadAll().catch(() => {});
    // Reload/deep link: the customer route ran before its data; run it again for title and history.
    if (state.customerFilter) navigate('customer/' + state.customerFilter, false);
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
      showAlert(e, true);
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
        signOutToLogin('Kode pengaman aktif. Silakan masuk lagi dengan kode 6 angka.');
      } catch (e) {
        showAlert(e, true);
      }
    });
  }

  function showSetupWizard(statusData) {
    $('login-view').classList.add('hidden');
    $('console-view').classList.add('hidden');
    $('setup-view').classList.remove('hidden');
    const skipRow = $('wiz-skip-2fa');
    if (skipRow) skipRow.closest('label').classList.toggle('hidden', !(statusData && statusData.totp_skip_available));
    if (statusData && statusData.recovery_pack_downloaded) setPackDone('Paket pemulihan tersimpan');
    if (statusData && statusData.public_url && !$('wiz-public-url').value) $('wiz-public-url').value = statusData.public_url;
    warnNonHttps('wiz-public-url');
  }

  // An http address is kept, but Kode Koneksi cannot be made with it.
  function warnNonHttps(id) {
    const v = ($(id).value || '').trim();
    $(id + '-warn').classList.toggle('hidden', !v || isHttps(v));
  }

  function setPackDone(text) {
    $('wiz-pack-status').className = 'pill ok';
    $('wiz-pack-status').textContent = text;
    $('wiz-pack-hint').classList.add('hidden');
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
    bell?.stop();
    dataLoadedAt = null;
    setDataStatus(null);
    const prevEmail = state.operator && state.operator.email;
    state.operator = null;
    state.wiz = null;
    state.pending2FASecret = '';
    state.settings2FASecret = '';
    consoleStatus = 'loading';
    chooseMethod('');
    closeKoneksi();
    state.voidOpener = null;
    closeVoidDialog();
    if ($('yank-dialog').open) $('yank-dialog').close();
    for (const id of ['rekey-panel', 'key-action-form', 'pin-panel', 'op-stepup-panel', 'op-2fa-panel', 'operator-totp-box', 'settings-2fa-panel']) $(id)?.classList.add('hidden');
    for (const id of ['self-enroll-secret', 'settings-2fa-secret', 'op-2fa-secret', 'new-operator-totp', 'generated-release-token', 'wiz-totp-secret']) if ($(id)) $(id).textContent = '';
    for (const id of ['self-enroll-qr', 'settings-2fa-qr', 'op-2fa-qr', 'new-operator-totp-qr', 'wiz-totp-qr']) if ($(id)) clearEl($(id));
    for (const id of ['offline-ack-downgrade', 'void-confirm', 'rekey-ack', 'key-action-ack', 'yank-ack']) if ($(id)) $(id).checked = false;
    $('global-search').value = '';
    closeSearch();
    if (prevEmail && !$('login-email').value) {
      $('login-email').value = prevEmail;
    }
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
      $('wiz-enable-2fa').checked = true;
      $('wiz-totp-box').classList.remove('hidden');
      $('wiz-totp-code').required = true;
      if ($('wiz-skip-2fa')) { $('wiz-skip-2fa').checked = false; $('wiz-skip-2fa').addEventListener('change', syncWizardSkipState); }
      const totpRes = await api('POST', '/v1/setup/totp', { email: $('wiz-email').value || '' });
      state.setupTotpSecret = totpRes.data.totp_secret;
      $('wiz-totp-secret').textContent = totpRes.data.totp_secret + ' (' + totpRes.data.otpauth_uri + ')';
      renderQr($('wiz-totp-qr'), totpRes.data.otpauth_uri);
      showWizMsg('Kode setup benar. Lengkapi akun Pemilik di bawah ini.', false);
    } catch (e) {
      showWizMsg(e, true);
    }
  });

  for (const id of ['wiz-public-url', 'set-public-url']) $(id).addEventListener('input', () => warnNonHttps(id));

  $('wiz-download-pack-btn').addEventListener('click', async () => {
    showWizMsg('', false);
    try {
      const res = await api('POST', '/v1/setup/recovery-pack', {
        code: state.setupCode,
        passphrase: $('wiz-recovery-pass').value,
        public_url: $('wiz-public-url').value
      });
      triggerDownload(res.data.filename || 'cendoryx-license-recovery-pack.json', res.data.recovery_pack);
      setPackDone('Paket pemulihan terunduh');
      showWizMsg('Paket pemulihan terenkripsi diunduh. Simpan di lokasi aman.', false);
    } catch (e) {
      showWizMsg(e, true);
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
        warnNonHttps('wiz-public-url');
      }
      setPackDone(`Dipulihkan (${res.data.restored_keys} kunci, aktif: ${res.data.active_key_id})`);
      showWizMsg('Kunci otoritas dipulihkan dari paket pemulihan.', false);
    } catch (e) {
      showWizMsg(e, true);
    }
  });

  function syncBackupToggleState() {
    const passEl = $('set-backup-pass');
    const toggleEl = $('set-backup-enabled');
    if (!toggleEl) return;
    const s = state.settings || {};
    const ok = Boolean(s.backup_enabled || s.backup_passphrase_set || (passEl && passEl.value.trim().length >= 12));
    toggleEl.disabled = !ok;
    if (!ok) toggleEl.checked = false;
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
      showWizMsg('Isi kode 6 angka dari aplikasi pengaman untuk akun Pemilik.', true);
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
        trusted_proxies: $('wiz-trusted-proxies').value
      };
      await api('POST', '/v1/setup/complete', payload);
      clearSecrets();
      $('login-email').value = $('wiz-email').value;
      showLoginView();
    } catch (e) {
      showWizMsg(e, true);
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
      showFail($('login-error'), e);
      $('login-error').classList.remove('hidden');
    }
  });

  $('logout-btn').addEventListener('click', async () => {
    clearSecrets();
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

  // Satu baris: satu masalah, satu akibat, satu tombol menuju perbaikannya. Server mengirim
  // segera habis, belum diambil, terputus, dan kode kedaluwarsa; sisanya (sudah habis, identitas
  // ganda, pelanggan tanpa server) dihitung dari daftar yang sudah dimuat.
  const BLOCKED = 'dashboard MDM pelanggan hanya bisa dibaca dan HP baru tidak bisa ditambah.';

  function openServer(customerId, instId) {
    navigate('customer/' + customerId);
    selectInstallation(instId);
    $('installation-detail').scrollIntoView?.({ block: 'start' });
  }

  function instExpired(i) {
    // An expired set carries no expires_at; lapsed_at is absent for a cancelled one.
    if (i.latest_set_format >= 3 && i.aggregate) return Boolean(i.aggregate.lapsed_at);
    const l = i.latest_license;
    return Boolean(l) && !l.revoked_at && licExpired(l);
  }

  function attentionRows(ov) {
    const write = canIssue();
    const see = (cid) => ['Lihat pelanggan', () => navigate('customer/' + cid)];
    const renew = (cid, instId) => (write ? ['Perpanjang', () => openWizard({ customerId: cid, instId, kind: 'renew' })] : see(cid));
    const koneksi = (cid) => (write ? ['Buat Kode Koneksi', () => openKoneksi(cid)] : see(cid));
    const server = (cid, instId, label) => [label, () => openServer(cid, instId)];
    const row = (kind, tone, title, why, [label, run]) => ({ kind, tone, title, why, label, run });
    const urgent = [];
    const rows = [];
    const later = [];

    for (const a of ov.attention) {
      const iname = a.installation_id ? instLabel(a.installation_name, a.installation_id) : '';
      const inst = state.installations.find((i) => i.id === a.installation_id);
      const tone = a.severity === 'danger' ? 'bad' : 'warn';
      if (a.kind === 'expiring') {
        const grace = inst && inst.latest_set_format >= 3 ? '' : ' dan masa tenggang 14 hari lewat';
        rows.push(row(a.kind, tone, a.days < 0 ? `Lisensi ${a.customer_name} dalam masa tenggang` : `Lisensi ${a.customer_name} habis ${a.days === 0 ? 'hari ini' : 'dalam ' + a.days + ' hari'} (${fmtDay(a.at)})`,
          `${iname}: setelah habis${grace}, ${BLOCKED}`, renew(a.customer_id, a.installation_id)));
      } else if (a.kind === 'pending_pickup') {
        rows.push(row(a.kind, tone, `Lisensi ${a.customer_name} belum diambil`, `${iname}: perubahan sejak ${fmtDay(a.at)} belum berlaku di pelanggan.`, server(a.customer_id, a.installation_id, 'Periksa server')));
      } else if (a.kind === 'silent') {
        rows.push(row(a.kind, tone, `Server ${iname} (${a.customer_name}) terputus ${a.days} hari`, 'Perubahan lisensi tidak sampai ke server ini.', server(a.customer_id, a.installation_id, 'Periksa server')));
      } else if (a.kind === 'customer_update_failed') {
        rows.push(row(a.kind, tone, `Pembaruan server ${a.customer_name} gagal`, `${iname}: server belum memakai versi baru. Hubungi pelanggan.`, server(a.customer_id, a.installation_id, 'Periksa server')));
      } else {
        rows.push(row('registration_expired', tone, `Kode Koneksi ${a.customer_name} kedaluwarsa tanpa dipakai`, 'Server pelanggan belum tersambung.', koneksi(a.customer_id)));
      }
    }
    for (const i of state.installations) {
      const cust = state.customers.find((c) => c.id === i.customer_id);
      const iname = instLabel(i.name, i.id);
      const cname = (cust && cust.name) || i.customer_name || '';
      if (i.duplicate_warning) urgent.push(row('duplicate_identity', 'bad', `Identitas ganda di server ${iname} (${cname})`, 'Dua mesin memakai identitas yang sama; lisensi bisa terpakai di salinan yang tidak sah.', server(i.customer_id, i.id, 'Periksa identitas')));
      if (cust && cust.active && instExpired(i)) urgent.push(row('expired', 'bad', `Lisensi ${cname} sudah habis`, `${iname}: ${BLOCKED}`, renew(i.customer_id, i.id)));
    }
    for (const c of state.customers) {
      if (!c.active || state.installations.some((i) => i.customer_id === c.id)) continue;
      if (ov.attention.some((a) => a.customer_id === c.id && a.kind === 'registration_expired')) continue;
      later.push(row('no_server', 'idle', `${c.name} belum punya server MDM`, 'Pelanggan belum bisa memakai produk.', koneksi(c.id)));
    }
    const all = urgent.concat(rows, later);
    const total = all.length + Math.max(0, (ov.attention_total || 0) - ov.attention.length);
    return { list: all, total };
  }

  // Several of one kind become one row, as in the notification panel. Opening it keeps every
  // item with its own action.
  const GROUP_WHY = {
    expired: 'Dashboard MDM pelanggan hanya bisa dibaca dan HP baru tidak bisa ditambah.',
    expiring: `Setelah habis, ${BLOCKED}`,
    pending_pickup: 'Perubahan belum berlaku di pelanggan.',
    silent: 'Perubahan lisensi tidak sampai ke server-server ini.',
    customer_update_failed: 'Server belum memakai versi baru. Hubungi pelanggan.',
    duplicate_identity: 'Lisensi bisa terpakai di salinan yang tidak sah.',
    registration_expired: 'Server pelanggan belum tersambung.',
    no_server: 'Pelanggan belum bisa memakai produk.',
  };
  const TONES = { bad: ['Penting', 'bad'], warn: ['Perlu dicek', 'warn'], idle: ['Belum lengkap', ''] };
  const attentionOpen = new Set();

  function attentionItem(kind, tone, title, why) {
    const li = el('li', 'attention-row ' + tone);
    const glyph = window.CendoryxNotifications?.iconFor(kind);
    if (glyph) {
      const tile = el('span', 'icon-tile ' + (tone === 'warn' ? '' : tone));
      tile.appendChild(glyph);
      li.appendChild(tile);
    }
    const body = el('div', 'attn-body');
    body.appendChild(el('strong', '', title));
    body.appendChild(el('div', 'muted', why));
    li.appendChild(body);
    const end = el('div', 'attn-end');
    end.appendChild(el('span', 'pill ' + TONES[tone][1], TONES[tone][0]));
    li.appendChild(end);
    return { li, end };
  }

  function singleAttention(a) {
    const { li, end } = attentionItem(a.kind, a.tone, a.title, a.why);
    end.appendChild(actionButton(a.label, 'small', a.run));
    return li;
  }

  function groupAttention(kind, items) {
    const tone = ['bad', 'warn'].find((t) => items.some((a) => a.tone === t)) || 'idle';
    const { li, end } = attentionItem(kind, tone, window.CendoryxNotifications.title({ type: kind, count: items.length }), GROUP_WHY[kind]);
    const sub = el('ul', 'attn-group');
    for (const a of items) sub.appendChild(singleAttention(a));
    const toggle = actionButton('', 'small', () => {
      if (!attentionOpen.delete(kind)) attentionOpen.add(kind);
      show();
    });
    function show() {
      const open = attentionOpen.has(kind);
      toggle.textContent = open ? 'Tutup daftar' : `Lihat ${items.length}`;
      toggle.setAttribute('aria-expanded', String(open));
      sub.classList.toggle('hidden', !open);
    }
    show();
    end.appendChild(toggle);
    li.appendChild(sub);
    return li;
  }

  function renderAttention(ov) {
    const list = $('attention-list');
    clearEl(list);
    const { list: rows, total } = attentionRows(ov);
    $('attention-count').textContent = total ? String(total) : '';
    if (!rows.length) {
      list.appendChild(el('li', 'empty-state', 'Aman: tidak ada yang perlu ditindak sekarang.'));
      return;
    }
    const kinds = new Map();
    for (const a of rows) kinds.set(a.kind, (kinds.get(a.kind) || []).concat(a));
    for (const [kind, items] of kinds) {
      if (items.length > 1 && window.CendoryxNotifications) list.appendChild(groupAttention(kind, items));
      else for (const a of items) list.appendChild(singleAttention(a));
    }
    if (total > rows.length) list.appendChild(el('li', 'muted', `${total - rows.length} hal lain muncul setelah yang di atas beres.`));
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
    if (!total) bar.appendChild(el('span', 'seg-empty', 'Belum ada server'));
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
    const iname = inst ? instLabel(inst.name, inst.id) : 'server';
    const forCust = cust ? ' untuk ' + cust : '';
    const T = {
      'license.issue': `${actor} memberi lisensi${forCust}`,
      'license.revoke': `${actor} membatalkan lisensi${forCust}`,
      'license.offline_sign': `${actor} membuat file lisensi${forCust}`,
      'installation.activate': `${iname}${cust ? ' (' + cust + ')' : ''} berhasil diaktivasi`,
      'installation.register': `${iname}${cust ? ' (' + cust + ')' : ''} terdaftar`,
      'installation.rekey': `${actor} mengganti identitas ${iname}`,
      'installation.pin': `${actor} mengatur versi ${iname}`,
      'installation.clear_duplicate_warning': `${actor} menghapus peringatan identitas ganda ${iname}`,
      'installation.duplicate_identity': `Identitas ganda terdeteksi pada ${iname}`,
      'customer.create': `${actor} menambahkan pelanggan ${d.name || cust}`,
      'customer.update': `${actor} mengubah data pelanggan ${d.name || cust}`,
      'registration_code.create': `${actor} membuat kode registrasi${forCust}`,
      'registration_code.revoke': `${actor} membatalkan kode registrasi`,
      'activation_code.create': `${actor} membuat kode aktivasi${forCust}`,
      'activation_code.revoke': `${actor} membatalkan kode aktivasi`,
      'operator.login': `${actor} masuk ke konsol`,
      'operator.create': `${actor} menambahkan operator`,
      'operator.update': `${actor} mengubah operator`,
      'release.upload': `${actor} mengunggah rilis`,
      'release.promote': `${actor} mempromosikan rilis`,
      'release.yank': `${actor} menarik rilis`,
      'backup.run': `${actor} menjalankan backup`,
      'settings.update': `${actor} mengubah pengaturan`,
      'license.convert_v3': `Format lisensi ${iname} diperbarui`,
      'operator.bootstrap': 'Akun Pemilik pertama dibuat',
      'license.renew': `${actor} memperpanjang lisensi${forCust}`,
      'license.package_issue': `${actor} menambah paket lisensi${forCust}`,
      'license.package_void': `${actor} membatalkan paket lisensi${forCust}`,
      'license.discard': 'Lisensi dari tugas yang gagal dihapus',
      'operator.2fa_enable': `${actor} mengaktifkan kode pengaman`,
      'operator.2fa_disable': `${actor} menonaktifkan kode pengaman`,
      'operator.2fa_reset': `${actor} mengatur ulang kode pengaman operator`,
      'task.propose': `${actor} mengusulkan tugas jarak jauh`,
      'task.cancel': `${actor} membatalkan tugas jarak jauh`,
      'task.expired': 'Tugas jarak jauh kedaluwarsa',
      'task.pending_customer_approval': `Tugas menunggu persetujuan pelanggan (${iname})`,
      'task.customer_approved': `Tugas disetujui pelanggan (${iname})`,
      'task.customer_rejected': `Tugas ditolak pelanggan (${iname})`,
      'task.succeeded': `Tugas selesai di ${iname}`,
      'task.failed': `Tugas gagal di ${iname}`,
      'task.manual_check_required': `Tugas di ${iname} perlu diperiksa manual`,
      'task.manual_recovery_required': `Tugas di ${iname} perlu dipulihkan manual`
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
      ['Kode pengaman akun Anda', state.operator && state.operator.totp_enabled ? 'Aktif' : 'Belum aktif', state.operator && state.operator.totp_enabled ? 'ok' : 'warn'],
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
    $('overview-status').textContent = failed ? 'Perlu tindakan belum bisa diperiksa: data gagal dimuat. Periksa sambungan, lalu tekan Coba lagi.' : '';
    $('overview-error').classList.toggle('hidden', !failed);
    $('overview-data').classList.toggle('hidden', failed);
    $('overview-empty').classList.add('hidden');
    $('overview-grid').classList.add('hidden');
    $('attention-card').classList.add('hidden');
    $('kpi-expiring-card').classList.remove('attn');
    $('kpi-pending-card').classList.remove('attn');
    if (!ov) {
      for (const id of ['kpi-customers', 'kpi-installations', 'kpi-licenses', 'kpi-expiring', 'kpi-pending']) setKpi(id, null, false);
    } else {
      setKpi('kpi-customers', ov.customers.active, true, ov.customers.inactive ? `Aktif · ${ov.customers.inactive} nonaktif` : 'Aktif');
      setKpi('kpi-installations', ov.installations.total, true, `${ov.installations.checked_in_24h} terhubung ≤ 24 jam`);
      setKpi('kpi-licenses', ov.licenses.active, true, `${ov.licenses.seats} jatah`);
      setKpi('kpi-expiring', ov.licenses.expiring_30d, true);
      setKpi('kpi-pending', ov.licenses.pending_pickup, true);
      $('kpi-expiring-card').classList.toggle('attn', ov.licenses.expiring_30d > 0);
      $('kpi-pending-card').classList.toggle('attn', ov.licenses.pending_pickup > 0);
      if (ov.customers.total === 0) {
        $('overview-empty').classList.remove('hidden');
        renderSystemStatus();
      } else {
        $('overview-grid').classList.remove('hidden');
        $('attention-card').classList.remove('hidden');
        renderAttention(ov);
        renderDelivery(ov);
        renderActivity(ov);
      }
    }
    $('license-prerequisite').textContent = !ready ? 'Data pelanggan belum tersedia.' : hasCustomer ? 'Pilih cara pelanggan mengaktifkan lisensi.' : 'Belum ada pelanggan aktif. Tambahkan pelanggan dari menu Pelanggan.';
    document.querySelectorAll('[data-method]').forEach((btn) => { btn.disabled = !ready || !hasCustomer || !canWrite; });
    for (const [id, rows, message] of [['customers-table', state.customers, 'Belum ada pelanggan. Satu halaman pelanggan berisi server MDM, lisensi, dan kode miliknya.' + (canWrite ? '' : ' Pemilik atau Operator yang bisa menambahkannya.')]]) {
      const table = $(id);
      const wrap = table.closest('.table-wrap') || table;
      let empty = $(id + '-empty');
      if (!empty) {
        empty = document.createElement('p');
        empty.id = id + '-empty';
        empty.className = 'empty-state';
        wrap.before(empty);
      }
      setEmpty(empty, !ready ? 'Memuat data konsol…' : rows.length ? '' : message, ready && !rows.length && canWrite ? 'Tambah pelanggan' : '', () => $('customer-add-open').click());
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

  // The offline form is two clicks: show what signing would produce, then sign exactly that.
  let offlinePreview = null;

  function resetOfflinePreview() {
    offlinePreview = null;
    $('offline-ack-downgrade').checked = false; // consent belongs to the plan that was on screen
    $('offline-preview').classList.add('hidden');
    $('offline-submit').textContent = 'Periksa isian';
  }

  function showOfflinePreview({ known, format_version: format, plan }) {
    const box = $('offline-preview');
    while (box.firstChild) box.removeChild(box.firstChild);
    const line = (text, strong) => box.appendChild(el(strong ? 'strong' : 'p', strong ? '' : 'mt-xs', text));
    const until = (x) => (x.expires_at ? 'sampai ' + fmtDay(x.expires_at) : 'tanpa batas waktu');
    const packages = (title, list) => {
      line(title);
      for (const p of list) line(`• ${PKG_LABELS[p.kind] || p.kind}: ${p.seats} jatah, ${cap(p.edition)}, ${until(p)}${p.counted ? '' : ' (tidak dihitung)'}`);
    };
    line('Periksa sebelum membuat file', true);
    if (format !== 3) {
      line('Permintaan dari MDM sebelum 0.3.0: file berformat lama (v2) dan isinya persis isian di atas.');
    } else {
      if (!known) {
        line('Server ini BELUM tercatat. Isian menjadi seluruh lisensi pelanggan: isi total jatah dan edisi tertinggi yang menjadi haknya.');
      } else {
        line('Server ini sudah tercatat.' + (plan.action === 'renew'
          ? ' Isian hanya mengubah paket utama: paket tambahan tetap dihitung, dan bulan DITAMBAHKAN ke sisa masa paket utama.'
          : ' Paket utama diganti dengan isian, dihitung dari hari ini; paket tambahan tetap dihitung.'));
        packages('Tercatat sekarang:', plan.packages_before);
      }
      packages('Setelah file dibuat:', plan.packages_after);
      // after.expires_at is the first package to end, so the total only holds until then.
      line(`Hasil akhir: ${plan.after.seats_total} jatah, edisi ${cap(plan.after.edition)}. Jumlah ini berlaku ${until(plan.after)}.`, true);
      for (const w of plan.warnings) line(w.message);
      if (lockedText(plan)) line(lockedText(plan));
      if (plan.requires.includes('acknowledge_downgrade')) line('Jatah atau edisi turun: centang persetujuan di bawah sebelum membuat file.');
    }
    line('Bila tidak sesuai, ubah isian lalu periksa lagi.');
    box.classList.remove('hidden');
    $('offline-submit').textContent = 'Beri lisensi (buat file)';
  }

  for (const type of ['input', 'change']) {
    $('offline-form').addEventListener(type, (ev) => {
      if (!['offline-password', 'offline-totp', 'offline-ack-downgrade'].includes(ev.target?.id)) resetOfflinePreview();
    });
  }

  function chooseMethod(next) {
    clearSecrets();
    resetOfflinePreview();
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
  const TERM_LABELS = { monthly: 'Bulanan', annual: 'Tahunan', perpetual: 'Tanpa batas waktu' };

  function cap(s) { s = String(s || ''); if (s === 'professional') return 'Profesional'; return s.charAt(0).toUpperCase() + s.slice(1); }
  function shortId(id) { id = String(id || ''); return id.length > 14 ? id.slice(0, 8) + '…' + id.slice(-4) : id; }
  // A UUID is never a name: an installation without a name shows a short id instead of 36 characters.
  function instLabel(name, id) { return name && !UUID_RE.test(name) ? name : 'Server ' + String(id || name || '').slice(0, 8); }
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
  // ---- Kode Koneksi ------------------------------------------------------------------------
  // Isinya hanya ada di DOM dialog dan dikosongkan saat ditutup: tidak ke log, URL, atau storage.
  function isHttps(u) { try { return new URL(u).protocol === 'https:'; } catch { return false; } }

  function encodeKoneksi(u, k, f) {
    const bin = String.fromCharCode(...new TextEncoder().encode(JSON.stringify({ u, k, f })));
    return 'CDX1.' + btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }

  const koneksiReady = () => isHttps(state.publicUrl) && /^[0-9a-f]{64}$/.test(state.authorityFingerprint || '');

  function clearKoneksi() {
    for (const id of ['koneksi-code', 'koneksi-url', 'reg-code-value']) $(id).textContent = '';
    $('reg-code-result').classList.add('hidden');
    $('reg-code-error').classList.add('hidden');
    $('reg-code-form').classList.remove('hidden');
    $('koneksi-detail').open = false;
    $('copy-koneksi').textContent = 'Salin Kode Koneksi';
  }

  function closeKoneksi() {
    clearKoneksi();
    if ($('koneksi-dialog').open) $('koneksi-dialog').close();
  }

  function showKoneksiWarning() {
    const owner = state.operator?.role === 'owner';
    const missing = !isHttps(state.publicUrl);
    $('koneksi-warning').classList.toggle('hidden', !missing);
    $('koneksi-warning-text').textContent = !missing ? '' : 'Alamat publik License Server belum diisi atau bukan https, jadi Kode Koneksi belum bisa dibuat. ' +
      (owner ? 'Isi di Pengaturan → Server & pemberitahuan.' : 'Hubungi Pemilik untuk mengisinya.');
    $('koneksi-settings').classList.toggle('hidden', !(missing && owner));
    $('koneksi-submit').textContent = koneksiReady() ? 'Buat Kode Koneksi' : 'Buat kode registrasi saja (isi manual)';
  }

  function openKoneksi(customerId) {
    if (!canIssue() || !customerId) return;
    if (state.customerFilter !== customerId) navigate('customer/' + customerId);
    clearKoneksi();
    $('reg-code-customer').value = customerId;
    showKoneksiWarning();
    const dlg = $('koneksi-dialog');
    if (!dlg.open) dlg.showModal?.();
  }

  async function copyText(text, okMsg) {
    try { await navigator.clipboard.writeText(text); showAlert(okMsg, false); } catch { showAlert('Clipboard tidak tersedia. Pilih teks dan salin manual.', true); }
  }

  // ---- Customer detail: KPI strip, tabs, license history, license detail -------------------
  function isLive(inst) {
    if (inst && inst.aggregate && inst.latest_set_format >= 3) return inst.aggregate.state === 'valid';
    return licLive(inst && inst.latest_license);
  }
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
    $('ck-installs-sub').textContent = insts.filter((i) => i.last_checkin_at && Date.now() - new Date(i.last_checkin_at) < 86400000).length + ' terhubung ≤ 24 jam';
    $('ck-active').textContent = String(live.length);
    $('ck-active-sub').textContent = 'dari ' + insts.length + ' server';
    const used = live.reduce((n, i) => n + (i.seats_used || 0), 0);
    // A server holding a v3 set has no latest_license: its numbers are in the aggregate.
    const ent = (i) => (i.aggregate && i.latest_set_format >= 3 ? { seats: i.aggregate.seats_total, expires_at: i.aggregate.expires_at } : i.latest_license);
    const quota = live.reduce((n, i) => n + ent(i).seats, 0);
    $('ck-seats').textContent = live.length ? used + ' / ' + quota : '—';
    $('ck-seats-sub').textContent = live.length ? 'dari jatah perangkat' : 'belum ada lisensi aktif';
    let soon = null;
    for (const i of live) if (ent(i).expires_at && (!soon || new Date(ent(i).expires_at) < new Date(ent(soon).expires_at))) soon = i;
    $('ck-expiry').textContent = soon ? fmtDay(ent(soon).expires_at) : '—';
    $('ck-expiry-sub').textContent = soon ? instLabel(soon.name, soon.id) : 'tidak ada masa berlaku';
    const nHist = insts.reduce((n, i) => n + ((state.licHist[i.id] && state.licHist[i.id].list.length) || 0), 0);
    $('ctab-n-installs').textContent = String(insts.length);
    $('ctab-n-licenses').textContent = String(nHist);
    $('ctab-n-licenses').classList.toggle('hidden', !nHist); // package servers have no license records to count
    $('ctab-n-codes').textContent = String(state.registrationCodes.filter((r) => r.customer_id === cid).length + state.codes.filter((c) => c.customer_id === cid).length);
    renderCustomerActivationCodes();
    renderLicenseHistory();
  }

  function renderCustomerActivationCodes() {
    const body = $('cust-act-table').querySelector('tbody');
    clearEl(body);
    const rows = state.codes.filter((c) => c.customer_id === state.customerFilter);
    $('ctab-n-codes').textContent = String(rows.length + state.registrationCodes.filter((r) => r.customer_id === state.customerFilter).length);
    const cid = state.customerFilter;
    setEmpty($('cust-act-empty'), rows.length ? '' : 'Belum ada kode aktivasi. Dipakai hanya bila server tidak bisa disambungkan dengan Kode Koneksi.',
      canIssue() ? 'Buat kode aktivasi' : '', () => openMethod('code', cid));
    $('cust-act-wrap').classList.toggle('hidden', rows.length === 0);
    for (const ac of rows) {
      const tr = el('tr');
      tr.appendChild(cell((ac.code_prefix || '') + '…', 'mono'));
      tr.appendChild(cell(`${cap(ac.edition)} · ${ac.seats} jatah · ${TERM_LABELS[ac.term] || ac.term}`));
      tr.appendChild(cell(ac.used_at ? 'Sekali pakai' : fmtDay(ac.expires_at)));
      const td = el('td');
      let st = ['Tersedia', 'ok'];
      if (ac.used_at) st = ['Terpakai', ''];
      else if (ac.revoked_at) st = ['Dibatalkan', 'bad'];
      else if (new Date(ac.expires_at) < new Date()) st = ['Kedaluwarsa', 'bad'];
      td.appendChild(pill(st[0], st[1]));
      tr.appendChild(td);
      body.appendChild(tr);
    }
  }

  function showCustomerSection(target) {
    renderLicenseHistory();
    void loadCustomerLicenses();
    if (target) $('cpane-' + target).scrollIntoView?.({ block: 'start' });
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
    if (l.kind === 'trial') return 'Uji coba 1 bulan';
    const o = list[i + 1];
    if (!o) return 'Baru';
    if (l.edition !== o.edition) return 'Ubah edisi';
    if (l.seats > o.seats) return 'Tambah jatah';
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
    if (d === 'dicabut') return pill('Dibatalkan', 'bad');
    if (inst && inst.latest_set_format >= 3) return pill('Tidak berlaku · diganti paket', '');
    return d === 'terpasang' ? pill('Aktif · terpasang', 'ok') : pill('Belum diambil MDM', 'warn');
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
    txt.appendChild(document.createTextNode(' sudah dibatalkan. ' + b.instName + ' kini '));
    txt.appendChild(el('strong', '', 'tanpa lisensi aktif'));
    // A v3 MDM reads an empty set as expired; only a v2 revoke shows “Dicabut” (ADR 0066).
    txt.appendChild(document.createTextNode('; MDM akan menampilkan ' + (b.isSet ? '“Lisensi kedaluwarsa”' : '“Dicabut”') + ' saat terhubung berikutnya. Pembatalan tidak bisa diurungkan — untuk memulihkan layanan, beri lisensi baru.'));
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
    let label = ''; let run = null;
    let legacy = false;
    const v3 = insts.find((i) => i.id === state.licInst && i.aggregate && i.latest_set_format >= 3);
    if (!insts.length) {
      text = 'Belum ada lisensi. Lisensi menentukan berapa HP boleh dikelola pelanggan; sambungkan server MDM dulu.';
      if (canIssue()) { label = 'Buat Kode Koneksi'; run = () => openKoneksi(state.customerFilter); }
    }
    else if (!canIssue()) text = 'Riwayat lisensi hanya tersedia untuk operator.';
    else if (!hist) text = 'Memuat riwayat lisensi…';
    else if (hist.status !== 'ready') text = 'Riwayat lisensi gagal dimuat. Muat ulang halaman atau coba lagi.';
    else if (v3) {
      // A v3 set is kept as packages, not license records: renew and void live in the server detail.
      const a = v3.aggregate;
      text = (a.state === 'valid'
        ? `${cap(a.edition)} · ${a.seats_total} jatah · ${a.expires_at ? 'berlaku sampai ' + fmtDay(a.expires_at) : 'tanpa batas waktu'}.`
        : 'Tidak ada paket aktif.') + ' Perpanjang atau batalkan dari detail server.';
      // Records from before the packages stay listed so they can be cancelled.
      legacy = hist.list.length > 0;
      if (legacy) text += ' Baris di bawah adalah catatan lisensi lama; membatalkannya tidak mengubah paket.';
      label = 'Buka paket lisensi';
      run = () => { state.selectedInstallTab = 'license'; openServer(state.customerFilter, state.licInst); };
    }
    else if (!hist.list.length) {
      text = 'Server ini belum pernah diberi lisensi. Lisensi menentukan berapa HP boleh dikelola.';
      label = 'Beri lisensi';
      run = () => openWizard({ customerId: state.customerFilter, instId: state.licInst });
    }
    setEmpty(msg, text, label, run);
    // Packages stack, so the one-license rule does not apply to them.
    $('lic-hist-note').classList.toggle('hidden', Boolean(v3));
    $('lic-hist-wrap').classList.toggle('hidden', Boolean(text) && !legacy);
    if (text && !legacy) return;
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
        const btn = el('button', 'btn small danger', 'Batalkan');
        btn.type = 'button';
        btn.onclick = (ev) => { ev.stopPropagation(); openVoidDialog(l, inst); };
        tdAct.appendChild(btn);
      }
      tr.appendChild(tdAct);
      body.appendChild(tr);
    });
  }

  async function openPackageVoidDialog(pkg, inst, activeCount) {
    const modal = $('void-modal');
    if (!modal || !pkg || !inst) return;
    const isLast = activeCount <= 1;
    state.voidTarget = { mode: 'package', pkg, inst, isLast, isLatest: isLast, confirmConversion: false, plan: null };
    $('void-modal-title').textContent = 'Batalkan lisensi: ' + (PKG_LABELS[pkg.kind] || pkg.kind);
    const expText = pkg.term === 'perpetual' ? 'permanen' : (pkg.expires_at ? 'berakhir ' + fmtDay(pkg.expires_at) : '—');
    $('void-modal-sub').textContent = `${instLabel(inst.name, inst.id)} · ${PKG_LABELS[pkg.kind] || pkg.kind} · ${cap(pkg.edition)} · ${pkg.seats} jatah · ${expText}`;
    const warnEl = $('void-modal-warn-text');
    clearEl(warnEl);
    warnEl.appendChild(el('strong', '', 'Pembatalan tidak bisa diurungkan. '));
    if (isLast) {
      warnEl.appendChild(document.createTextNode('Ini lisensi aktif terakhir di server ini. Setelah dibatalkan, server tidak lagi berlisensi.'));
      $('void-confirm-label').textContent = 'Saya mengerti ini lisensi aktif terakhir dan server menjadi tidak berlisensi.';
    } else {
      warnEl.appendChild(document.createTextNode('Lisensi ini dihapus dari server; lisensi lain di server ini tetap berlaku.'));
      $('void-confirm-label').textContent = 'Saya mengerti lisensi ini akan dibatalkan permanen.';
    }
    $('void-foot-hint').textContent = 'Tindakan ini dicatat permanen di riwayat aktivitas.';
    $('void-modal-error').textContent = '';
    $('void-modal-error').classList.add('hidden');
    $('void-reason').value = '';
    $('void-password').value = '';
    $('void-totp').value = '';
    $('void-confirm').checked = false;
    $('void-submit').disabled = false;
    state.voidOpener = document.activeElement;
    modal.classList.remove('hidden');
    $('void-reason').focus();
    const effect = el('div', 'mt-xs', 'Menghitung akibatnya…');
    warnEl.appendChild(effect);
    try {
      const pr = await api('POST', '/v1/installations/' + encodeURIComponent(inst.id) + '/license-plan', {
        action: 'void',
        package_id: pkg.package_id
      });
      if (state.voidTarget && state.voidTarget.pkg && state.voidTarget.pkg.package_id === pkg.package_id) {
        state.voidTarget.plan = pr.data;
        clearEl(effect);
        for (const t of cancelEffect(pr.data)) effect.appendChild(el('div', 'mt-xs', t));
        if (pr.data && Array.isArray(pr.data.requires) && pr.data.requires.includes('confirm_conversion')) {
          state.voidTarget.confirmConversion = true;
          $('void-confirm-label').textContent += ' Konversi ke v3 juga menghanguskan sisa masa tenggang v2.';
        }
      }
    } catch {
      effect.textContent = 'Akibatnya belum bisa dihitung. Tutup dialog ini lalu coba lagi.';
    }
  }

  function openVoidDialog(lic, inst) {
    const modal = $('void-modal');
    if (!modal || !lic) return;
    const instObj = state.installations.find((x) => x.id === lic.installation_id) || inst;
    // On a v3 server the packages are the license, so no license record is the one in force.
    const isV3 = Boolean(instObj && instObj.latest_set_format >= 3);
    const isLatest = !isV3 && (!instObj || !instObj.latest_license || instObj.latest_license.id === lic.id);
    state.voidTarget = { mode: 'legacy', lic, inst: instObj, isLatest };
    $('void-modal-title').textContent = 'Batalkan lisensi ' + licCode(lic.id);
    const expText = lic.expires_at ? 'berakhir ' + fmtDay(lic.expires_at) : 'permanen';
    $('void-modal-sub').textContent = `${instLabel(instObj && instObj.name, lic.installation_id)} · ${cap(lic.edition)} · ${lic.seats} jatah · ${expText}`;
    const warnEl = $('void-modal-warn-text');
    clearEl(warnEl);
    if (isLatest) {
      warnEl.appendChild(el('strong', '', 'Pembatalan tidak bisa diurungkan.'));
      warnEl.appendChild(document.createTextNode(' MDM server ini akan menampilkan “Dicabut” saat terhubung berikutnya: hanya bisa dibaca dan HP baru tidak bisa ditambah. HP yang sudah terdaftar tetap jalan. Untuk memulihkan, Anda harus memberikan lisensi baru.'));
      $('void-confirm-label').textContent = 'Saya mengerti lisensi ini akan dibatalkan dan server tidak berlisensi sampai lisensi baru diberikan.';
      $('void-foot-hint').textContent = 'Setelah dibatalkan, tombol “Beri lisensi baru” muncul di halaman ini.';
    } else {
      warnEl.appendChild(el('strong', '', 'Pembatalan tidak bisa diurungkan.'));
      warnEl.appendChild(document.createTextNode(' Lisensi lama ini dibatalkan permanen; lisensi aktif server saat ini tetap berlaku.'));
      $('void-confirm-label').textContent = 'Saya mengerti lisensi lama ini akan dicabut permanen dan dicatat di riwayat aktivitas.';
      $('void-foot-hint').textContent = 'Tindakan ini dicatat permanen di riwayat aktivitas.';
    }
    $('void-modal-error').textContent = '';
    $('void-modal-error').classList.add('hidden');
    $('void-reason').value = '';
    $('void-password').value = '';
    $('void-totp').value = '';
    $('void-confirm').checked = false;
    $('void-submit').disabled = false;
    state.voidOpener = document.activeElement;
    modal.classList.remove('hidden');
    $('void-reason').focus();
  }

  function closeVoidDialog() {
    const modal = $('void-modal');
    if (!modal) return;
    modal.classList.add('hidden');
    clearSecrets();
    state.voidTarget = null;
    state.voidOpener?.focus?.();
  }

  async function openLicenseDetail(l, list, idx, inst) {
    state.licDetailId = l.id;
    renderLicenseHistory();
    const box = $('license-detail');
    box.classList.remove('hidden');
    $('ld-code').textContent = licCode(l.id);
    let det = null;
    try { det = (await api('GET', '/v1/licenses/' + encodeURIComponent(l.id))).data; } catch (e) { showAlert(e, true); }
    if (state.licDetailId !== l.id) return;
    const lic = det ? det.license : l;
    const grid = $('ld-grid');
    clearEl(grid);
    const add = (k, v) => { grid.appendChild(el('dt', '', k)); const dd = el('dd'); if (typeof v === 'string') dd.textContent = v; else dd.appendChild(v); grid.appendChild(dd); };
    add('Kode / ID lisensi', el('span', 'mono', lic.id));
    add('Server', det ? instLabel(det.installation.name, det.installation.id) + ' · ' + (det.installation.customer_name || '') : instLabel(inst && inst.name, l.installation_id));
    add('Jenis', licKind(list, idx) + (lic.kind === 'trial' ? ' (label TRIAL)' : ''));
    add('Edisi · jatah', `${cap(lic.edition)} · ${lic.seats} jatah`);
    add('Jangka', TERM_LABELS[lic.term] || lic.term);
    add('Masa berlaku', licPeriod(lic));
    add('Maintenance', lic.maintenance_until ? 's.d. ' + fmtDay(lic.maintenance_until) : '—');
    add('Diterbitkan', fmtDT(lic.created_at));
    add('Kunci penanda tangan', lic.key_id + ' · format v' + lic.format_version);
    add('Status', licStatusPill(lic, inst));
    const dState = det ? det.delivery_state : '';
    add('Penyaluran ke MDM', dState === 'digantikan' ? 'Digantikan lisensi yang lebih baru' : (DELIVERY_LABELS[dState] || DELIVERY_LABELS.belum_terbit)[0]);
    add('Terakhir terhubung', det && det.installation.last_check_in_at ? fmtDT(det.installation.last_check_in_at) + ' · ' + relTime(det.installation.last_check_in_at) : 'Belum pernah');
    if (lic.revoked_at) add('Dibatalkan', fmtDT(lic.revoked_at) + (lic.revoked_reason ? ' · ' + lic.revoked_reason : ''));
    const hist = $('ld-history');
    clearEl(hist);
    const events = (det ? det.history : []).map((x) => [x.at, x.kind === 'issued' ? 'Diterbitkan' : x.kind === 'revoked' ? 'Dibatalkan' + (x.note ? ' — ' + x.note : '') : x.kind]);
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
      } catch (e) { showAlert(e, true); }
    };
    const canRevoke = canIssue() && !lic.revoked_at;
    $('ld-revoke-open').classList.toggle('hidden', !canRevoke);
    $('ld-revoke-open').onclick = () => openVoidDialog(lic, (det && det.installation) || inst);
    if (box.scrollIntoView) box.scrollIntoView({ block: 'nearest' });
  }

  function globalKindText(l) {
    switch (l.action_kind) {
      case 'trial': return 'Uji coba';
      case 'baru': return 'Baru';
      case 'ubah_edisi': return 'Ubah edisi';
      case 'tambah_seat': return 'Tambah jatah';
      case 'tambah_edisi': return 'Tambah edisi';
      case 'perpanjang': return 'Perpanjang';
      default: return l.kind === 'trial' ? 'Uji coba' : 'Baru';
    }
  }

  function globalDeliveryPill(l) {
    switch (l.delivery_state) {
      case 'terpasang': return pill('Terpasang di MDM', 'ok');
      case 'terbit_belum_diambil': return pill('Belum diambil MDM', 'warn');
      case 'dicabut': return pill('Dibatalkan', 'bad');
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
    if (!canIssue()) text = 'Daftar lisensi lintas pelanggan hanya tersedia untuk peran Operator dan Pemilik.';
    else if (gl.status === 'loading' && !gl.items.length) text = 'Memuat daftar lisensi…';
    else if (gl.status === 'error') text = 'Daftar lisensi gagal dimuat. Muat ulang halaman atau coba lagi.';
    else if (gl.status === 'ready' && !gl.items.length) text = (gl.q || gl.filterStatus || gl.expiring) ? 'Tidak ada lisensi yang cocok dengan filter saat ini.' : 'Belum ada lisensi yang diterbitkan.';
    const none = text === 'Belum ada lisensi yang diterbitkan.';
    setEmpty(msg, none ? 'Belum ada lisensi. Lisensi semua pelanggan terkumpul di sini, lengkap dengan yang segera habis.' : text,
      none && canIssue() ? 'Pilih pelanggan' : '', () => navigate('customers'));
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
      tr.appendChild(cell(l.revoked_at ? '—' : l.term === 'perpetual' ? 'Tanpa batas waktu' : fmtDay(l.expires_at)));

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
    // A package has no license record of its own: it is managed from the server detail.
    if (l.format_version >= 3) {
      state.selectedInstallTab = 'license';
      openServer(l.customer_id, l.installation_id);
      return;
    }
    navigate('customer/' + l.customer_id);
    state.licInst = l.installation_id;
    state.licDetailId = l.id;
    showCustomerSection('licenses');
    const [directRes] = await Promise.all([
      api('GET', '/v1/installations/' + encodeURIComponent(l.installation_id) + '/licenses').catch(() => null),
      refreshLiveResources({ reloadCustomerLicenses: false }).catch(() => false)
    ]);
    if (directRes && directRes.data) {
      state.licHist[l.installation_id] = { status: 'ready', list: directRes.data.licenses || [] };
    }
    await loadCustomerLicenses();
    if (state.customerFilter !== l.customer_id) return;
    const hist = state.licHist[l.installation_id];
    const inst = state.installations.find((x) => x.id === l.installation_id);
    if (hist && hist.list.length) {
      const idx = hist.list.findIndex((x) => x.id === l.id);
      if (idx >= 0) openLicenseDetail(hist.list[idx], hist.list, idx, inst);
    }
  }

  // ---- Wizard "Terbitkan Lisensi" ---------------------------------------------------------
  const KINDS = [
    { id: 'new', label: 'Baru', desc: 'Lisensi pertama, atau setelah lisensi lama dibatalkan atau habis.' },
    { id: 'renew', label: 'Perpanjang', desc: 'Memperlama masa berlaku lisensi yang ada; jatah dan edisi bisa disesuaikan.' },
    { id: 'seats', label: 'Tambah jatah perangkat', desc: 'Menambah jumlah HP di atas lisensi yang ada (MDM 0.3.0 ke atas).' },
    { id: 'edition', label: 'Tambah edisi', desc: 'Menaikkan edisi tanpa menambah jatah (MDM 0.3.0 ke atas).' },
    { id: 'replace', label: 'Ganti', desc: 'Mengganti lisensi yang sekarang dengan jatah, edisi, dan masa berlaku baru (MDM di bawah 0.3.0).' },
    { id: 'trial', label: 'Uji coba 1 bulan', trial: true, desc: 'Hanya untuk server yang belum pernah berlisensi, sekali per server.' }
  ];
  const PERIODS = [['1', '1 bulan'], ['3', '3 bulan'], ['6', '6 bulan'], ['12', '12 bulan'], ['24', '24 bulan'], ['36', '36 bulan'], ['perpetual', 'Tanpa batas waktu (pemeliharaan 12 bulan)']];

  function wizInst() { return state.installations.find((i) => i.id === (state.wiz && state.wiz.instId)) || null; }

  function wizActivePackages(inst) {
    const view = inst && state.wizPackages[inst.id];
    if (!view || !Array.isArray(view.packages)) return [];
    const open = view.packages.filter((p) => !p.ended_at);
    // Lisensi dari kode aktivasi belum punya baris paket, tetapi server memperlakukannya sebagai
    // paket dasar (planner evaluateBeforeState), jadi Perpanjang tetap boleh.
    const l = inst.latest_license;
    if (open.length || !l || l.revoked_at || inst.latest_set_format >= 3) return open;
    return [{ package_id: '', kind: l.kind === 'trial' ? 'trial' : 'base', seats: l.seats, edition: l.edition, term: l.term, expires_at: l.expires_at, maintenance_until: l.maintenance_until }];
  }

  function loadWizardPackages(instId) {
    if (!instId) return Promise.resolve(null);
    return api('GET', '/v1/installations/' + encodeURIComponent(instId) + '/packages')
      .then((res) => {
        if (res.data) state.wizPackages[instId] = res.data;
        if (state.wiz && state.wiz.instId === instId) {
          seedWizard(wizInst());
          renderWizard();
        }
        return res.data || null;
      })
      .catch(() => null);
  }

  // Returns [available, reason]. Unavailable options stay visible, dimmed, with the reason.
  function kindAvailability(kind, inst) {
    const l = inst && inst.latest_license;
    const pkgs = wizActivePackages(inst);
    const activeBase = pkgs.find((p) => p.kind === 'base');
    const activeEd = pkgs.find((p) => p.kind === 'edition');
    const activeTrial = pkgs.find((p) => p.kind === 'trial');
    const hasLoadedPkgs = Boolean(inst && state.wizPackages[inst.id]);
    const hasAnyActive = hasLoadedPkgs ? pkgs.length > 0 : (isLive(inst) || Boolean(l && !l.revoked_at));
    const supportsV3 = Boolean(inst && inst.supports_v3);
    const name = inst ? instLabel(inst.name, inst.id) : 'Server';

    switch (kind) {
      case 'new':
        if (hasLoadedPkgs && activeBase) return [false, name + ' sudah punya lisensi. Pakai Perpanjang' + (supportsV3 ? ', atau tambah jatah atau edisi.' : ' atau Ganti.')];
        if (!hasLoadedPkgs && isLive(inst)) return [false, name + ' sudah berlisensi aktif. Pakai Perpanjang, atau tambah jatah atau edisi.'];
        return [true, ''];
      case 'replace':
        if (supportsV3) return [false, 'MDM server ini 0.3.0 ke atas, jadi lisensi tidak diganti: perpanjang, tambah, atau batalkan yang lama lalu pilih Baru.'];
        return hasAnyActive ? [true, ''] : [false, name + ' belum punya lisensi untuk diganti.'];
      case 'renew':
        if (hasLoadedPkgs) return pkgs.length ? [true, ''] : [false, name + ' belum punya lisensi aktif untuk diperpanjang.'];
        return !l ? [false, name + ' belum punya lisensi.'] : l.revoked_at ? [false, 'Lisensi ' + name + ' sudah dibatalkan. Pakai Baru.'] : [true, ''];
      case 'seats':
        if (!supportsV3 && hasAnyActive) return [false, 'MDM server ini di bawah 0.3.0 dan hanya memakai satu lisensi. Pakai Ganti, atau perbarui MDM dulu.'];
        if (hasLoadedPkgs) return activeBase ? [true, ''] : [false, name + ' belum punya lisensi utama yang aktif.'];
        return isLive(inst) ? [true, ''] : [false, name + ' tidak punya lisensi aktif.'];
      case 'edition':
        if (!supportsV3 && hasAnyActive) return [false, 'MDM server ini di bawah 0.3.0 dan hanya memakai satu lisensi. Pakai Ganti, atau perbarui MDM dulu.'];
        if (hasLoadedPkgs) {
          if (!activeBase) return [false, name + ' belum punya lisensi utama yang aktif.'];
          if (activeEd) return [false, 'Tambahan edisi sudah aktif; perpanjang atau batalkan yang ada.'];
          if (activeBase.edition === 'enterprise') return [false, 'Sudah di edisi tertinggi (Enterprise).'];
          return [true, ''];
        }
        return !isLive(inst) ? [false, name + ' tidak punya lisensi aktif.'] : l && l.edition === 'enterprise' ? [false, 'Sudah di edisi tertinggi (Enterprise).'] : [true, ''];
      default: {
        const used = Boolean((inst && inst.trial_used_at) || l || (inst && inst.last_sequence > 0) || hasAnyActive || activeTrial);
        return used ? [false, name + ' sudah pernah berlisensi; uji coba hanya untuk server tanpa lisensi dan hanya sekali.'] : [true, ''];
      }
    }
  }

  function openWizard(init) {
    const inst = init && init.instId ? state.installations.find((i) => i.id === init.instId) : null;
    const customerId = (init && init.customerId) || (inst && inst.customer_id) || state.customerFilter || '';
    state.wiz = {
      customerId, instId: inst ? inst.id : '',
      kind: (init && init.kind) || '', packageId: (init && init.packageId) || '',
      pendingInstId: !inst && init && init.instId ? init.instId : '',
      pendingKind: !inst && init && init.kind ? init.kind : '',
      seats: 10, edition: 'professional', period: '12', addMonths: '12', delta: 10,
      plan: null, planError: '', planLoading: false,
      ackDowngrade: false, confirmConversion: false,
      _ackEl: null, _convEl: null,
      result: null, busy: false
    };
    if (inst && init.kind) seedWizard(inst);
    navigate('issue');
    if (inst) loadWizardPackages(inst.id);
  }

  function wizSelectedRenewPackage(inst) {
    const w = state.wiz;
    const pkgs = wizActivePackages(inst);
    if (!pkgs.length) return null;
    let found = w.packageId ? pkgs.find((p) => p.package_id === w.packageId) : null;
    if (!found) found = pkgs.find((p) => p.kind === 'base') || pkgs.find((p) => p.kind === 'trial') || pkgs[0];
    if (found) w.packageId = found.package_id;
    return found || null;
  }

  function seedWizard(inst) {
    const l = inst && inst.latest_license;
    const w = state.wiz;
    const pkgs = wizActivePackages(inst);
    const activeBase = pkgs.find((p) => p.kind === 'base');
    if (w.kind === 'renew') {
      const target = wizSelectedRenewPackage(inst) || l;
      w.seats = target ? target.seats : 10;
      w.edition = target ? (target.kind === 'trial' ? 'professional' : target.edition) : 'professional';
      w.period = target && target.term === 'perpetual' ? 'perpetual' : '12';
      w.plan = null;
      return;
    }
    if (w.kind === 'edition') {
      const baseEd = (activeBase && activeBase.edition) || (l && l.edition) || 'essential';
      w.edition = EDITIONS[Math.min(EDITIONS.indexOf(baseEd) + 1, 2)];
      w.seats = 1;
      w.plan = null;
      return;
    }
    if (w.kind === 'seats') {
      w.delta = w.delta || 10;
      w.edition = (activeBase && activeBase.edition) || (l && l.edition) || 'essential';
      w.plan = null;
      return;
    }
    w.seats = l ? l.seats : 10;
    w.edition = l ? l.edition : 'professional';
    w.plan = null;
  }

  function buildPlanBody() {
    const w = state.wiz;
    const inst = wizInst();
    const action = w.kind || 'new';
    const body = { action };
    if (inst && inst.last_sequence != null) body.expected_sequence = Number(inst.last_sequence);
    if (action === 'trial') {
      body.kind = 'trial';
      body.seats = Number(w.seats);
      body.edition = 'essential';
      body.term = 'monthly';
      body.months = 1;
      return body;
    }
    if (action === 'new' || action === 'replace') {
      // Ganti = tanpa action: server mengganti satu-satunya lisensi MDM lama.
      if (action === 'replace') delete body.action;
      body.seats = Number(w.seats);
      body.edition = w.edition;
      if (w.period === 'perpetual') {
        body.term = 'perpetual';
        body.maintenance_months = 12;
      } else {
        const m = Number(w.period);
        body.term = m >= 12 ? 'annual' : 'monthly';
        body.months = m;
      }
      return body;
    }
    if (action === 'seats') {
      body.seats = Number(w.delta);
      if (w.period === 'perpetual') {
        body.term = 'perpetual';
        body.maintenance_months = 12;
      } else {
        const m = Number(w.period);
        body.term = m >= 12 ? 'annual' : 'monthly';
        body.months = m;
      }
      return body;
    }
    if (action === 'edition') {
      body.edition = w.edition;
      if (w.period === 'perpetual') {
        body.term = 'perpetual';
        body.maintenance_months = 12;
      } else {
        const m = Number(w.period);
        body.term = m >= 12 ? 'annual' : 'monthly';
        body.months = m;
      }
      return body;
    }
    const target = wizSelectedRenewPackage(inst);
    if (target && target.package_id) body.package_id = target.package_id;
    const isPerp = target && target.term === 'perpetual';
    const isTrial = target && target.kind === 'trial';
    if (isTrial) {
      body.seats = Number(w.seats);
      body.edition = w.edition;
      if (w.period === 'perpetual') {
        body.term = 'perpetual';
        body.maintenance_months = Number(w.addMonths || 12);
      } else {
        body.add_months = Number(w.addMonths || 12);
      }
      return body;
    }
    if (isPerp) {
      body.maintenance_months = Number(w.addMonths || 12);
    } else {
      body.add_months = Number(w.addMonths || 12);
    }
    if (!target || target.kind !== 'edition') body.seats = Number(w.seats);
    if (!target || target.kind !== 'seats') body.edition = w.edition;
    return body;
  }

  function wizPlan() {
    const w = state.wiz;
    const inst = wizInst();
    const l = inst && inst.latest_license;
    const target = wizSelectedRenewPackage(inst) || l;
    const now = new Date();
    const baseEnd = target ? new Date(target.expires_at || target.maintenance_until || now) : now;
    const keepFrom = baseEnd > now ? baseEnd : now;
    let seats = Number(w.seats); let edition = w.edition; let term = 'annual'; let months = 12; let maint = 0;
    let end = addMonths(now, 12);
    if (w.kind === 'trial') { edition = 'essential'; term = 'monthly'; months = 1; end = addMonths(now, 1); }
    else if (w.kind === 'new' || w.kind === 'replace') {
      if (w.period === 'perpetual') { term = 'perpetual'; months = 0; maint = 12; end = addMonths(now, 12); }
      else { months = Number(w.period); term = months < 12 ? 'monthly' : 'annual'; end = addMonths(now, months); }
    } else if (w.kind === 'seats') {
      seats = Number(w.delta);
      const pkgs = wizActivePackages(inst);
      const activeBase = pkgs.find((p) => p.kind === 'base');
      edition = (activeBase && activeBase.edition) || (l && l.edition) || edition;
      if (w.period === 'perpetual') { term = 'perpetual'; maint = 12; months = 0; end = addMonths(now, 12); }
      else { months = Number(w.period); term = months >= 12 ? 'annual' : 'monthly'; end = addMonths(now, months); }
    } else if (w.kind === 'edition') {
      seats = 1;
      if (w.period === 'perpetual') { term = 'perpetual'; maint = 12; months = 0; end = addMonths(now, 12); }
      else { months = Number(w.period); term = months >= 12 ? 'annual' : 'monthly'; end = addMonths(now, months); }
    } else {
      term = target ? target.term : 'annual';
      const addM = Number(w.addMonths || 12);
      if (target && target.kind === 'trial' && w.period === 'perpetual') {
        term = 'perpetual'; maint = addM; months = 0; end = addMonths(now, addM);
      } else {
        const exp = addMonths(keepFrom, addM);
        const m = monthsCover(now, exp);
        if (term === 'perpetual') { months = 0; maint = m; } else { months = m; term = m >= 12 ? 'annual' : 'monthly'; }
        end = exp;
      }
    }
    return { seats, edition, term, months, maint, end, kind: w.kind };
  }

  // ---- Beri lisensi: satu formulir ---------------------------------------------------------
  function deliveryNote(inst) {
    if (inst.connection_state === 'connected') return 'Server tersambung, jadi lisensi terkirim otomatis saat ia terhubung berikutnya.';
    if (inst.connection_state === 'disconnected') return 'Server sedang tidak tersambung. Lisensi diambil otomatis saat tersambung lagi.';
    return 'Server ini belum pernah tersambung. Lisensi menunggu sampai ia tersambung.';
  }

  function openMethod(next, customerId) {
    navigate('activate');
    chooseMethod(next);
    const sel = $(next + '-customer');
    if (customerId && [...(sel.options || [])].some((o) => o.value === customerId)) sel.value = customerId;
  }

  // Halaman kosong: gunanya, lalu tombol langkah pertama bila peran ini boleh melakukannya.
  function setEmpty(box, text, label, run) {
    clearEl(box);
    box.textContent = text;
    if (text && label) box.appendChild(actionButton(label, 'primary small empty-action', run));
    box.classList.toggle('hidden', !text);
  }

  function actionButton(text, cls, fn) {
    const b = el('button', 'btn ' + cls, text);
    b.type = 'button';
    b.onclick = fn;
    return b;
  }

  // Jalan bagi server yang belum tersambung, dan "Cara lain" bagi yang sudah.
  function wizOtherWays(body, connected) {
    const cid = state.wiz.customerId;
    const offline = actionButton('Tanpa internet (pakai file)', 'small', () => openMethod('offline', cid));
    const code = actionButton('Buat kode aktivasi', 'small', () => openMethod('code', cid));
    const row = el('div', 'row-actions');
    if (!connected) {
      row.appendChild(actionButton('Hubungkan dulu', 'primary small', () => openKoneksi(cid)));
      row.appendChild(offline);
      body.appendChild(row);
    }
    const more = el('details', 'adv');
    const inner = el('div', 'row-actions');
    if (connected) inner.appendChild(offline);
    inner.appendChild(code);
    more.append(el('summary', '', 'Cara lain'), inner);
    body.appendChild(more);
  }

  function wizBody() {
    const w = state.wiz;
    const body = $('lw-body');
    clearEl(body);
    const fld = (label, node, help) => h('div', 'field', [h('label', '', label), node, help ? el('span', 'muted', help) : null]);
    const sel = (opts, val, onch) => { const s = el('select'); for (const [v, t] of opts) { const o = el('option', '', t); o.value = v; s.appendChild(o); } s.value = val; s.onchange = () => onch(s.value); return s; };
    const num = (val, min, max, onch) => { const i = el('input', 'tnum'); i.type = 'number'; i.min = min; i.max = max; i.value = val; i.oninput = () => onch(i.value); return i; };

    const actives = state.customers.filter((c) => c.active);
    if (!w.customerId && actives[0]) w.customerId = actives[0].id;
    const insts = state.installations.filter((i) => i.customer_id === w.customerId);
    if (!w.instId && insts.length === 1) { w.instId = insts[0].id; w.kind = ''; }
    const csel = sel(actives.map((c) => [c.id, c.name]), w.customerId, (v) => { w.customerId = v; w.instId = ''; w.kind = ''; w.packageId = ''; wizBody(); });
    body.appendChild(fld('Pelanggan', csel));
    const list = el('div', 'opt-list');
    for (const i of insts) {
      const l = i.latest_license;
      const agg = i.aggregate && i.latest_set_format >= 3 ? i.aggregate : null;
      const row = el('label', 'opt inst-opt' + (w.instId === i.id ? ' on' : ''));
      const r = el('input'); r.type = 'radio'; r.name = 'lw-inst'; r.value = i.id; r.checked = w.instId === i.id;
      r.onchange = () => { w.instId = i.id; w.kind = ''; w.packageId = ''; wizBody(); };
      const desc = agg
        ? `${cap(agg.edition)} · ${agg.seats_total} jatah${agg.state === 'valid' ? '' : ' · tidak berlaku'}`
        : l ? `${cap(l.edition)} · ${l.seats} jatah · ${l.revoked_at ? 'dicabut' : l.expires_at ? 'berakhir ' + fmtDay(l.expires_at) : 'tanpa batas waktu'}` : 'Belum ada lisensi';
      const t = h('div', 'opt-t', [
        h('div', '', [el('strong', '', instLabel(i.name, i.id)), el('span', 'mono muted', ' ' + shortId(i.id))]),
        el('div', 'muted', desc)
      ]);
      row.appendChild(r); row.appendChild(t); row.appendChild(deliveryPill(i));
      list.appendChild(row);
    }
    body.appendChild(list);

    const inst = wizInst();
    $('lw-next').classList.toggle('hidden', !inst);
    $('lw-stepup').classList.toggle('hidden', !inst);
    if (!inst) {
      if (!actives.length) body.appendChild(el('p', 'empty-state', 'Belum ada pelanggan aktif. Tambahkan pelanggan dari menu Pelanggan.'));
      else {
        if (!insts.length) body.appendChild(el('p', 'notice', 'Pelanggan ini belum punya server MDM yang tersambung.'));
        else body.appendChild(el('p', 'muted', 'Pilih server MDM.'));
        wizOtherWays(body, false);
      }
      wizChanged();
      return;
    }
    if (!state.wizPackages[inst.id]) loadWizardPackages(inst.id);
    // Belum pernah terhubung: pilih jalurnya dulu, baru isian.
    const never = inst.connection_state === 'never_connected';
    if (never) {
      wizOtherWays(body, false);
      body.appendChild(el('p', 'muted', 'Atau isi lisensinya sekarang; terkirim saat server tersambung.'));
    }

    if (!w.kind || !kindAvailability(w.kind, inst)[0]) {
      const want = [w.kind, inst.latest_license ? 'renew' : 'new', 'new', 'replace', 'renew', 'trial'];
      w.kind = want.find((k) => k && kindAvailability(k, inst)[0]) || '';
      if (w.kind) seedWizard(inst);
    }
    const kinds = el('div', 'opt-grid');
    const missing = [];
    for (const k of KINDS) {
      const [ok, why] = kindAvailability(k.id, inst);
      if (!ok) { missing.push([k.label, why]); continue; }
      const row = el('label', 'opt' + (w.kind === k.id ? ' on' : ''));
      const r = el('input'); r.type = 'radio'; r.name = 'lw-kind'; r.value = k.id; r.checked = w.kind === k.id;
      r.onchange = () => { w.kind = k.id; seedWizard(inst); wizBody(); };
      const t = el('div', 'opt-t');
      t.appendChild(el('strong', '', k.label));
      t.appendChild(el('div', 'muted', k.desc));
      row.appendChild(r); row.appendChild(t);
      kinds.appendChild(row);
    }
    body.appendChild(kinds);
    if (missing.length) {
      const d = el('details', 'adv why-not');
      const ul = el('ul', 'why-list');
      for (const [label, why] of missing) ul.appendChild(h('li', '', [el('strong', '', label + ': '), el('span', '', why)]));
      d.append(el('summary', '', 'Kenapa pilihan lain tidak ada?'), ul);
      body.appendChild(d);
    }
    if (w.kind) wizFields(body, fld, sel, num);
    if (!never) wizOtherWays(body, true);
    wizChanged();
  }

  function wizFields(body, fld, sel, num) {
    const w = state.wiz;
    const inst = wizInst();
    const l = inst && inst.latest_license;
    const pkgs = wizActivePackages(inst);
    const activeBase = pkgs.find((p) => p.kind === 'base');
    const g = el('div', 'form-grid-3');
    const kind = w.kind;
    if (kind === 'seats') {
      g.appendChild(fld('Jatah perangkat tambahan', num(w.delta, 1, 1000000, (v) => { w.delta = v; wizChanged(); }), 'Ditambahkan ke lisensi utama (' + (activeBase ? activeBase.seats : (l ? l.seats : 0)) + ' jatah) · terpakai ' + (inst ? inst.seats_used || 0 : 0)));
      g.appendChild(fld('Masa berlaku tambahan', sel(PERIODS, w.period, (v) => { w.period = v; wizChanged(); })));
    } else if (kind === 'edition') {
      const baseEd = (activeBase && activeBase.edition) || (l && l.edition) || 'essential';
      const higher = EDITIONS.slice(EDITIONS.indexOf(baseEd) + 1);
      if (!higher.includes(w.edition) && higher[0]) w.edition = higher[0];
      g.appendChild(fld('Edisi baru', sel(higher.map((e) => [e, cap(e)]), w.edition, (v) => { w.edition = v; wizChanged(); }), 'Tidak menambah jatah. Edisi sekarang: ' + cap(baseEd)));
      g.appendChild(fld('Masa berlaku tambahan', sel(PERIODS, w.period, (v) => { w.period = v; wizChanged(); })));
    } else if (kind === 'renew') {
      const target = wizSelectedRenewPackage(inst);
      if (pkgs.length > 0) {
        const pkgOpts = pkgs.map((p) => [p.package_id, `${PKG_LABELS[p.kind] || p.kind} · ${cap(p.edition)} · ${p.seats} jatah`]);
        const psel = sel(pkgOpts, target ? target.package_id : '', (v) => {
          w.packageId = v;
          seedWizard(inst);
          wizBody();
        });
        psel.id = 'lw-package-id';
        g.appendChild(fld('Lisensi yang diperpanjang', psel));
      }
      const curSeats = target ? target.seats : (l ? l.seats : 0);
      const curEd = target ? target.edition : (l ? l.edition : 'essential');
      if (!target || target.kind !== 'edition') {
        g.appendChild(fld('Jatah perangkat', num(w.seats, 1, 1000000, (v) => { w.seats = v; wizChanged(); }), 'Sekarang ' + curSeats + ' · terpakai ' + (inst ? inst.seats_used || 0 : 0)));
      }
      if (!target || target.kind !== 'seats') {
        g.appendChild(fld('Edisi', sel(EDITIONS.map((e) => [e, cap(e)]), w.edition || curEd, (v) => { w.edition = v; wizChanged(); })));
      }
      if (target && target.kind === 'trial') {
        g.appendChild(fld('Tipe jangka', sel([['annual', 'Berlangganan'], ['perpetual', 'Tanpa batas waktu']], w.period === 'perpetual' ? 'perpetual' : 'annual', (v) => { w.period = v; wizChanged(); })));
      }
      g.appendChild(fld('Tambah masa berlaku', sel(PERIODS.slice(0, 6).map(([v, t]) => [v, '+ ' + t]), w.addMonths, (v) => { w.addMonths = v; wizChanged(); }), target && target.term === 'perpetual' ? 'Menambah masa pemeliharaan' : 'Disambung dari akhir lisensi (jika masih aktif)'));
    } else {
      g.appendChild(fld('Jatah perangkat', num(w.seats, 1, 1000000, (v) => { w.seats = v; wizChanged(); }), l ? 'Jatah sekarang ' + l.seats + ' · terpakai ' + (inst.seats_used || 0) : ''));
      if (kind === 'trial') {
        const trialEdition = sel([['essential', cap('essential')]], 'essential', () => {});
        trialEdition.disabled = true;
        g.appendChild(fld('Edisi', trialEdition, 'Uji coba selalu memakai edisi Essential.'));
        g.appendChild(fld('Masa berlaku', sel([['1', '1 bulan']], '1', () => {})));
      } else {
        g.appendChild(fld('Edisi', sel(EDITIONS.map((e) => [e, cap(e)]), w.edition, (v) => { w.edition = v; wizChanged(); })));
        g.appendChild(fld('Masa berlaku', sel(PERIODS, w.period, (v) => { w.period = v; wizChanged(); })));
      }
    }
      body.appendChild(g);
  }

  // Ringkasan akibat dihitung server. Isian berubah -> ringkasan lama dan persetujuannya gugur.
  function wizKey() { return JSON.stringify([state.wiz.instId, buildPlanBody()]); }

  function wizChanged() {
    const w = state.wiz;
    w.plan = null; w.planError = ''; w.planKey = '';
    w.ackDowngrade = false; w.confirmConversion = false; w._ackEl = null; w._convEl = null;
    clearEl($('lw-summary'));
    clearTimeout(w.timer);
    if (w.instId && w.kind && !wizFieldError()) w.timer = setTimeout(() => { void wizShowSummary(); }, 300);
  }

  async function wizShowSummary() {
    const w = state.wiz;
    if (!w || w.result || !wizInst() || !w.kind || wizFieldError()) return;
    const key = wizKey();
    let plan = null; let error = '';
    try {
      const res = await api('POST', '/v1/installations/' + encodeURIComponent(w.instId) + '/license-plan', buildPlanBody());
      plan = res.data || null;
    } catch (e) {
      plan = (e.data && e.data.plan) || null;
      error = e;
    }
    if (state.wiz !== w || key !== wizKey()) return;
    clearTimeout(w.timer);
    w.plan = plan; w.planError = error; w.planKey = key;
    w.ackDowngrade = false; w.confirmConversion = false; w._ackEl = null; w._convEl = null;
    const box = $('lw-summary');
    clearEl(box);
    wizSummary(box);
  }

  function wizSummary(body) {
    const w = state.wiz;
    const inst = wizInst();
    const plan = w.plan;
    const cust = state.customers.find((c) => c.id === w.customerId);
    const k = KINDS.find((x) => x.id === w.kind) || { label: w.kind };
    body.appendChild(el('h3', '', 'Yang akan terjadi'));

    if (w.planError) {
      const box = el('div', 'alert error'); showFail(box, w.planError); body.appendChild(box);
    }

    if (plan) {
      const t = el('table', 'diff-table');
      const thead = el('thead'); const hr = el('tr');
      for (const x of ['', 'Sekarang', '', 'Sesudah']) hr.appendChild(el('th', '', x));
      thead.appendChild(hr); t.appendChild(thead);
      const tb = el('tbody');
      const fmtState = (s) => STATE_LABELS[s.state || 'unlicensed'] || s.state;
      const fmtEnd = (s) => fmtDay(s.expires_at || s.maintenance_until);
      const rows = [
        ['Pelanggan', cust ? cust.name : '—', cust ? cust.name : '—'],
        ['Server', instLabel(inst.name, inst.id), instLabel(inst.name, inst.id)],
        ['Jenis', '—', k.label],
        ['Edisi efektif', cap(plan.before.edition), cap(plan.after.edition)],
        ['Total jatah aktif', String(plan.before.seats_total), String(plan.after.seats_total)],
        ['Status lisensi', fmtState(plan.before), fmtState(plan.after)],
        ['Berakhir / pemeliharaan', fmtEnd(plan.before), fmtEnd(plan.after)]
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

      if (plan.grace_forfeited && plan.grace_forfeited.applies) {
        body.appendChild(el('div', 'notice warn mt-sm', 'Masa tenggang lisensi lama (sampai ' + fmtDT(plan.grace_forfeited.until) + ') hangus.'));
      }
      for (const warn of (plan.warnings || [])) {
        body.appendChild(el('div', 'notice warn mt-sm', warn.message));
      }
      if (lockedText(plan)) body.appendChild(el('div', 'notice warn mt-sm', lockedText(plan)));
      const endNote = expiryNote(plan.packages_after);
      if (endNote) body.appendChild(el('div', 'notice mt-sm', endNote));

      const reqs = Array.isArray(plan.requires) ? plan.requires : [];
      if (reqs.length) {
        const cbox = el('div', 'lw-confirm-box');
        if (reqs.includes('acknowledge_downgrade')) {
          const row = el('label', 'checkbox-row');
          const cb = el('input'); cb.type = 'checkbox'; cb.id = 'lw-ack-downgrade'; cb.checked = Boolean(w.ackDowngrade);
          cb.onchange = () => { w.ackDowngrade = cb.checked; };
          w._ackEl = cb;
          row.appendChild(cb);
          row.appendChild(el('span', '', 'Saya menyetujui penurunan kapasitas jatah atau edisi pada pratinjau di atas.'));
          cbox.appendChild(row);
        }
        if (reqs.includes('confirm_conversion')) {
          const row = el('label', 'checkbox-row');
          const cb = el('input'); cb.type = 'checkbox'; cb.id = 'lw-confirm-conversion'; cb.checked = Boolean(w.confirmConversion);
          cb.onchange = () => { w.confirmConversion = cb.checked; };
          w._convEl = cb;
          row.appendChild(cb);
          row.appendChild(el('span', '', 'Saya mengerti sisa masa tenggang lisensi lama hangus sekarang.'));
          cbox.appendChild(row);
        }
        body.appendChild(cbox);
      }
    } else {
      const p = wizPlan();
      body.appendChild(el('div', 'notice mt-sm', `${k.label}: ${cap(p.edition)} · ${p.seats} jatah · ${p.term === 'perpetual' ? 'permanen' : fmtDay(p.end.toISOString())}`));
    }
    body.appendChild(el('div', 'notice mt-sm', deliveryNote(inst)));
  }

  function wizFieldError() {
    const w = state.wiz;
    const inst = wizInst();
    if (!w.customerId) return 'Pilih pelanggan.';
    if (!inst) return 'Pilih satu server.';
    if (!w.kind) return 'Pilih jenis lisensi.';
    const [ok, why] = kindAvailability(w.kind, inst);
    if (!ok) return why;
    const p = wizPlan();
    if (!Number.isInteger(Number(p.seats)) || p.seats < 1 || p.seats > 1000000) return 'Jatah perangkat harus bilangan bulat 1 sampai 1.000.000.';
    if (w.kind === 'seats' && !(Number.isInteger(Number(w.delta)) && Number(w.delta) >= 1)) return 'Tambahan jatah minimal 1.';
    if (w.kind === 'edition') {
      const activeBase = wizActivePackages(inst).find((x) => x.kind === 'base');
      const baseEd = (activeBase && activeBase.edition) || (inst.latest_license && inst.latest_license.edition) || 'essential';
      if (EDITIONS.indexOf(w.edition) <= EDITIONS.indexOf(baseEd)) return 'Pilih edisi yang lebih tinggi dari edisi sekarang.';
    }
    return '';
  }

  function wizConfirmError() {
    const w = state.wiz;
    const reqs = (w.plan && Array.isArray(w.plan.requires)) ? w.plan.requires : [];
    if (reqs.includes('acknowledge_downgrade') && !(w.ackDowngrade || (w._ackEl && w._ackEl.checked))) return 'Centang persetujuan penurunan jatah atau edisi dulu.';
    if (reqs.includes('confirm_conversion') && !(w.confirmConversion || (w._convEl && w._convEl.checked))) return 'Centang persetujuan masa tenggang dulu.';
    if (!$('lw-password').value) return 'Isi kata sandi Anda.';
    if (!/^\d{6}$/.test($('lw-totp').value.replace(/\D/g, ''))) return 'Isi kode 6 angka dari aplikasi pengaman.';
    return '';
  }

  function renderWizard() {
    const w = state.wiz;
    if (!w) return;
    const done = Boolean(w.result);
    $('lw-flow').classList.toggle('hidden', done);
    $('lw-done').classList.toggle('hidden', !done);
    if (done) { renderWizardDone(); return; }
    wizError('');
    $('lw-next').disabled = w.busy;
    wizBody();
  }

  function wizError(msg) { const e = $('lw-error'); showFail(e, msg); e.classList.toggle('hidden', !msg); }

  function wizBack() {
    const w = state.wiz;
    navigate(w.customerId ? 'customer/' + w.customerId : 'overview');
  }

  async function wizNext() {
    const w = state.wiz;
    if (!w || w.busy) return;
    const fieldError = wizFieldError();
    if (fieldError) { wizError(fieldError); return; }
    wizError('');
    w.busy = true; $('lw-next').disabled = true;
    try {
      if (w.planKey !== wizKey()) {
        // Ringkasan selalu tampil dulu; baru tekanan berikutnya yang mengirim.
        await wizShowSummary();
        wizError(w.planError || 'Periksa ringkasan di atas, lalu tekan Beri lisensi sekali lagi.');
        return;
      }
      if (w.planError) { wizError(w.planError); return; }
      const confirmError = wizConfirmError();
      if (confirmError) { wizError(confirmError); return; }
      const body = buildPlanBody();
      if (w.plan && w.plan.plan_hash) body.expected_plan_hash = w.plan.plan_hash;
      if (w.plan && w.plan.sequence_before != null) body.expected_sequence = Number(w.plan.sequence_before);
      body.acknowledge_downgrade = Boolean(w.ackDowngrade || (w._ackEl && w._ackEl.checked));
      body.confirm_conversion = Boolean(w.confirmConversion || (w._convEl && w._convEl.checked));
      body.password = $('lw-password').value;
      body.totp_code = $('lw-totp').value.replace(/\D/g, '');
      const res = await api('POST', '/v1/installations/' + encodeURIComponent(w.instId) + '/licenses', body);
      w.result = res.data;
      state.licHist = {};
      delete state.wizPackages[w.instId];
      if (state.voidBanner && state.voidBanner.instId === w.instId) state.voidBanner = null;
      $('lw-password').value = '';
      $('lw-totp').value = '';
      await loadAll().catch(() => {});
      renderWizard();
    } catch (e) {
      if (e.code === 'sequence_conflict' || e.code === 'plan_changed') {
        await loadAll().catch(() => {});
        await wizShowSummary();
        $('lw-totp').value = '';
      }
      wizError(e);
    } finally {
      w.busy = false; $('lw-next').disabled = false;
    }
  }

  function renderWizardDone() {
    const w = state.wiz;
    const res = w.result;
    const lic = res && (res.issued_license || (res.id ? res : null));
    const planAfter = res && res.plan && res.plan.after;
    const box = $('lw-done');
    clearEl(box);
    const inst = wizInst();
    box.appendChild(el('div', 'done-ico', '✓'));
    if (lic) {
      box.appendChild(el('h2', 'center', 'Lisensi ' + licCode(lic.id) + ' sudah dibuat'));
      box.appendChild(el('p', 'muted center', `${instLabel(inst && inst.name, w.instId)} · ${cap(lic.edition)} · ${lic.seats} jatah · ${lic.expires_at ? 'berakhir ' + fmtDay(lic.expires_at) : 'permanen'}${lic.kind === 'trial' ? ' · TRIAL' : ''}`));
    } else {
      const seqLabel = res && res.sequence != null ? 'Sequence #' + res.sequence : 'Set v3';
      box.appendChild(el('h2', 'center', 'Set lisensi ' + seqLabel + ' sudah dibuat'));
      const eff = planAfter ? `${cap(planAfter.edition)} · ${planAfter.seats_total} total jatah · ${planAfter.expires_at ? 'berakhir ' + fmtDay(planAfter.expires_at) : planAfter.maintenance_until ? 'pemeliharaan ' + fmtDay(planAfter.maintenance_until) : planAfter.state}` : 'Set v3 diperbarui';
      box.appendChild(el('p', 'muted center', `${instLabel(inst && inst.name, w.instId)} · ${eff}`));
      const endNote = expiryNote(res && res.plan && res.plan.packages_after);
      if (endNote) box.appendChild(el('p', 'notice', endNote));
    }
    const row = el('div', 'center');
    row.appendChild(pill('Belum diambil MDM', 'warn'));
    row.appendChild(el('span', 'muted', ' MDM akan mengambilnya saat terhubung berikutnya'));
    box.appendChild(row);
    const idRow = el('div', 'row-actions center mt-sm');
    if (lic) {
      const codeBtn = el('button', 'btn small mono', licCode(lic.id) + ' — lihat detail');
      codeBtn.type = 'button';
      codeBtn.onclick = () => openIssuedDetail(lic);
      const cp = el('button', 'btn small', 'Salin ID lisensi'); cp.type = 'button'; cp.onclick = () => copyText(lic.id, 'ID lisensi disalin.');
      const dl = el('button', 'btn small', 'Unduh berkas'); dl.type = 'button';
      dl.onclick = () => triggerDownload('cendoryx-license-' + licCode(lic.id).toLowerCase() + '.json', typeof lic.signed_file === 'string' ? JSON.parse(lic.signed_file) : lic.signed_file);
      for (const b of [codeBtn, cp, dl]) idRow.appendChild(b);
    } else if (res && res.set) {
      const setBtn = el('button', 'btn small', 'Lihat detail server');
      setBtn.type = 'button';
      setBtn.onclick = () => {
        navigate('customer/' + ((inst && inst.customer_id) || w.customerId));
        showCustomerSection('installs');
        selectInstallation(w.instId);
        switchInstallTab('license');
      };
      const dlSet = el('button', 'btn small', 'Unduh berkas set v3');
      dlSet.type = 'button';
      dlSet.onclick = () => triggerDownload('cendoryx-license-set-seq-' + String(res.sequence) + '.json', typeof res.set.signed_file === 'string' ? JSON.parse(res.set.signed_file) : res.set.signed_file);
      idRow.appendChild(setBtn);
      idRow.appendChild(dlSet);
    }
    box.appendChild(idRow);
    const act = el('div', 'row-actions center mt-md');
    const a1 = el('button', 'btn primary', lic ? 'Lihat riwayat lisensi' : 'Buka detail server'); a1.type = 'button';
    a1.onclick = () => {
      if (lic) { openIssuedDetail(lic); return; }
      navigate('customer/' + ((inst && inst.customer_id) || w.customerId));
      showCustomerSection('installs');
      selectInstallation(w.instId);
      switchInstallTab('license');
    };
    const a2 = el('button', 'btn', 'Kembali ke Ringkasan'); a2.type = 'button'; a2.onclick = () => navigate('overview');
    act.appendChild(a1); act.appendChild(a2);
    box.appendChild(act);
  }

  async function openIssuedDetail(lic) {
    const inst = state.installations.find((i) => i.id === lic.installation_id);
    navigate('customer/' + (inst ? inst.customer_id : state.wiz.customerId));
    state.licInst = lic.installation_id;
    showCustomerSection('licenses');
    await loadCustomerLicenses();
    const hist = state.licHist[lic.installation_id];
    const idx = hist ? hist.list.findIndex((x) => x.id === lic.id) : -1;
    if (idx >= 0) openLicenseDetail(hist.list[idx], hist.list, idx, inst);
  }

  // Hash router (no dependencies). Route = "name" or "customer/<id>". `nav` is the sidebar item
  // highlighted; `panels` are the existing sections shown for that page.
  const ROUTES = {
    overview: { nav: 'overview', panels: ['tab-overview'], title: 'Beranda', sub: 'Yang perlu ditindak hari ini.', issue: true },
    customers: { nav: 'customers', panels: ['tab-customers'], title: 'Pelanggan', sub: 'Buka nama pelanggan untuk melihat server, lisensi, dan kodenya.', issue: true },
    customer: { nav: 'customers', panels: ['tab-installations'], title: 'Detail Pelanggan', sub: 'Server MDM, lisensi, dan kode pelanggan ini.', crumbs: [['Pelanggan', 'customers']], issue: true },
    issue: { nav: 'customers', panels: ['tab-wizard'], title: 'Beri lisensi', sub: 'Pilih server, isi lisensi, periksa ringkasan, lalu kirim.' },
    licenses: { nav: 'licenses', panels: ['tab-licenses-global'], title: 'Lisensi', sub: 'Semua lisensi semua pelanggan.', issue: true },
    expiring: { nav: 'licenses', panels: ['tab-licenses-global'], title: 'Lisensi', sub: 'Lisensi yang habis dalam 30 hari.', issue: true },
    codes: { nav: 'licenses', panels: ['tab-codes-all'], title: 'Lisensi', sub: 'Kode registrasi dan kode aktivasi semua pelanggan.' },
    activate: { nav: 'customers', panels: ['tab-licenses'], title: 'Kode aktivasi & pakai file', sub: 'Untuk server yang belum terdaftar atau tidak bisa terhubung langsung.', crumbs: [['Pelanggan', 'customers']] },
    security: { nav: 'settings', panels: ['tab-operators', 'tab-keys', 'tab-settings'], title: 'Pengaturan', sub: 'Operator, verifikasi 2 langkah, paket pemulihan, dan kunci.' },
    releases: { nav: 'settings', panels: ['tab-releases'], title: 'Pengaturan', sub: 'Paket rilis MDM yang ditandatangani.' },
    settings: { nav: 'settings', panels: ['tab-settings'], title: 'Pengaturan', sub: 'Alamat server dan pemberitahuan.', ownerOnly: true },
    backup: { nav: 'settings', panels: ['tab-settings'], title: 'Pengaturan', sub: 'Jadwal dan riwayat backup.', ownerOnly: true },
    updates: { nav: 'settings', panels: ['tab-settings'], title: 'Pengaturan', sub: 'Pembaruan server lisensi.', ownerOnly: true },
    audit: { nav: 'settings', panels: ['tab-audit'], title: 'Pengaturan', sub: 'Riwayat tindakan operator dan sistem.' }
  };
  let currentRoute = '';

  // Sorotan sub-tab mengikuti rute; di halaman lisensi mengikuti saringan masa berlaku.
  function markSubtabs() {
    const nav = ROUTES[currentRoute]?.nav;
    const licCur = currentRoute === 'codes' ? 'codes' : state.globalLicenses.expiring === '30d' ? 'expiring' : 'licenses';
    for (const [id, show, cur] of [['lic-subtabs', nav === 'licenses', licCur], ['settings-subtabs', nav === 'settings', currentRoute]]) {
      $(id).classList.toggle('hidden', !show);
      for (const b of $(id).querySelectorAll('[data-go]')) {
        const on = b.dataset.go === cur;
        b.classList.toggle('active', on);
        if (on) b.setAttribute('aria-current', 'page');
        else b.removeAttribute('aria-current');
      }
    }
  }
  let hashSuppress = false;

  function syncCustomerDetail() {
    const c = state.customers.find((x) => x.id === state.customerFilter);
    if (c) for (const selId of ['code-customer', 'reg-code-customer']) if ([...$(selId).options].some((o) => o.value === c.id)) $(selId).value = c.id;
  }

  function mustEnroll(op) { return op.role !== 'viewer' && !op.totp_enabled && !op.totp_deferred; }

  function navigate(path, focus = true) {
    if (state.operator && mustEnroll(state.operator)) return;
    const [name0, arg] = String(path).split('/');
    let name = ROUTES[name0] ? name0 : 'overview';
    const buttons = [...document.querySelectorAll('#nav-tabs [data-tab]')];
    const navBtn = (n) => buttons.find((b) => b.dataset.tab === n && !b.classList.contains('hidden'));
    // Fake/limited DOMs in tests have no nav buttons; real consoles always do.
    if (buttons.length && !navBtn(ROUTES[name].nav)) name = 'overview';
    if ((name === 'issue' || name === 'activate') && !canIssue()) name = 'overview';
    const isOwner = state.operator?.role === 'owner';
    if (ROUTES[name].ownerOnly && !isOwner) name = 'security';
    const route = ROUTES[name];
    if (name === 'expiring' || (name === 'licenses' && currentRoute === 'expiring')) {
      state.globalLicenses.expiring = name === 'expiring' ? '30d' : '';
      state.globalLicenses.offset = 0;
      $('gl-expiring').value = state.globalLicenses.expiring;
    }
    const prevRoute = currentRoute;
    currentRoute = name;
    chooseMethod('');
    const prevCustomer = state.customerFilter;
    state.customerFilter = name === 'customer' && arg ? arg : '';
    if (prevRoute !== name || prevCustomer !== state.customerFilter) $('customer-add-card').classList.add('hidden');
    if (prevCustomer !== state.customerFilter) closeKoneksi();
    if (name === 'customer' && prevCustomer !== state.customerFilter) { state.licDetailId = ''; if (state.voidBanner && state.voidBanner.customerId !== state.customerFilter) state.voidBanner = null; $('license-detail').classList.add('hidden'); selectInstallation(''); }
    if (name === 'issue') { if (!state.wiz) state.wiz = { customerId: '', instId: '', kind: '', seats: 10, edition: 'professional', period: '12', addMonths: '12', delta: 10, result: null, busy: false }; renderWizard(); }
    if (name === 'customer') { renderInstallationsByCustomer(); renderRegistrationCodes(); syncCustomerDetail(); renderCustomerDetail(); showCustomerSection(); }
    if (name === 'licenses' || name === 'expiring') { renderGlobalLicenses(); void loadGlobalLicenses(); }
    if (consoleStatus === 'ready' && state.operator && ['overview', 'customers', 'customer', 'issue'].includes(name)) {
      void refreshLiveResources({ reloadCustomerLicenses: name === 'customer' }).catch(() => { state.overview = null; renderOverview(); });
    }
    for (const other of buttons) {
      const on = other.dataset.tab === route.nav;
      other.classList.toggle('active', on);
      if (on) other.setAttribute('aria-current', 'page');
      else other.removeAttribute('aria-current');
    }
    document.querySelectorAll('.tab-panel').forEach((p) => {
      const show = route.panels.includes(p.id) && (!['tab-operators', 'tab-settings'].includes(p.id) || isOwner);
      p.classList.toggle('hidden', !show);
    });
    document.querySelectorAll('#tab-settings [data-sub]').forEach((s) => s.classList.toggle('sub-off', !s.dataset.sub.split(' ').includes(name)));
    markSubtabs();
    const cust = name === 'customer' ? state.customers.find((c) => c.id === arg) : null;
    $('section-title').textContent = cust ? cust.name : route.title;
    $('section-sub').textContent = cust ? customerSubtitle(cust) || route.sub : route.sub || '';
    // Breadcrumb: group label › parent pages › current page (parents are links).
    const crumb = $('breadcrumb');
    clearEl(crumb);
    let crumbs = route.crumbs || [];
    if (name === 'issue') {
      const wc = state.wiz && state.customers.find((c) => c.id === state.wiz.customerId);
      crumbs = [['Pelanggan', 'customers']].concat(wc ? [[wc.name, 'customer/' + wc.id]] : []);
    }
    for (const [i, [label, target]] of crumbs.entries()) {
      if (i) crumb.appendChild(el('span', 'crumb-sep', '›'));
      const a = el('button', 'crumb-link', label);
      a.type = 'button';
      a.dataset.go = target;
      crumb.appendChild(a);
    }
    if (name === 'issue' || route.crumbs) {
      crumb.appendChild(el('span', 'crumb-sep', '›'));
      crumb.appendChild(el('span', 'crumb-current', cust ? cust.name : route.title));
    }
    $('header-koneksi').classList.toggle('hidden', !(name === 'customer' && canIssue()));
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
    const button = ev.target.closest('button[data-tab], button[data-go], button[data-method], button[data-ctab-go]');
    if (!button || button.disabled) return;
    if (button.dataset.ctabGo) showCustomerSection(button.dataset.ctabGo);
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
  // One form adds a customer and edits the one whose page is open.
  const CUSTOMER_FIELDS = [['cust-name', 'name'], ['cust-contact', 'contact_name'], ['cust-email', 'contact_email'], ['cust-notes', 'notes'], ['cust-support-name', 'support_name'], ['cust-support-phone', 'support_phone']];
  let editingCustomer = '';
  function openCustomerForm(customer) {
    editingCustomer = customer ? customer.id : '';
    $('customer-form').reset();
    if (customer) for (const [field, key] of CUSTOMER_FIELDS) $(field).value = customer[key] || '';
    $('customer-form-title').textContent = customer ? 'Ubah data pelanggan' : 'Tambah Pelanggan';
    $('customer-add-card').classList.remove('hidden');
    $('cust-name').focus();
  }
  $('customer-add-open').addEventListener('click', () => openCustomerForm(null));
  $('customer-edit-open').addEventListener('click', () => {
    const customer = state.customers.find((c) => c.id === state.customerFilter);
    if (customer) openCustomerForm(customer);
  });
  $('customer-add-close').addEventListener('click', () => $('customer-add-card').classList.add('hidden'));
  $('customer-search').addEventListener('input', renderCustomers);
  $('retry-console').addEventListener('click', () => loadAll().catch(() => {}));
  $('copy-code-server-url').addEventListener('click', () => copyText(state.publicUrl, 'Alamat License Server disalin.'));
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
  $('installation-detail-close').addEventListener('click', () => { clearSecrets(); selectInstallation(''); });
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
    clearKoneksi();
    try {
      const minutes = Number($('reg-code-valid-minutes').value);
      const res = await api('POST', '/v1/registration-codes', {
        customer_id: $('reg-code-customer').value,
        label: $('reg-code-label').value,
        valid_minutes: minutes
      });
      const ready = koneksiReady();
      $('reg-code-value').textContent = res.data.code;
      $('koneksi-url').textContent = state.publicUrl || '(belum diisi)';
      $('koneksi-code').textContent = ready ? encodeKoneksi(state.publicUrl, res.data.code, state.authorityFingerprint) : '';
      $('koneksi-box').classList.toggle('hidden', !ready);
      $('koneksi-detail').open = !ready;
      $('koneksi-ttl').textContent = String(minutes);
      $('reg-code-form').classList.add('hidden');
      $('reg-code-result').classList.remove('hidden');
      $('reg-code-label').value = '';
      await loadAll().catch(() => {});
    } catch (e) {
      showFail($('reg-code-error'), e);
      $('reg-code-error').classList.remove('hidden');
    } finally {
      submit.disabled = false;
    }
  });
  $('copy-koneksi').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('koneksi-code').textContent);
      $('copy-koneksi').textContent = 'Tersalin';
    } catch { $('copy-koneksi').textContent = 'Pilih teks kode lalu salin manual'; }
  });
  $('koneksi-open').addEventListener('click', () => openKoneksi(state.customerFilter));
  $('header-koneksi').addEventListener('click', () => openKoneksi(state.customerFilter));
  $('koneksi-close').addEventListener('click', closeKoneksi);
  $('koneksi-settings').addEventListener('click', () => { closeKoneksi(); navigate('settings'); });
  $('koneksi-dialog').addEventListener('close', clearKoneksi);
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
      const body = Object.fromEntries(CUSTOMER_FIELDS.map(([field, key]) => [key, $(field).value]));
      if (editingCustomer) await api('PATCH', '/v1/customers/' + editingCustomer, body);
      else await api('POST', '/v1/customers', body);
      $('customer-form').reset();
      $('customer-add-card').classList.add('hidden');
      showAlert('Pelanggan disimpan.', false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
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
      showActivationServerUrl();
      $('code-result').classList.remove('hidden');
      showAlert('Kode aktivasi dibuat.', false);
      await loadAll().catch(() => {});
    } catch (e) {
      if (requestGeneration === generation) showAlert(e, true);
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
      showAlert(version ? ('Server dikunci di versi ' + version + '.') : 'Kunci versi dilepas.', false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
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
      showAlert('Identitas server sudah diganti.', false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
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
      const values = {
        customer_id: $('offline-customer').value,
        seats: Number($('offline-seats').value),
        edition: $('offline-edition').value,
        term,
        months: term === 'perpetual' ? 0 : m,
        maintenance_months: term === 'perpetual' ? m : 0,
        request: parsedReq
      };
      const key = JSON.stringify(values);
      if (offlinePreview?.key !== key) {
        const seen = await api('POST', '/v1/offline/sign', { ...values, preview: true });
        if (requestGeneration !== generation) return;
        offlinePreview = { key, format: seen.data.format_version, hash: seen.data.plan?.plan_hash || '' };
        showOfflinePreview(seen.data);
        return;
      }
      const password = $('offline-password').value;
      const totp = $('offline-totp').value.replace(/\D/g, '');
      if (!password) throw new Error('Kata sandi operator wajib diisi untuk menerbitkan lisensi.');
      if (!/^\d{6}$/.test(totp)) throw new Error('Kode dari aplikasi pengaman harus 6 angka.');
      const res = await api('POST', '/v1/offline/sign', {
        ...values,
        acknowledge_downgrade: $('offline-ack-downgrade').checked,
        expected_plan_hash: offlinePreview.hash,
        expected_format_version: offlinePreview.format,
        password,
        totp_code: totp
      });
      if (requestGeneration !== generation) return;
      resetOfflinePreview();
      $('offline-password').value = '';
      $('offline-totp').value = '';
      $('offline-license-json').textContent = JSON.stringify(res.data.license, null, 2);
      $('offline-v2-note').classList.toggle('hidden', res.data.issued_license?.format_version !== 2);
      $('offline-result').classList.remove('hidden');
      showAlert('Lisensi offline ditandatangani.', false);
      await loadAll().catch(() => {});
    } catch (e) {
      if (requestGeneration === generation) {
        if (e.code === 'plan_changed') resetOfflinePreview(); // the next click shows the new state
        if (e.status === 409 && e.code === 'rekey_required') {
          showAlert('Server sudah terdaftar dengan kunci atau pelanggan berbeda. Pemilik harus mengganti identitas server dulu lewat Server → Lanjutan.', true);
        } else {
          showAlert(e, true);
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
        signOutToLogin('Kode pengaman aktif. Silakan masuk lagi dengan kode 6 angka.');
      } catch (e) {
        showAlert(e, true);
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
      showAlert(e, true);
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
            signOutToLogin('Kode pengaman Anda direset. Masuk lagi untuk memasang yang baru.');
            return;
          }
          showAlert('Kode pengaman direset. Operator itu harus memasang yang baru saat masuk berikutnya.', false);
          await loadAll();
        } else if (action === 'disable_2fa') {
          await api('POST', '/v1/operators/' + targetId + '/2fa/disable', {
            password,
            totp_code: totpCode
          });
          $('op-stepup-panel').classList.add('hidden');
          showAlert('Kode pengaman dimatikan untuk akun Hanya lihat.', false);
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
        showAlert(e, true);
      }
    });
    $('op-stepup-cancel-btn').addEventListener('click', () => {
      $('op-stepup-panel').classList.add('hidden');
      clearSecrets();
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
        signOutToLogin('Kode pengaman aktif. Silakan masuk lagi.');
        return;
      }
      showAlert('Kode pengaman aktif.', false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
    }
  });

  $('op-2fa-cancel-btn').addEventListener('click', () => {
    $('op-2fa-panel').classList.add('hidden');
    state.pending2FASecret = '';
    clearSecrets();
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
      showAlert(e, true);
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
      showAlert('Kunci penerbit rilis dibuat.', false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
    }
  });

  $('releases-product-filter').addEventListener('change', renderReleases);
  $('refresh-releases').addEventListener('click', () => loadAll().catch((e) => showAlert(e, true)));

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
        showAlert('Kunci pengganti ' + res.data.key_id + ' disiapkan. Tanam CENDORYX_EMBEDDED_LICENSE_KEYS ke rilis MDM sebelum aktivasi.', false);
        await loadAll();
      } catch (e) {
        showAlert(e, true);
      }
    });
  }

  if ($('key-action-cancel')) {
    $('key-action-cancel').addEventListener('click', () => {
      $('key-action-form').classList.add('hidden');
      clearSecrets();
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
        showAlert(e, true);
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
        showAlert('Kata sandi backup minimal 12 karakter.', true);
        return;
      }
      payload.backup_passphrase = $('set-backup-pass').value;
    }
    if (payload.backup_enabled && !(state.settings && (state.settings.backup_enabled || state.settings.backup_passphrase_set)) && !$('set-backup-pass').value) {
      showAlert('Kata sandi backup minimal 12 karakter wajib diisi sebelum mengaktifkan backup otomatis.', true);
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
      showAlert(e, true);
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
      showAlert(e, true);
    }
  });

  $('backup-run-now-btn').addEventListener('click', async () => {
    clearAlert();
    try {
      const res = await api('POST', '/v1/backups/run', {});
      showAlert('Backup selesai: ' + (res.data.file_name || res.data.id), false);
      await loadAll();
    } catch (e) {
      showAlert(e, true);
      await loadAll();
    }
  });

  $('ls-updates-refresh-btn').addEventListener('click', () => loadAll().catch((e) => showAlert(e, true)));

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
            showAlert('Pembaruan ke ' + (targetVer || latest.to_version || '?') + ' di-rollback otomatis: ' + (latest.rollback_reason || latest.error_message || 'healthcheck gagal'), true);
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
      showAlert('Pembaruan ke ' + targetVer + ' dimulai.', false);
      $('ls-selfupdate-file').value = '';
      void waitForSelfUpdateRestart(targetVer);
    } catch (e) {
      showAlert(e, true);
      await loadAll();
    }
  });

  $('refresh-audit').addEventListener('click', () => loadAll().catch((e) => showAlert(e, true)));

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
      markSubtabs();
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
        showFail(errBox, msg);
        errBox.classList.toggle('hidden', !msg);
      };
      setModalErr('');
      const reason = ($('void-reason').value || '').trim();
      const password = $('void-password').value || '';
      const totpCode = ($('void-totp').value || '').replace(/\D/g, '');
      if (!reason) { setModalErr('Alasan pembatalan wajib diisi.'); $('void-reason').focus(); return; }
      if (!password) { setModalErr('Kata sandi Anda wajib diisi.'); $('void-password').focus(); return; }
      if (!/^\d{6}$/.test(totpCode)) { setModalErr('Kode dari aplikasi pengaman harus 6 angka.'); $('void-totp').focus(); return; }
      if (!$('void-confirm').checked) { setModalErr('Centang kotak konfirmasi sebelum melanjutkan.'); $('void-confirm').focus(); return; }

      $('void-submit').disabled = true;
      try {
        if (target.mode === 'package') {
          const instId = target.inst.id;
          const res = await api('POST', '/v1/installations/' + encodeURIComponent(instId) + '/packages/' + encodeURIComponent(target.pkg.package_id) + '/void', {
            reason,
            password,
            totp_code: totpCode,
            confirm_conversion: Boolean(target.confirmConversion)
          });
          delete state.wizPackages[instId];
          const instName = instLabel(target.inst && target.inst.name, instId);
          const customerId = (target.inst && target.inst.customer_id) || state.customerFilter;
          const isLast = target.isLast;
          closeVoidDialog();
          if (isLast) {
            state.voidBanner = { isSet: true, licId: '', licCode: 'SET #' + String(res.data && res.data.sequence || ''), instId, instName, customerId };
          } else {
            showAlert('Paket dibatalkan; paket baru #' + String(res.data && res.data.sequence || '') + ' diterbitkan.', false);
          }
          await loadAll();
          if (state.selectedInstallation && state.selectedInstallation.id === instId) selectInstallation(instId);
        } else {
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
            showAlert('Lisensi ' + code + ' sudah dibatalkan. Lisensi aktif server saat ini tetap berlaku.', false);
          }
          state.licDetailId = '';
          $('license-detail').classList.add('hidden');
          state.licHist = {};
          await loadAll();
          if (state.customerFilter) await loadCustomerLicenses();
          if ((window.location.hash || '').startsWith('#licenses')) await loadGlobalLicenses();
        }
      } catch (e) {
        setModalErr(e);
      } finally {
        $('void-submit').disabled = false;
      }
    });
  }

  // ---- Pencarian di kepala halaman ------------------------------------------------------------
  // Kata lama (void, seat, rekey, pin, aktivasi, registrasi) hanya dipakai untuk mencocokkan.
  // Peran: '' semua, 'write' Operator dan Pemilik, 'owner' Pemilik.
  const MENU_INDEX = [
    ['Beranda', 'overview', 'ringkasan perlu tindakan', ''],
    ['Pelanggan', 'customers', 'customer daftar tambah', ''],
    ['Beri lisensi', 'issue', 'terbitkan wizard seat jatah edisi perpanjang trial uji coba', 'write'],
    ['Buat Kode Koneksi (pilih pelanggan)', 'customers', 'registrasi hubungkan sambungkan server', 'write'],
    ['Batalkan lisensi (pilih lisensi)', 'licenses', 'void cabut revoke dibatalkan', 'write'],
    ['Semua lisensi', 'licenses', 'license nomor seat jatah', 'write'],
    ['Lisensi segera habis', 'expiring', 'expiry kedaluwarsa perpanjang', 'write'],
    ['Kode', 'codes', 'kode aktivasi registrasi activation registration koneksi', ''],
    ['Kode aktivasi & pakai file', 'activate', 'aktivasi offline tanpa internet', 'write'],
    ['Kunci di versi tertentu (di halaman server)', 'customers', 'pin versi', 'write'],
    ['Ganti identitas server (di halaman server)', 'customers', 'rekey identitas hardware', 'owner'],
    ['Keamanan', 'security', 'operator 2fa totp kode pengaman paket pemulihan recovery', ''],
    ['Kunci server lisensi', 'security', 'rekey rotasi key otoritas sidik jari fingerprint', ''],
    ['Rilis', 'releases', 'promote yank tarik versi unggah', ''],
    ['Riwayat aktivitas', 'audit', 'log audit', ''],
    ['Server & pemberitahuan', 'settings', 'pengaturan alamat publik email telegram smtp', 'owner'],
    ['Backup', 'backup', 'cadangan jadwal', 'owner'],
    ['Pembaruan', 'updates', 'update upgrade', 'owner']
  ];
  const SEARCH_MAX = 8;
  let searchSeq = 0;
  let searchTimer = null;

  // What the customer reads out on the phone: CDX- and the first 8 hex digits of the server ID.
  function installCode(id) {
    const hex = String(id).replace(/-/g, '').toUpperCase();
    return 'CDX-' + hex.slice(0, 4) + '-' + hex.slice(4, 8);
  }

  function searchHits(q) {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean);
    const match = (...texts) => { const t = texts.filter(Boolean).join(' ').toLowerCase(); return words.every((x) => t.includes(x)); };
    const write = canIssue();
    const owner = state.operator?.role === 'owner';
    const custName = (id) => (state.customers.find((c) => c.id === id) || {}).name || '';
    const hits = [];
    for (const c of state.customers) if (match(c.name, c.contact_name, c.contact_email)) hits.push({ kind: 'Pelanggan', label: c.name, run: () => navigate('customer/' + c.id) });
    for (const i of state.installations) {
      const iname = instLabel(i.name, i.id);
      if (match(iname, i.id, installCode(i.id))) hits.push({ kind: 'Server', label: iname + ' · ' + custName(i.customer_id), run: () => openServer(i.customer_id, i.id) });
      const l = i.latest_license;
      if (l && match(licCode(l.id))) hits.push({ kind: 'Lisensi', id: l.id, label: licCode(l.id) + ' · ' + custName(i.customer_id), run: () => (write ? openGlobalLicenseDetail({ id: l.id, customer_id: i.customer_id, installation_id: i.id }) : openServer(i.customer_id, i.id)) });
    }
    for (const [label, route, keys, need] of MENU_INDEX) {
      if ((need === 'write' && !write) || (need === 'owner' && !owner)) continue;
      if (match(label, keys)) hits.push({ kind: 'Menu', label, run: () => navigate(route) });
    }
    return hits;
  }

  function closeSearch() {
    searchSeq++;
    $('search-results').classList.add('hidden');
  }

  function renderSearch(hits) {
    const box = $('search-results');
    clearEl(box);
    box.textContent = '';
    if (!hits.length) box.appendChild(el('p', 'muted', 'Tidak ada hasil. Coba nama pelanggan, nama server, nomor lisensi, atau nama menu.'));
    for (const hit of hits.slice(0, SEARCH_MAX)) {
      const b = el('button', 'search-hit');
      b.type = 'button';
      b.append(el('span', '', hit.label), el('small', 'muted', hit.kind));
      b.onclick = () => { $('global-search').value = ''; closeSearch(); hit.run(); };
      box.appendChild(b);
    }
    box.classList.remove('hidden');
  }

  function runSearch() {
    const q = ($('global-search').value || '').trim();
    clearTimeout(searchTimer);
    if (!q || consoleStatus !== 'ready') { closeSearch(); return; }
    const seq = ++searchSeq;
    const hits = searchHits(q);
    renderSearch(hits);
    // Nomor lisensi lama hanya diketahui server, dan hanya boleh dibaca Operator dan Pemilik.
    if (!canIssue() || !/^(lic-?)?[0-9a-f-]{4,}$/i.test(q)) return;
    searchTimer = setTimeout(async () => {
      const res = await api('GET', '/v1/licenses?limit=5&q=' + encodeURIComponent(q)).catch(() => null);
      if (seq !== searchSeq || !res || !res.data) return;
      const known = new Set(hits.map((x) => x.id));
      const more = (res.data.licenses || []).filter((l) => !known.has(l.id)).map((l) => ({ kind: 'Lisensi', label: licCode(l.id) + ' · ' + (l.customer_name || ''), run: () => openGlobalLicenseDetail(l) }));
      if (more.length) renderSearch(more.concat(hits));
    }, 200);
  }

  function searchKeys(ev) {
    const box = $('search-results');
    const input = $('global-search');
    const items = [...box.children].filter((x) => x.tagName === 'BUTTON');
    const i = items.indexOf(document.activeElement);
    const open = !box.classList.contains('hidden');
    if (ev.key === 'Escape') { ev.preventDefault(); closeSearch(); input.value = ''; input.focus(); }
    else if (ev.key === 'ArrowDown' && open && items.length) { ev.preventDefault(); items[Math.min(i + 1, items.length - 1)].focus(); }
    else if (ev.key === 'ArrowUp' && open && items.length) { ev.preventDefault(); (items[i - 1] || input).focus(); }
    else if (ev.key === 'Enter' && i < 0 && open && items.length) { ev.preventDefault(); items[0].click(); }
  }

  $('global-search').addEventListener('input', runSearch);
  $('global-search').addEventListener('focus', runSearch);
  $('global-search').addEventListener('keydown', searchKeys);
  $('search-results').addEventListener('keydown', searchKeys);
  document.addEventListener?.('click', (ev) => { if (!ev.target.closest?.('.search-box')) closeSearch(); });
  document.addEventListener?.('focusin', (ev) => { if (!ev.target.closest?.('.search-box')) closeSearch(); });

  $('yank-cancel').addEventListener('click', () => $('yank-dialog').close());
  $('yank-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    $('yank-submit').disabled = true;
    try {
      await api('POST', '/v1/releases/' + encodeURIComponent(state.yankId) + '/yank', { reason: $('yank-reason').value });
      $('yank-dialog').close();
      showAlert('Rilis ditarik.', false);
      await loadAll();
    } catch (e) {
      showFail($('yank-error'), e);
      $('yank-error').classList.remove('hidden');
    } finally {
      $('yank-submit').disabled = false;
    }
  });

  // Dialog pembatalan: Tab tetap berputar di dalamnya.
  $('void-modal').addEventListener('keydown', (ev) => {
    if (ev.key !== 'Tab') return;
    const items = [...$('void-modal').querySelectorAll('button, textarea, input')].filter((x) => !x.disabled);
    if (!items.length) return;
    const first = items[0];
    const last = items[items.length - 1];
    if (ev.shiftKey && document.activeElement === first) { ev.preventDefault(); last.focus(); }
    else if (!ev.shiftKey && document.activeElement === last) { ev.preventDefault(); first.focus(); }
  });

  if (typeof MutationObserver === 'function') {
    const labelCells = () => {
      for (const table of document.querySelectorAll('#app table')) {
        const heads = [...table.querySelectorAll('thead tr > *')].map((c) => c.textContent.trim());
        for (const tr of table.querySelectorAll('tbody tr')) [...tr.children].forEach((td, i) => { if (heads[i]) td.dataset.label = heads[i]; });
      }
    };
    new MutationObserver(labelCells).observe($('app'), { childList: true, subtree: true });
    labelCells();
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
