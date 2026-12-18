# Mengatasi masalah

[English](TROUBLESHOOTING.md)

Mulai dari log dan pengecekan bawaan:

```bash
docker logs --tail 100 ocproxyhop
./scripts/diagnose-egress.sh          # jalankan dari clone repositori ini
```

Arti event di log: [OPERATIONS.id.md](OPERATIONS.id.md#membaca-log).

## Saat start dan setup

- **Start butuh beberapa menit; autosetup mencoba banyak alamat `172.x.0.1`.**
  Container tidak bisa membaca socket Docker (`discovery: ... permission
  denied`), jadi autosetup menebak-nebak alamat. Isi `group_add` dengan grup
  socket (`stat -c '%g' /var/run/docker.sock`) lalu buat ulang container.
  Selama autosetup belum selesai, guard belum jalan, jadi 429 dari user di
  rentang waktu itu tidak ditangani.
- **Tes pool gagal / 9Router tidak bisa menjangkau proxy.** Baca baris
  `[autosetup] discovery`. Kalau discovery dimatikan, isi `PROXY_HOST` dengan
  alamat yang bisa dijangkau 9Router dan buka port 1080
  (`ports: ["1080:1080"]`), atau masukkan kedua container ke satu network
  Docker (lihat [CONFIGURATION.id.md](CONFIGURATION.id.md#tanpa-socket-docker)).
  Autosetup mengetes URL yang sudah tersimpan di pool lebih dulu, jadi
  kegagalan discovery sesaat tidak mengganti pool yang sudah jalan.
- **Container restart berkali-kali.** Biasanya 9Router belum sehat, atau angka
  di `group_add` salah.
- **Model gratis tidak muncul di 9Router.** Sinkron model butuh
  `ROUTER_PASSWORD` dan akses keluar ke `opencode.ai`. Cari baris
  `[opencode-sync]`.

## Koneksi

- **OpenCode Free membalas 502, atau tes pool gagal.** WARP belum sehat, atau
  `ROUTER_PASSWORD` salah. 502 saat WARP mati itu memang disengaja: trafik
  tidak pernah dialihkan ke alamat asli server.
- **Tunnel tidak naik, atau `warp=off`.** Jaringan memblokir UDP. Isi
  `MASQUE_HTTP2: "1"`. Kalau jaringan mewajibkan HTTP proxy, isi
  `MASQUE_UPSTREAM_PROXY`.
- **`probe_hang` berulang padahal trace sehat.** Jalur UDP ke WARP hidup tapi
  tunnel macet saat dipakai trafik sungguhan. Isi `MASQUE_HTTP2: "1"` (TCP
  443) lalu deploy ulang. Diagnostik mencetak trace dan request ke
  `opencode.ai` lewat front proxy yang sama supaya keduanya bisa dibandingkan.

## Limit dan hop

- **Masih 429 tepat setelah hop.** Setelah 429 dari user, guard pindah dulu
  lalu mengetes alamat baru; `probe_ok` berarti alamatnya jalan. Kirim ulang
  pesannya. Kalau chat yang sama tetap kena limit, buka chat baru atau pilih
  model gratis lain: OpenCode bisa mengikat limit ke satu chat.
- **`free_limit_global` atau banyak baris `spent_pause`.** Bukan bug. Setiap
  alamat baru juga kena limit: entah semua alamat WARP bersama sudah terpakai,
  atau OpenCode sedang membatasi pemakaian gratis untuk semua orang. Guard
  berhenti sampai `back_at` paling awal (biasanya kurang dari satu jam), bukan
  pindah-pindah sia-sia, tapi tetap mencoba satu alamat baru setiap 10 menit
  dan saat kamu mengirim pesan, jadi layanan langsung jalan lagi begitu limit
  dibuka. Lihat
  [FAQ.id.md](FAQ.id.md).
- **Waktu `back_at` sudah lewat tapi masih kena limit.** Saat limit global,
  OpenCode terus memundurkan `back_at`. Tidak ada yang perlu diperbaiki; guard
  terus mengetes. Lihat [FAQ.id.md](FAQ.id.md) (*Kapan limitnya lepas?*).
- **Hop baru terjadi setelah kamu mencoba ulang request di 9Router.** Sudah
  diperbaiki di image terbaru: jeda hunt yang pendek ditunggu di siklus yang
  sama, dan probe lanjutan tidak dihitung ke `PROBE_DAILY_BUDGET`. Kalau masih
  terjadi, cari alasan `hop_skipped` di log.
- **`hop_result` dengan `error_kind=rate_limited`.** Cloudflare membatasi
  pendaftaran WARP dari server ini. Pendaftaran dijeda 10, lalu 20, lalu 30
  menit; sementara itu hop memakai identitas cadangan dan guard tidak
  menghitungnya sebagai hop gagal. Naikkan `SPARE_IDENTITIES` kalau sering
  terjadi.
- **`hop` dijawab 409 / `error_kind=busy`.** Hop atau perbaikan lain memegang
  kunci egress lebih dari 60 detik. Jarang terjadi; guard mencoba lagi di
  siklus berikutnya dan tidak menghitungnya sebagai hop gagal.

## Dashboard 9Router

- **`logs_poll_login_failed` / `watchdog_degraded` dengan `http_status=429`.**
  9Router mengunci guard setelah login gagal (`ROUTER_PASSWORD` salah, atau
  passwordnya baru diganti). Guard menunggu dan mencatat pesan server;
  perbaiki passwordnya dan kunci akan lepas sendiri.
- **`watchdog_pool_inactive_leak`.** Pool sempat nonaktif (biasanya karena tes
  pool gagal). Watchdog langsung mengaktifkannya lagi; selama nonaktif,
  OpenCode Free bisa saja keluar langsung. Cek apa yang gagal sebelumnya.

## Repositori dan update

- **Workflow `usque-bump` gagal dengan "GitHub Actions is not permitted to
  create or approve pull requests".** Di setelan repositori, Actions, General,
  nyalakan *Allow GitHub Actions to create and approve pull requests*.
  Repositori baru atau hasil transfer mematikannya secara bawaan.
- **PR dari bot menampilkan "no checks" atau `action_required`.** Repositori
  meminta persetujuan sebelum menjalankan workflow dari kontributor pertama
  kali, dan bot dihitung sebagai kontributor pertama kali. Workflow
  `usque-bump` juga menjalankan pengecekan yang sama sendiri
  (`workflow_dispatch`) di branch bot: lihat di tab Actions, atau setujui run
  yang menunggu di halaman PR. Lihat
  [OPERATIONS.id.md](OPERATIONS.id.md#pr-update-usque).
