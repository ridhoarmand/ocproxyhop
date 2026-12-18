# Arsitektur

[English](ARCHITECTURE.md)

Cara kerja ocproxyhop di dalamnya. Tiga aturan berlaku di mana-mana: hanya
trafik OpenCode Free yang lewat proxy, Cloudflare WARP (MASQUE) satu-satunya
jalan keluar, dan tidak ada jalur langsung sebagai cadangan.

## Komponen

![Arsitektur ocproxyhop](img/architecture.id.svg)

Semuanya jalan dari satu binary Go (`ocproxyhop`), dengan satu subperintah
per peran:

```
container ocproxyhop
  ocproxyhop supervisor   menjalankan dan me-restart yang lain, autosetup + sinkron
    ocproxyhop front      :1080   SOCKS5 + HTTP CONNECT, login password
    ocproxyhop egress     API kontrol :18080 (hanya loopback)
      usque slot a        SOCKS5 127.0.0.1:40000 -> WARP
      usque slot b        SOCKS5 127.0.0.1:40001 -> WARP (hop berikutnya / drain)
      penjaga cadangan    menyimpan identitas WARP cadangan untuk yang rusak
    ocproxyhop guard      deteksi limit, hop, watchdog pool, notifikasi Telegram
```

`usque` adalah client WARP open source yang kecil, dikunci per versi dan
SHA-256. 9Router tidak diubah: ocproxyhop memakai fitur Proxy Pool dan
provider override miliknya.

## Saat start

1. Supervisor membuat `proxy-pass` dan `hop-token` kalau belum ada.
2. Egress (`ocproxyhop egress`) memindahkan identitas dari tata letak lama
   (satu slot) ke slot a, menulis `upstreams.json`, menandai kesehatan
   `degraded`, lalu melayani API kontrol. Dengan `MASQUE_UPSTREAM_PROXY`, ia
   juga menjalankan shim penulis ulang CONNECT untuk jaringan yang mewajibkan
   HTTP proxy.
3. Front proxy mendengarkan di `:1080`; koneksi gagal sampai tunnel sehat.
4. Reconciler mengecek proses usque dan trace `warp=on`. Identitas yang belum
   ada didaftarkan (atau diambil dari cadangan), tunnel yang mati di-restart,
   dan kegagalan berulang mendapat identitas baru.
5. Setelah `/healthz` sehat, autosetup menemukan 9Router (lewat socket Docker),
   bergabung ke network-nya, membuat pool `ocproxyhop`, memasangnya ke
   OpenCode Free, dan membuat API key untuk guard. Request "smoke" mengecek
   jalurnya dari ujung ke ujung.
6. Guard mulai berjalan. Sinkron model dan header jalan sekali, lalu berkala.

## Alur request

1. Client memanggil 9Router dan memilih provider OpenCode Free.
2. 9Router tersambung ke pool di `http://ocproxyhop:<pass>@ocproxyhop:1080`.
3. Front proxy mengecek password lalu membuka SOCKS5 ke slot usque yang aktif
   (port yang tertulis di `upstreams.json`).
4. usque membawa trafik lewat MASQUE; trafik keluar dari alamat WARP.
5. Setelah hop (epoch berubah), koneksi yang diam selama 2 detik langsung
   ditutup: itu koneksi keep-alive milik 9Router yang kalau dibiarkan akan
   membawa request berikutnya lewat alamat lama. Koneksi yang masih mengalirkan
   data boleh selesai sampai `HOP_DRAIN_S` (bawaan 60). Koneksi apa pun ditutup
   setelah diam 10 menit.
6. Selama kesehatan `degraded` (perbaikan, bukan hop), front proxy menahan
   koneksi baru sampai `FRONT_GRACE_S` (bawaan 45) sebelum gagal dengan 502.

Provider lain tidak punya `proxyPoolId`, jadi tetap langsung. `strictProxy`
membuat kegagalan proxy dijawab 502, bukan dialihkan ke IP asli server.

## Deteksi kuota dan hop

Sinyal:

- **Error dari user.** Guard membaca request-details 9Router untuk error
  OpenCode yang baru. 9Router mematikan log itu secara bawaan; autosetup
  menyalakannya (`USER_WALL_DETECTION`), kalau tidak guard hanya melihat
  request ujinya sendiri.
- **Smoke saat start.** Kalau request smoke dari autosetup sudah kena limit,
  guard langsung hop sebelum probe pertama, walau jatah probe harian habis.
- **Probe.** Request chat kecil ke `/v1/chat/completions` dengan model gratis.
  Probe memakai kuota, jadi jedanya makin panjang selama sehat, dan probe rutin
  dibatasi per hari UTC (`PROBE_DAILY_BUDGET`). Probe untuk mencari alamat baru
  setelah limit (probe "hunt") tidak pernah dibatasi.

Error dari user berarti user sudah terblokir, jadi guard hop dulu baru
mengetes alamat baru. Beberapa baris error dari satu request digabung
dengan jeda `USER_WALL_MIN_GAP_S`.

Klasifikasi:

| Kelas | Arti | Tindakan |
|---|---|---|
| `ok` | 200 | reset hitungan gagal |
| `limit` / `quota` | 429, `FreeUsageLimitError`, kuota | hop |
| `rate` | 429 umum | tunggu, probe lagi |
| `proxy` | Strict Proxy gagal | hop, cek pool |
| `hang` | tidak ada jawaban HTTP, tapi 9Router hidup | hop |
| `gate` | `FreeTierError` | jangan hop |
| `unavailable` | model sedang mati | coba model gratis lain |
| `auth` | 401/403 | jangan hop |
| `upstream` | 5xx tanpa tanda proxy/limit | tunggu dulu |

Probe yang tidak mendapat jawaban HTTP berarti egress macet: client 9Router
bisa tertahan sampai 120 detik walau tes pool tetap lulus. Guard memotong
probe di `PROBE_TIMEOUT_S` (75 detik) dan menganggapnya `hang` hanya kalau
`/api/health` masih menjawab; 9Router yang mati tetap dianggap `upstream` dan
tidak memicu hop.

### Satu hop, langkah demi langkah

![Satu hop, langkah demi langkah](img/hop-sequence.id.svg)

1. Catat alamat lama. Kesehatan tetap `healthy`; slot aktif tetap melayani.
2. Sambung ulang identitas WARP milik slot yang menganggur. WARP memberi `/64`
   yang berbeda hampir di setiap sambungan, jadi kebanyakan hop tidak perlu
   identitas baru (sampai `RECONNECT_TRIES` kali, bawaan 6). Hanya kalau slot
   itu belum punya identitas, atau identitasnya tidak mau tersambung, diambil
   cadangan atau didaftarkan yang baru (pendaftaran dilewati selama sedang
   dijeda); identitas baru itu lalu disambung ulang dengan cara yang sama.
3. Nyalakan usque di slot itu dan verifikasi lewat port SOCKS-nya sendiri:
   `warp=on`, `/64` berbeda, blok yang belum ditandai habis, alamat di luar
   `AVOID_PREFIXES` (kecuali di percobaan terakhir), dan jawaban HTTP dari
   `https://opencode.ai/` (status apa pun dihitung; gagal konek tidak).
   Kandidat yang ditolak dicatat sebagai `hop_candidate_rejected` beserta
   alasannya.
4. Arahkan `upstreams.json` ke slot baru, tandai blok lama habis, naikkan
   epoch, simpan state. Slot lama drain selama `HOP_DRAIN_S`, lalu berhenti.
5. Kalau verifikasi gagal, kandidat dihentikan dan identitas berikutnya
   dicoba. Slot yang melayani tidak pernah disentuh, jadi hop yang gagal tidak
   merugikan user.

Hop menunggu sampai 60 detik kalau pengecekan rutin sedang memegang kunci
egress, bukannya langsung gagal dengan "another hop is running".

### Mencari alamat yang masih jalan

Kalau alamat baru juga sudah habis, guard terus mencari di siklus yang sama:
jeda hunt yang tinggal kurang dari `HUNT_GAP_S` ditunggu, dan hop yang harus
menunggu lebih lama menjadwalkan probe "hunt" lanjutan yang tidak dihitung ke
jatah harian. Setelah `MAX_FAILED_HOPS` alamat habis berturut-turut, guard
berhenti sejenak selama `HOP_BACKOFF_S`, atau sampai `back_at` paling awal
kalau itu lebih lama (`spent_pause`).

**Limit global.** Kalau `GLOBAL_LIMIT_AFTER` (bawaan 5) alamat berbeda
berturut-turut kena limit dan masing-masing baru pulih lebih lama dari
`WAIT_FOR_BACK_S`, berarti limitnya tidak terikat ke alamat: semua blok WARP
sudah terpakai, atau OpenCode membatasi pemakaian gratis untuk semua orang.
Guard mencatat `free_limit_global` dan menghentikan hop sampai `back_at` paling
awal (paling lama satu jam). Karena pindah alamat hanya berupa sambung ulang,
jedanya tidak total: setiap `GLOBAL_PAUSE_TRIAL_S` (bawaan 600) guard pindah ke
satu alamat baru dan mengetesnya (`global_trial_reroll`), dan error dari user
boleh memicu pindah sekali per `GLOBAL_PAUSE_HOP_S` (bawaan 300) sebelum dites.
Alamat pertama yang berhasil mengakhiri jeda.

### Hot standby

Setelah hop, slot lama drain lalu menjadi **hot standby**: identitasnya sendiri
(atau cadangan) disambung ulang di sana sampai mendapat `/64` yang belum habis,
tidak termasuk `AVOID_PREFIXES`, dan bukan alamat yang aktif (sampai
`STANDBY_TRIES` kali per pengecekan, bawaan 4), lalu diverifikasi lebih dulu
(`standby_ready`; alamat yang dilewati dicatat sebagai
`standby_candidate_rejected`). Standby yang alamatnya keburu habis diganti di
pengecekan berikutnya. Hop berikutnya cukup mengecek ulang (`warp=on`, belum
terpakai, opencode.ai menjawab) lalu pindah dalam waktu jauh di bawah satu
detik, bukan menyalakan usque dari awal (sekitar 6 detik). Standby tidak pernah
mendaftar sendiri. `HOT_STANDBY=false` mematikannya (hemat sekitar 15 MB
memori).

**Kumpulan alamat WARP** (diukur di Singapura, Desember 2026): alamat datang
dari dua keluarga. `2a09:bac1:34x0:18::` hanya empat blok `/64` yang dipakai
bersama semua orang dan hampir selalu kena limit; `2a09:bac5:3a2X:YYYY::`
adalah kumpulan besar, hampir setiap sambungan mendapat blok berbeda. Karena
itu `AVOID_PREFIXES` bawaannya `2a09:bac1:`. Endpoint WARP, port, atau HTTP/2
yang lain tidak mengubah lokasi maupun kumpulan alamat; IPv4 WARP hanya satu
alamat bersama.

Kalau limit muncul lagi dengan waktu reset yang sama di `/64` yang berbeda,
berarti chat probe itu sendiri yang kena limit (OpenCode bisa mengikat limit
ke chat). Guard lalu mengganti sesi probe, bukan menghabiskan alamat lagi.

### Identitas dan pendaftaran

- Setiap slot menyimpan identitasnya sendiri; hop menyambungnya ulang, bukan
  mendaftar, jadi cadangan hanya dibutuhkan kalau ada identitas yang rusak.
- `masque/spare/` menyimpan `SPARE_IDENTITIES` identitas yang sudah terdaftar
  (bawaan 2). Loop di latar belakang mengisinya lagi, paling sering sekali per
  `SPARE_REFILL_MIN_S`, di luar kunci hop supaya tidak pernah menunda hop.
- Kalau usque tidak bisa membaca balasan Cloudflare (`invalid character 'e'`,
  halaman rate limit teks `error code: 1015`), pendaftaran dijeda 10, lalu
  20, lalu 30 menit. Hasil hop menyebut `error_kind=rate_limited`; guard
  menunggu, bukan menghitungnya sebagai hop gagal.

Kuota gratis dihitung per blok alamat: IPv6 per `/64`, IPv4 per alamat. Alamat
yang kena limit memberi tahu kapan kuotanya kembali (`back_at`), biasanya
sekitar satu jam kemudian. WARP membagikan alamat IPv6 dari sedikit blok `/64`,
dan exit IPv4-nya satu alamat yang dipakai bersama semua orang di wilayah itu,
jadi ganti alamat tidak membantu kalau semuanya sudah terpakai, atau kalau
OpenCode membatasi pemakaian gratis secara global.

## Sinkron model dan header

Daftar model gratis dibaca dari `https://opencode.ai/zen/v1/models` dengan
`x-opencode-client: desktop` dan User-Agent OpenCode. Request ini langsung
(tidak lewat WARP) dan hanya berisi metadata.

Penyaringannya mengikuti 9Router: id yang berakhiran `-free`, atau
`big-pickle`. Daftar kosong dianggap error, bukan perintah "hapus semua
model".

Yang ditulis ke 9Router:

- model lewat `POST /api/models/custom`; hanya baris yang ditambahkan program
  ini yang dihapus;
- header lewat `PUT /api/providers/opencode/overrides`, override lain tetap
  dipertahankan.

Kepemilikannya disimpan di `<state>/opencode-sync.json`.

## Login dashboard

Pembaca request-details dan watchdog memakai satu sesi dashboard. Login yang
gagal diberi jeda (30 detik, 60 detik, 2 menit, 5 menit, atau `Retry-After`
dari server kalau lebih lama): 9Router mengunci alamat setelah lima kali login
gagal dan memperpanjang kuncinya setiap kali dicoba lagi. Kode status dan pesan
server dicatat di log; percobaan yang dilewati tidak.

## Notifikasi

Dengan `TELEGRAM_BOT_TOKEN` dan `TELEGRAM_CHAT_ID` (dan `TELEGRAM_THREAD_ID`
untuk topic), guard mengirim satu pesan saat masalah berlangsung melewati
ambangnya, mengulanginya paling sering setiap `ALERT_COOLDOWN_S`, dan mengirim
pesan pulih saat masalah selesai:

| Notifikasi | Kapan |
|---|---|
| `guard_blind` | tidak bisa login ke dashboard atau mengecek pool selama `ALERT_BLIND_AFTER_S` |
| `router_down` | `/api/health` 9Router gagal selama `ALERT_BLIND_AFTER_S` |
| `egress_down` | egress WARP `degraded` selama `ALERT_EGRESS_AFTER_S` |
| `hop_gave_up` | `MAX_FAILED_HOPS` hop gagal berturut-turut |
| `register_rate_limited` | Cloudflare membatasi pendaftaran dan cadangan habis |
| `probe_auth` | probe ditolak 401/403 dua kali berturut-turut |

## Watchdog pool

Setiap `WATCHDOG_INTERVAL_S` guard mengecek bahwa:

- pool ada dan Active,
- `strictProxy` menyala,
- URL pool cocok,
- `noProxy` tidak mengecualikan `opencode.ai`,
- OpenCode Free terpasang ke pool ini, tanpa `rotateStrategy` yang membuat
  9Router mengabaikan pemasangan itu.

Masalah diperbaiki. Pool hanya dites setelah perbaikan, karena tes yang gagal
menonaktifkan pool di sisi 9Router. Kalau tes tetap gagal setelah hop, pool
dibiarkan Active + Strict supaya request gagal dengan 502, bukan keluar
langsung.

## State saat berjalan

Semuanya ada di volume `/var/lib/ocproxyhop`:

| Path | Isi |
|---|---|
| `proxy-pass`, `hop-token` | password front proxy, token API kontrol |
| `warp/masque/slot-a/`, `slot-b/` | `config.json` (identitas WARP), `usque.log`, `usque.pid` |
| `warp/masque/spare/` | identitas cadangan untuk hop berikutnya |
| `warp/masque/register-state.json` | jeda pendaftaran |
| `warp/masque/last-register.json` | error pendaftaran terakhir |
| `warp/upstreams.json` | port slot yang dipakai front proxy |
| `warp/egress-state.json` | slot aktif, kesehatan, alamat, epoch, blok habis, drain |
| `guard/state.json` | state probe dan hop |
| `guard/heartbeat` | waktu loop guard terakhir |
| `guard/history.jsonl` | catatan riset untuk `ocproxyhop report` |
| `autosetup-state.json`, `guard-api-key.json` | hasil setup 9Router |
| `opencode-sync.json` | model dan header yang dikelola |
| `supervisor-heartbeat` | healthcheck container |

File identitas adalah kredensial WARP: jangan pernah dicetak atau dibagikan.

## Batasan

- WARP adalah layanan Cloudflare; ketersediaan dan kebijakannya di luar
  kendali proyek ini. Alamatnya berasal dari sedikit blok `/64` yang dipakai
  bersama.
- API dashboard 9Router bisa berubah antar versi. Perubahan membuat autosetup,
  sinkron, atau watchdog gagal dengan jelas di log; chat tetap gagal aman.
- Update `usque` datang sebagai pull request dari workflow `usque-bump`;
  seseorang mengecek dan me-merge-nya. Lihat [OPERATIONS.id.md](OPERATIONS.id.md).
- Jaringan yang memblokir UDP dan TCP 443 sekaligus tidak bisa dipakai.
