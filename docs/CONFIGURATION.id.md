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

## Tanpa socket Docker

Secara bawaan ocproxyhop membaca socket Docker untuk menemukan 9Router dan
bergabung ke network-nya. Kalau tidak mau:

1. Hapus baris `/var/run/docker.sock` dan `group_add` dari file compose.
2. Masukkan ocproxyhop ke network Docker yang sama dengan 9Router (`networks:`).
3. Tambahkan `DOCKER_DISCOVERY: "false"`.

9Router lalu menjangkau proxy di `ocproxyhop:1080`.

## Jarang diperlukan

`AUTOSETUP_ENABLED`, `NINE_ROUTER_API_KEY`, `PROXY_URL`, `PROXY_HOST`,
`PROXY_USER`, `PROXY_PASS`, `HOP_TOKEN`, `FRONT_GRACE_S`,
`OPENCODE_SYNC_ENABLED`, `OPENCODE_SYNC_INTERVAL_S`, `USER_WALL_DETECTION`,
`USER_WALL_MIN_GAP_S`, `USER_WALL_RECENT_S`, `LOGS_POLL_ENABLED`,
`WATCHDOG_ENABLED`, `MASQUE_INSECURE`. Penjelasannya ada di
[ARCHITECTURE.md](ARCHITECTURE.md) (bahasa Inggris).
