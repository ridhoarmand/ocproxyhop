# Pengaturan

[English](CONFIGURATION.md)

Yang wajib hanya `ROUTER_PASSWORD`. Semua di bawah ini opsional. Untuk
mengubah pengaturan, tambahkan di bawah `environment:` pada
`docker-compose.yml`, contohnya:

```yaml
    environment:
      ROUTER_PASSWORD: "password-9router-kamu"
      HOP_DRAIN_S: "30"
```

Lalu jalankan lagi `docker compose up -d` (atau **Update the stack** di
Portainer).

## Notifikasi (Telegram)

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | kosong | Token bot dari @BotFather. Notifikasi mati kalau kosong |
| `TELEGRAM_CHAT_ID` | kosong | ID chat atau grup, misalnya `-1001234567890` |
| `TELEGRAM_THREAD_ID` | kosong | ID topic, untuk grup yang memakai topic |
| `ALERT_BLIND_AFTER_S` | `900` | Kabari kalau tidak bisa terhubung ke 9Router selama sekian detik |
| `ALERT_EGRESS_AFTER_S` | `300` | Kabari kalau WARP mati selama sekian detik |
| `ALERT_COOLDOWN_S` | `1800` | Jangan mengulang notifikasi yang sama lebih sering dari ini |

## Pindah alamat

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `HOP_DRAIN_S` | `60` | Setelah pindah, jawaban yang masih mengalir boleh selesai di alamat lama selama sekian detik. `0` = langsung diputus |
| `SPARE_IDENTITIES` | `2` | Jumlah identitas WARP yang disiapkan untuk pindah berikutnya |
| `SPARE_REFILL_MIN_S` | `300` | Jeda minimal antar pendaftaran WARP baru |
| `TARGET_URL` | `https://opencode.ai/` | Alamat baru harus bisa membuka situs ini sebelum dipakai |

## Pengecekan limit

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `PROBE_ENABLED` | `true` | Kirim request uji kecil sesekali |
| `PROBE_INTERVAL_S` | `600` | Jeda dasar antar request uji (makin panjang selama semua lancar) |
| `PROBE_INTERVAL_MAX_S` | `1800` | Jeda terpanjang |
| `PROBE_DAILY_BUDGET` | `40` | Maksimal request uji rutin per hari (pencarian alamat baru tidak dihitung) |
| `PROBE_TIMEOUT_S` | `75` | Request uji yang tidak dijawab selama ini dianggap alamat macet |
| `PROBE_MODEL` | kosong | Model untuk uji; kosong = pilih model gratis otomatis |
| `LOGS_POLL_INTERVAL_S` | `10` | Seberapa sering log request 9Router dibaca untuk mencari error user |
| `WATCHDOG_INTERVAL_S` | `300` | Seberapa sering proxy pool di 9Router dicek |

## Jaringan

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `MASQUE_HTTP2` | kosong | `1` kalau jaringanmu memblokir UDP (WARP lalu memakai TCP 443) |
| `MASQUE_UPSTREAM_PROXY` | kosong | `http://host:port` kalau jaringanmu wajib lewat HTTP proxy |
| `ROUTER_BASE` | `http://9router:20128` | Alamat 9Router, kalau nama container-nya berbeda |

## Zona waktu

| Setelan | Bawaan | Arti |
|---|---|---|
| `TZ` | `UTC` | Zona waktu untuk jam di log dan di `ocproxyhop report`, misalnya `Asia/Jakarta` (jam di log jadi berakhiran `WIB`) |

## Tanpa socket Docker

Secara bawaan ocproxyhop membaca socket Docker untuk menemukan 9Router dan
bergabung ke network-nya. Kalau tidak mau:

1. Hapus baris `/var/run/docker.sock` dan `group_add` dari file compose.
2. Masukkan ocproxyhop ke network Docker yang sama dengan 9Router (`networks:`).
3. Tambahkan `DOCKER_DISCOVERY: "false"`.

9Router lalu menjangkau proxy di `ocproxyhop:1080`.

## Jarang diperlukan

Semua ini punya nilai bawaan yang masuk akal; ubah hanya kalau ada alasan.

**9Router dan setup**

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `AUTOSETUP_ENABLED` | `true` | `false` = buat pool di 9Router sendiri (lalu isi `NINE_ROUTER_API_KEY`) |
| `NINE_ROUTER_API_KEY` | kosong | API key 9Router untuk request uji guard di mode manual |
| `ROUTER_CONTAINER` / `ROUTER_PORT` | `9router` / `20128` | tempat autosetup mencari 9Router |
| `POOL_NAME` | `ocproxyhop` | nama proxy pool di 9Router |
| `GUARD_KEY_NAME` | `ocproxyhop` | nama API key yang dibuat autosetup |
| `PROXY_URL`, `PROXY_HOST` | kosong | alamat pool kalau discovery memilih yang salah |
| `PROXY_USER` / `PROXY_PASS` | `ocproxyhop` / dibuat otomatis | login front proxy (password disimpan di volume) |
| `HOP_TOKEN` | dibuat otomatis | token untuk API kontrol internal |
| `PROXY_ALIAS` / `PROXY_PORT` | `ocproxyhop` / `1080` | alias network dan port yang dipakai 9Router untuk menjangkau proxy |
| `HOST_IP` | kosong | alamat host yang ditawarkan ke 9Router kalau discovery tidak menemukan network bersama |
| `AUTOSETUP_HEALTH_TIMEOUT_S` / `AUTOSETUP_SMOKE_TIMEOUT_S` | `120` / `120` | lama autosetup menunggu 9Router dan request ujinya |
| `AUTOSETUP_RETRY_S` | `60` | jeda sebelum autosetup mencoba lagi |
| `SKIP_SMOKE` | `false` | lewati request uji ujung-ke-ujung dari autosetup |
| `OPENCODE_SYNC_ENABLED` / `OPENCODE_SYNC_INTERVAL_S` | `true` / `21600` | jaga daftar model gratis di 9Router tetap terbaru |
| `USER_WALL_DETECTION` | `true` | nyalakan log request 9Router supaya error user terlihat |
| `LOGS_POLL_ENABLED`, `WATCHDOG_ENABLED` | `true` | pembaca log request dan watchdog pool |

**Pindah alamat dan pencarian**

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `HOP_COOLDOWN_S` | `75` | jeda minimal antar pindah alamat (di luar pencarian) |
| `HUNT_GAP_S` | `5` | jeda lebih pendek saat mencari, kalau alamat baru ternyata habis |
| `GLOBAL_LIMIT_AFTER` | `5` | sebanyak ini alamat berbeda berturut-turut kena limit (dengan tunggu lama) = perburuan alamat dijeda sampai reset paling awal; `0` = mati |
| `GLOBAL_PAUSE_TRIAL_S` | `600` | selama jeda itu, pindah ke satu alamat baru dan tes setiap sekian detik (tidak lebih sering dari `GLOBAL_PAUSE_HOP_S`); `0` = mati |
| `GLOBAL_PAUSE_HOP_S` | `300` | selama jeda itu, error dari user boleh memicu pindah paling sering sekali per sekian detik; `0` = tidak pernah |
| `HOT_STANDBY` | `true` | identitas WARP berikutnya disiapkan dalam keadaan hidup dan terverifikasi, jadi pindah alamat kurang dari satu detik (+15 MB memori) |
| `RECONNECT_TRIES` | `6` | saat pindah, identitas di slot menganggur disambung ulang sampai sekian kali dulu (tiap sambungan dapat `/64` baru, sekitar 6 detik) sebelum memakai cadangan atau identitas baru; `0` = selalu identitas baru |
| `STANDBY_TRIES` | `4` | jumlah sambung ulang per pengecekan saat hot standby mencari alamat yang segar dan diutamakan |
| `AVOID_PREFIXES` | `2a09:bac1:` | awalan alamat (dipisah koma) yang dilewati selama masih ada percobaan lain (kumpulan kecil WARP yang dipakai bersama); kosong = tidak ada |
| `REWALL_S` | `180` | limit dalam waktu ini setelah pindah dihitung sebagai pencarian |
| `MAX_HUNT_HOPS` | `6` | jumlah pindah per pengecekan sebelum menunggu pengecekan berikutnya |
| `MAX_FAILED_HOPS` | `15` | pindah yang gagal atau habis berturut-turut sebelum berhenti sejenak |
| `HOP_BACKOFF_S` | `180` | jeda setelah pindah gagal, dan setelah `MAX_FAILED_HOPS` alamat habis |
| `WAIT_FOR_BACK_S` | `150` | tunggu saja (tidak pindah) kalau kuota kembali secepat ini |
| `REPROBE_AFTER_HOP_S` | `15` | cek alamat baru secepat ini setelah pindah |
| `USER_WALL_MIN_GAP_S` / `USER_WALL_RECENT_S` | `12` / `120` | gabungkan error user yang berulang / abaikan yang lebih lama |
| `HOP_TIMEOUT_S` | `480` | lama guard menunggu satu kali pindah |
| `SPARE_MAX_AGE_S` | `604800` | buang identitas cadangan yang lebih tua dari ini (7 hari) |
| `FRONT_GRACE_S` | `45` | tahan koneksi baru selama perbaikan sebelum menjawab 502 |

**Proses dan jaringan**

| Pengaturan | Bawaan | Arti |
|---|---|---|
| `MASQUE_INSECURE` | kosong | `1` = lewati certificate pinning WARP (hanya di jaringan tepercaya) |
| `MASQUE_SOCKS_PORT` / `MASQUE_SOCKS_PORT_ALT` | `40000` / `40001` | port internal dua slot WARP |
| `TRACE_URL` | `https://cloudflare.com/cdn-cgi/trace` | halaman untuk mengecek `warp=on` |
| `LOG_LEVEL` | `info` | tingkat detail log supervisor |
| `RESTART_MAX_FAILURES` / `SHUTDOWN_GRACE_S` | `5` / `15` | jumlah restart sebelum menyerah, batas waktu berhenti |
| `HEALTH_INTERVAL_S` / `HUNT_SETTLE_S` | `30` / `1` | jeda cek kesehatan 9Router, waktu tenang setelah pindah |
| `SPARE_CHECK_S` | `30` | seberapa sering stok cadangan dicek |
| `STARTUP_SMOKE_MAX_AGE_S` | `900` | hasil uji saat start yang lebih tua dari ini diabaikan |
| `CONTROL_ENSURE_OK_S` / `CONTROL_ENSURE_BAD_S` | `60` / `10` | jeda cek tunnel WARP saat sehat / terganggu |
| `MASQUE_SHIM_PORT` | `18081` | port internal shim yang dipakai bersama `MASQUE_UPSTREAM_PROXY` |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | API Docker untuk discovery |
| `INITIAL_PASSWORD`, `WARP_PROXY_USER`, `WARP_PROXY_PASS` | — | nama lama untuk `ROUTER_PASSWORD`, `PROXY_USER`, `PROXY_PASS` |
| `ALLOW_NO_HOP_TOKEN` | kosong | khusus pengembangan: jalankan API kontrol tanpa token |

Path, port internal, dan nama file (`OC_*`, `WARP_STATE_DIR`, `*_FILE`,
`CONTROL_*`, `FRONT_PROXY_*`, `HOP_URL`, `EXPECTED_PROXY_URL`, `USQUE_BIN`) diatur oleh
image dan supervisor; biarkan saja. Cara semua bagian bekerja sama:
[ARCHITECTURE.id.md](ARCHITECTURE.id.md).
