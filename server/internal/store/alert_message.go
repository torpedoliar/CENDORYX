package store

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// unknownOperatorSummary starts the summary of operator.unknown; the employee number follows
// it and is the only value the notification takes from a summary.
const unknownOperatorSummary = "Shift login refused: unknown or inactive operator "

// alertMessage words one notification for people who are not IT staff (3-22): Indonesian,
// naming the handset, what happened and what to do. The stored summary is not quoted: it is
// English and carries ids. An unknown type still goes out with the generic text.
func alertMessage(ctx context.Context, tx pgx.Tx, alertID, alertType, severity, summary string, now time.Time) (string, string, error) {
	var (
		org, deviceID, name, site, zone string
		battery                         *int
		storageFree                     *int64
		lastSeen                        *time.Time
	)
	if err := tx.QueryRow(ctx, `SELECT t.name, COALESCE(d.id::text, ''),
		       COALESCE(NULLIF(d.serial_number, ''), d.id::text, ''),
		       COALESCE(s.name, ''), COALESCE(s.time_zone, ''),
		       d.battery_percent, d.storage_free_bytes, d.last_seen_at
		  FROM alert a
		  JOIN tenant t ON t.id = a.tenant_id
		  LEFT JOIN device d ON d.id = a.device_id
		  LEFT JOIN site s ON s.id = d.site_id
		 WHERE a.id = $1::uuid`, alertID).
		Scan(&org, &deviceID, &name, &site, &zone, &battery, &storageFree, &lastSeen); err != nil {
		return "", "", fmt.Errorf("read alert for notification: %w", err)
	}
	loc := siteZone(zone)
	if loc == nil {
		loc = noticeZone(ctx, tx)
	}
	clock := func(t time.Time) string { return t.In(loc).Format("02/01/2006 15:04 MST") }
	name, site = plainText(name), plainText(site)
	hp := "HP " + name

	title := "Peringatan baru"
	what := "Ada peringatan baru di Cendoryx."
	todo := "Buka menu Peringatan di dashboard untuk melihat rinciannya."
	if deviceID != "" {
		title += " di " + hp
		what = "Ada peringatan baru untuk " + hp + "."
	}
	switch alertType {
	case "device.offline":
		title = hp + " tidak tersambung"
		what = hp + " sudah lama tidak menghubungi server."
		if lastSeen != nil {
			what = hp + " tidak menghubungi server sejak " + clock(*lastSeen) + "."
		}
		todo = "Periksa apakah HP menyala, baterainya cukup, dan tersambung ke Wi-Fi atau data seluler."
	case "device.battery_low":
		title = "Baterai " + hp + " hampir habis"
		what = "Baterai " + hp + " hampir habis dan tidak sedang diisi."
		if battery != nil {
			what = fmt.Sprintf("Baterai %s tinggal %d%% dan tidak sedang diisi.", hp, *battery)
		}
		todo = "Isi daya HP itu sekarang supaya tidak mati."
	case "device.storage_low":
		title = "Ruang simpan " + hp + " hampir penuh"
		what = title + "."
		if storageFree != nil {
			what = fmt.Sprintf("Ruang simpan %s tinggal %d MB.", hp, *storageFree>>20)
		}
		todo = "Hapus berkas atau aplikasi yang tidak dipakai di HP itu."
	case "device.geofence":
		title = hp + " keluar dari area lokasi"
		what = hp + " berada di luar area lokasi " + site + "."
		todo = "Pastikan HP dibawa orang yang berhak. Posisinya bisa dilihat di menu Perangkat; bila hilang, kunci HP itu."
	case "shift.not_shared_mode":
		title = "Login operator ditolak di " + hp
		what = "Ada operator mencoba login di " + hp + ", padahal HP itu tidak diatur untuk dipakai bergantian."
		todo = "Bila HP itu memang dipakai bergantian, pindahkan ke grup dengan mode Bersama, scan untuk login."
	case "operator.unknown":
		title = "Login operator ditolak di " + hp
		who := "Seseorang"
		if id, ok := strings.CutPrefix(summary, unknownOperatorSummary); ok && plainText(id) != "" {
			who = "Nomor karyawan " + plainText(id)
		}
		what = who + " mencoba login di " + hp + ", tetapi tidak terdaftar atau sudah nonaktif di lokasi itu."
		todo = "Bila orang itu memang karyawan Anda, tambahkan atau aktifkan di menu Operator & shift. Bila bukan, periksa siapa yang memegang HP itu."
	case WipeFailedAlert:
		var reason string
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT failure_reason FROM command
			 WHERE device_id = $1::uuid AND command_type = 'wipe' AND status = 'failed'
			 ORDER BY finished_at DESC, created_at DESC LIMIT 1), '')`, deviceID).Scan(&reason); err != nil {
			return "", "", fmt.Errorf("read wipe result: %w", err)
		}
		title = "Hapus data " + hp + " gagal"
		what = hp + " masih menghubungi server sesudah menerima perintah hapus data. HP itu tidak ter-reset dan datanya masih ada."
		todo = "Kirim ulang perintah hapus data. Bila tidak bisa, ambil HP itu, reset manual, lalu pilih Lepas perangkat."
		if strings.HasPrefix(reason, wipeUnconfirmed) {
			title = "Hapus data " + hp + " mungkin gagal (belum pasti)"
			what = hp + " melaporkan hapus data gagal. Ini belum pasti, karena reset masih bisa berjalan sesaat kemudian."
			todo = "Periksa HP itu. Bila datanya masih ada, kirim ulang perintah hapus data, atau reset manual lalu pilih Lepas perangkat."
		}
	case "update.available", "update.overdue_30", "update.overdue_60", "update.security", "update.unsupported", "update.not_started":
		_, version, _ := strings.Cut(summary, ": ") // the one value taken from the summary
		version = plainText(version)
		todo = "Buka halaman Pembaruan di dashboard, lalu setujui waktu pemasangannya."
		switch alertType {
		case "update.available":
			title = "Pembaruan Cendoryx " + version + " tersedia"
			what = "Versi baru server Cendoryx (" + version + ") sudah tersedia."
		case "update.overdue_30", "update.overdue_60":
			days := strings.TrimPrefix(alertType, "update.overdue_")
			title = "Pembaruan Cendoryx belum dipasang " + days + " hari"
			what = "Sudah " + days + " hari ada versi baru yang belum dipasang. Versi terbaru: " + version + "."
		case "update.security":
			title = "Pembaruan keamanan Cendoryx " + version
			what = "Versi " + version + " memperbaiki masalah keamanan dan belum dipasang."
		case "update.unsupported":
			title = "Versi Cendoryx ini tidak didukung lagi"
			what = "Versi server yang terpasang sudah tidak didukung. Versi terbaru: " + version + "."
		case "update.not_started":
			title = "Pembaruan terjadwal tidak jadi dimulai"
			what = "Pembaruan ke versi " + version + " yang sudah dijadwalkan tidak jadi dimulai."
			todo = "Buka halaman Pembaruan di dashboard untuk melihat sebabnya, lalu setujui lagi."
		}
	case "backup.failed":
		title = "Backup data gagal"
		what = "Backup data server Cendoryx gagal dibuat."
		todo = "Buka Pengaturan, bagian Backup, periksa penyebabnya, lalu jalankan backup lagi."
	case "license.server_unreachable":
		title = "Server lisensi tidak bisa dihubungi"
		what = "Lisensi berakhir dalam 30 hari atau sudah berakhir, dan server lisensi tidak bisa dihubungi, sehingga perpanjangan belum bisa diterima."
		todo = "Periksa koneksi internet server, lalu buka menu Lisensi."
	case "license.package_expiring":
		title = "Paket lisensi segera berakhir"
		what = "Salah satu paket lisensi akan berakhir. Sesudah itu jumlah HP atau fitur bisa berkurang."
		todo = "Lihat tanggalnya di menu Lisensi, lalu hubungi penjual untuk memperpanjang sebelum tanggal itu."
	case "license.package_expired":
		title = "Paket lisensi sudah berakhir"
		what = "Salah satu paket lisensi sudah berakhir. Jumlah HP atau fitur bisa berkurang."
		todo = "Lihat akibatnya di menu Lisensi, lalu hubungi penjual untuk memperpanjang."
	case "license.v2_grace_forfeited":
		title = "Lisensi berakhir, dashboard hanya bisa dibaca"
		what = "Lisensi lama sudah berakhir tanpa masa tenggang. Dashboard hanya bisa dibaca sampai paket utama diperpanjang."
		todo = "Hubungi penjual untuk memperpanjang paket utama."
	case "license.package_voided":
		title = "Paket lisensi dicabut"
		what = "Salah satu paket lisensi dicabut. Jumlah HP atau fitur bisa langsung berkurang."
		todo = "Lihat akibatnya di menu Lisensi, lalu hubungi penjual."
	case "license.set_conflict":
		title = "Data lisensi baru ditolak"
		what = "Data lisensi baru tidak cocok dengan yang sudah terpasang, jadi ditolak. Lisensi lama tetap dipakai."
		todo = "Hubungi penjual lisensi."
	}

	subject := "[Cendoryx] " + title
	if severity == "critical" {
		subject = "[Cendoryx] MENDESAK: " + title
	}
	body := what + "\n\nYang perlu dilakukan: " + todo +
		"\n\nOrganisasi: " + plainText(org) + "\nWaktu: " + clock(now)
	return subject, body, nil
}

// UpdateResultMessage words the outcome of one update attempt. kind is the verdict of
// updateAdvice; the updater's error text is never quoted. Only not_started and restored may
// say the data is safe: nothing proves it for the others.
func UpdateResultMessage(kind, fromVersion, toVersion string, at time.Time, loc *time.Location) (subject, body string) {
	from, to := plainText(fromVersion), plainText(toVersion)
	prefix := "[Cendoryx] MENDESAK: "
	title := "Pembaruan ke versi " + to + " gagal, perlu bantuan"
	what := "Pembaruan dari versi " + from + " ke " + to + " gagal, dan server belum terbukti berjalan normal."
	todo := "Hubungi penyedia layanan Anda sekarang. Jangan menjalankan pembaruan lagi."
	switch kind {
	case "ok":
		prefix = "[Cendoryx] "
		title = "Pembaruan ke versi " + to + " berhasil"
		what = "Server Cendoryx sudah diperbarui dari versi " + from + " ke " + to + "."
		todo = "Muat ulang halaman dashboard yang masih terbuka."
	case "not_started":
		prefix = "[Cendoryx] "
		title = "Pembaruan ke versi " + to + " tidak jadi dimulai"
		what = "Pembaruan ke versi " + to + " tidak jadi dimulai. Tidak ada yang berubah, data tidak disentuh."
		todo = "Buka halaman Pembaruan di dashboard untuk melihat sebabnya, lalu setujui lagi."
	case "restored":
		prefix = "[Cendoryx] "
		title = "Pembaruan ke versi " + to + " gagal, server sudah kembali"
		what = "Pembaruan ke versi " + to + " gagal. Server kembali ke versi " + from + " dan data aman."
		todo = "Hubungi penyedia layanan Anda sebelum mencoba lagi."
	case "check":
		title = "Pembaruan ke versi " + to + " gagal, perlu dicek"
		what = "Pembaruan ke versi " + to + " gagal. Server kembali ke versi " + from + ", tetapi data belum terbukti kembali seperti semula."
		todo = "Periksa data di dashboard, lalu hubungi penyedia layanan Anda."
	}
	if loc == nil {
		loc = time.UTC
	}
	return prefix + title, what + "\n\nYang perlu dilakukan: " + todo + "\n\nWaktu: " + at.In(loc).Format("02/01/2006 15:04 MST")
}

// plainText keeps a name typed by someone else on one line of a plain-text message: no line
// breaks, control or direction-override characters, and no unbounded length.
func plainText(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if runes := []rune(s); len(runes) > 100 {
		s = string(runes[:100])
	}
	return s
}
