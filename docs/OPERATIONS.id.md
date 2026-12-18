# Operasi sehari-hari

[English](OPERATIONS.md)

Pekerjaan rutin: cek status, membaca log, update, dan pindah ke server lain.

## Cek status

```bash
docker exec ocproxyhop sh -c 'curl -s -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/status'
```

| Field | Arti |
|---|---|
| `health` | `healthy` kalau alamat WARP sekarang menjawab, selain itu `degraded` |
| `egress.ip`, `egress.warp` | alamat sekarang dan `warp=on` |
| `active_slot` | slot usque yang sedang melayani trafik (`a` atau `b`) |
| `draining` | slot sebelumnya yang masih menyelesaikan koneksi lama, atau `null` |
| `standby` | slot menganggur yang sudah menjalankan identitas berikutnya (hot standby), atau `null` |
| `spares` | identitas WARP yang siap untuk pindah berikutnya |
| `register_backoff_s` | sisa detik jeda pendaftaran dari Cloudflare (0 = tidak ada) |
| `burnt` | blok alamat yang diketahui habis hari ini, beserta waktu resetnya |
| `epoch` | jumlah pergantian alamat sejauh ini |

Healthcheck container (`docker ps` menampilkan `healthy`) mencakup supervisor
dan egress.

## Pindah alamat sekarang

```bash
docker exec ocproxyhop sh -c 'curl -s -X POST -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/hop'
```

Jawabannya berisi `ok`, IP baru, slot, `switch_ms`, apakah cadangan dipakai,
dan `standby: true` kalau hot standby sudah siap (pindah jauh di bawah satu
detik). Trafik tetap mengalir selama pindah.

## Membaca log

`docker logs ocproxyhop` mencetak satu baris JSON per event. Setiap baris
dimulai dengan jam, lalu level dan nama event:

```text
{"ts":"2026-12-17 23:11:03 WIB","level":"warn","event":"free_limit_global","resume_at":"2026-12-18 00:00:05 WIB",...}
```

Jamnya mengikuti `TZ` yang kamu isi (UTC kalau tidak diisi; lihat
[CONFIGURATION.id.md](CONFIGURATION.id.md#zona-waktu)). Field yang berakhiran
`_at` ditulis dengan cara yang sama, misalnya `back_at` (kapan menurut OpenCode
kuota alamat ini kembali) dan `resume_at` (kapan jeda selesai). Baris yang
diawali `[front]`, `[autosetup]` atau `[supervisor]` adalah teks biasa dari
bagian lain.

Untuk melihat baris yang penting saja:

```bash
docker logs --since 1h ocproxyhop 2>&1 | grep -vE 'watchdog_ok|spare_added|\[front\]'
```

Event yang perlu dikenal:

| Event | Arti |
|---|---|
| `guard_start`, `control_start` | guard / egress mulai berjalan |
| `autosetup ready` | pool dan pemasangan di 9Router sudah siap |
| `probe_ok` | request uji berhasil; alamat ini baik |
| `probe` dengan `classification` | request uji tidak berhasil; kelasnya menjelaskan alasannya |
| `limit_detected` | alamat sekarang kena limit gratis |
| `logs_user_error_detected`, `user_wall_reroll` | user dapat error di 9Router; pindah alamat dulu |
| `startup_smoke_limit`, `startup_smoke_reroll` | alamat sudah habis saat start; pindah alamat |
| `hop`, `hop_result` | pergantian alamat dan hasilnya (`ok`, `error_kind`, `switch_ms`, `standby`, `reconnects`, `registered`) |
| `hop_wait_cooldown` | alamat baru juga habis; tunggu beberapa detik lalu coba lagi |
| `hop_skipped` | pergantian belum diizinkan saat ini; `reason` menjelaskan alasannya |
| `spent_pause` | banyak alamat habis berturut-turut; berhenti sejenak sebelum mencoba lagi |
| `free_limit_global` | setiap alamat baru juga kena limit; perburuan alamat dijeda sampai `resume_at`, dengan percobaan setiap `next_trial_s` |
| `global_trial_reroll` | selama jeda limit global: mencoba satu alamat baru, siapa tahu limitnya sudah dibuka |
| `user_wall_hop_skipped` | ada error dari user tepat setelah pindah alamat atau selama jeda; hanya alamat sekarang yang dites |
| `standby_ready` | identitas berikutnya sudah hidup dan terverifikasi; pindah berikutnya instan |
| `hop_candidate_rejected`, `standby_candidate_rejected` | alamat baru dilewati (`why`: `spent` habis, `avoided` dihindari, `same_block` blok sama, `not_up` tidak tersambung); percobaan berikutnya menyusul |
| `wait_for_back` | kuota alamat ini sebentar lagi kembali; menunggu, bukan pindah |
| `probe_session_bound` | chat uji itu sendiri yang kena limit; pakai chat uji baru |
| `probe_budget_exhausted` | jatah request uji rutin hari ini habis (pindah alamat tetap jalan) |
| `spare_added`, `spare_failed`, `spare_backoff` | identitas WARP cadangan sedang disiapkan |
| `egress_health`, `egress_repaired` | tunnel WARP jadi sehat/terganggu, atau baru diperbaiki |
| `watchdog_ok` | pool di 9Router sudah benar |
| `watchdog_repaired`, `watchdog_pool_*`, `watchdog_binding_fixed` | pool sempat salah dan sudah diperbaiki |
| `watchdog_degraded` | pool tidak bisa dicek (sering karena masalah login) |
| `logs_poll_login_failed` | login ke dashboard 9Router gagal; akan dicoba lagi nanti |
| `alert_sent`, `alert_failed` | notifikasi Telegram terkirim / gagal terkirim |

Masalah dan solusinya: [TROUBLESHOOTING.id.md](TROUBLESHOOTING.id.md).

## Laporan riset

Guard menyimpan catatannya sendiri tentang apa yang terjadi di blok alamat
mana (`guard/history.jsonl` di volume: setiap request uji, pindah alamat, dan
jeda karena limit global). Tidak ada yang dikirim ke mana pun. Untuk melihat
ringkasannya:

```bash
docker exec ocproxyhop ocproxyhop report            # 7 hari terakhir, UTC dan WIB
docker exec ocproxyhop ocproxyhop report 2 UTC      # 2 hari terakhir, hanya UTC
```

Contoh, di suatu malam saat OpenCode membatasi semua orang:

```text
Right now
  last test request 2026-12-17 16:11 UTC (23:11 WIB): limit
  last working address seen 2026-12-17 13:03 UTC (20:03 WIB)
  global limit: hunt paused until about 2026-12-17 17:00 UTC (00:00 WIB) (one new address is still tried every few minutes)

Test requests (probes)
  total 21   ok   5%   limited  95%
  quota back after a limit: median 70 min, 90% within 74 min

Address blocks (/64 or IPv4)
  seen 15   worked at least once 1   only ever limited 14
  2a09:bac5:3a23:2723::        probes   3  ok   0%
  ...
  by pool:  2a09:bac1:* 9 probes ok 0%  2a09:bac5:* 56 probes ok 29%

Address switches (hops)
  total 16   ok 100%   via hot standby 3   reconnects 9   new WARP sign-ups 1
  switch time: median 13.1 s   standby 2.3 s   cold start 14.4 s
  global limit pauses: 4, 140 min paused in total

By hour (UTC / Asia/Jakarta): probes, ok, limited
  13 / 20     8  ok  12%  limited  88%  #
  14 / 21     6  ok   0%  limited 100%
```

Cara membacanya:

- **Right now (saat ini)**: hasil request uji terakhir, kapan terakhir ada
  alamat yang jalan, dan apakah pindah alamat sedang dijeda karena limit global.
- **Test requests (request uji)**: seberapa sering request uji berhasil atau
  kena limit. *Quota back after a limit* adalah waktu tunggu yang diumumkan
  OpenCode (`back_at`). Saat limit global, ini hanya janji: begitu waktunya
  tiba, alamat itu sering kena limit lagi dan mendapat `back_at` baru.
- **Address blocks (blok alamat)**: berapa blok berbeda yang dibagikan WARP,
  dan berapa yang pernah berhasil. Kalau banyak blok yang *only ever limited*
  (selalu kena limit), berarti pool WARP sudah terpakai habis atau OpenCode
  sedang membatasi semua orang.
- **Address switches (pindah alamat)**: pindah dihitung `ok` kalau alamat baru
  hidup dan bisa menjangkau opencode.ai; itu belum berarti kuotanya ada.
  *standby* adalah pindah ke hot standby (beberapa detik), *cold start* harus
  menyalakan tunnel baru dulu. *Global limit pauses* menghitung jumlah jeda dan
  lama jeda yang sebenarnya.
- **By hour (per jam)**: setiap baris adalah satu jam dalam sehari, dalam UTC
  dan zona waktumu; bar `#` adalah porsi request uji yang berhasil. Setelah
  beberapa hari, ini menunjukkan jam-jam saat pemakaian gratis paling lancar.

Log dirotasi di sekitar 8 MB (dua file disimpan).

## Update

Image diterbitkan ke `ghcr.io/ridhoarmand/ocproxyhop-proxy` untuk setiap
perubahan di `main`, dengan tag `latest` dan `sha-<commit>`.

Docker Compose:

```bash
docker compose pull && docker compose up -d
```

Portainer: buka stack-nya, klik **Update the stack**, dan nyalakan
**Re-pull image**.

Identitas WARP, daftar alamat yang habis, dan semua state ada di volume
`ocproxyhop-state` dan tetap aman saat update.

## Rollback

Kunci image ke build sebelumnya lalu deploy lagi:

```yaml
    image: ghcr.io/ridhoarmand/ocproxyhop-proxy:sha-757bdc8
```

Daftar commit di GitHub menunjukkan tag `sha-` mana untuk perubahan mana.
Kembalikan ke `:latest` setelah masalahnya beres.

## PR update usque

`usque` (client WARP di dalam image) dikunci ke satu versi dan checksum.
Workflow `usque-bump` mengecek rilis baru setiap hari. Kalau ada, workflow ini:

1. menulis versi baru dan SHA-256 amd64/arm64 dari `checksums.txt` rilis ke
   `proxy-image/Dockerfile`,
2. membuka pull request di branch `bot/usque-<versi>` (judul diawali
   `[MAJOR]` untuk versi mayor baru),
3. menjalankan test dan smoke check di branch itu.

Tidak ada yang di-merge otomatis. Cara mengeceknya:

1. Buka pull request dan catatan rilis yang ditautkan.
2. Kalau pull request menampilkan `action_required`, setujui run workflow yang
   menunggu (bot dihitung sebagai kontributor pertama kali), atau cek run
   `workflow_dispatch` untuk commit yang sama di tab **Actions**.
3. Job **smoke** harus lulus: job ini mengecek bahwa flag `usque` yang dipakai
   ocproxyhop masih ada dan, sebagai informasi, bahwa koneksi WARP sungguhan
   berhasil.
4. Untuk update `[MAJOR]`, cek juga bahwa identitas lama masih terbaca: config
   yang didaftarkan dengan versi lama harus tetap tersambung dengan versi baru.
5. Merge. Image akan di-build dan diterbitkan; lalu update stack-nya.

## Backup atau pindah ke server lain

Backup volume-nya (identitas WARP dan state):

```bash
docker run --rm -v ocproxyhop_ocproxyhop-state:/data -v "$PWD":/backup alpine \
  tar czf /backup/ocproxyhop-state.tgz -C /data .
```

Nama volume-nya `<project>_ocproxyhop-state`; `docker volume ls` akan
menampilkannya. Di server baru, buat stack-nya sekali, hentikan, pulihkan,
lalu jalankan:

```bash
docker run --rm -v ocproxyhop_ocproxyhop-state:/data -v "$PWD":/backup alpine \
  sh -c 'tar xzf /backup/ocproxyhop-state.tgz -C /data && chown -R 10001:10001 /data'
```

Backup itu berisi kredensial (identitas WARP, password proxy): simpan secara
pribadi. Memindahkan volume tidak wajib; volume baru cukup mendaftarkan
identitas baru. Image ini juga jalan di server ARM (`linux/arm64`).

## Pindah dari nama image lama

Proyek ini dulu menerbitkan `ghcr.io/armandho-dev/ocproxyhop-proxy`. Ganti
baris `image:` menjadi `ghcr.io/ridhoarmand/ocproxyhop-proxy:latest` lalu
update stack-nya. Pakai volume yang sama: versi baru membaca state lama dan
memindahkan identitas tunggal yang lama ke slot a dengan sendirinya.
