# ocproxyhop

[English](README.md)

**Membuat OpenCode Free di 9Router tetap jalan saat kena limit gratis.**

Paket gratis OpenCode punya batas pemakaian per alamat internet. Kalau
batasnya habis, ocproxyhop memberi OpenCode alamat baru (lewat Cloudflare
WARP) dalam hitungan detik, jadi kamu bisa lanjut. Provider AI lain di
9Router tidak ikut diubah.

![Cara kerja ocproxyhop](docs/img/how-it-works.id.svg)

> Mengganti alamat untuk mengakali limit gratis bisa melanggar Ketentuan
> Layanan OpenCode. Gunakan dengan risiko sendiri.

## Yang dibutuhkan

- Server dengan **Docker**.
- **9Router** yang jalan di Docker, dengan nama container `9router`.

## Cara pasang (3 langkah)

**1. Cari nomor grup Docker.** Di server, jalankan:

```bash
stat -c '%g' /var/run/docker.sock
```

Hasilnya sebuah angka, misalnya `988`.

**2. Salin ini ke file bernama `docker-compose.yml`**, lalu isi dua nilai
yang bertanda ⬅:

```yaml
services:
  ocproxyhop:
    image: ghcr.io/ridhoarmand/ocproxyhop-proxy:latest
    container_name: ocproxyhop
    restart: unless-stopped
    environment:
      ROUTER_PASSWORD: "change-me"     # ⬅ password dashboard 9Router kamu
    group_add:
      - "999"                          # ⬅ angka dari langkah 1
    volumes:
      - ocproxyhop-state:/var/lib/ocproxyhop
      - /var/run/docker.sock:/var/run/docker.sock:ro
    mem_limit: 512m
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]

volumes:
  ocproxyhop-state:
```

**3. Jalankan:**

```bash
docker compose up -d
```

Pakai **Portainer**? Buka **Stacks → Add stack**, tempel teks yang sama, isi
dua nilai tadi, lalu klik **Deploy**.

Terakhir, buka dashboard 9Router dan sambungkan provider **OpenCode Free**
sekali. Selesai: sisanya diatur ocproxyhop sendiri.

## Sudah jalan atau belum?

```bash
docker logs ocproxyhop
```

Tanda bagus: `autosetup ready`, `guard_start`, lalu nanti
`hop_result ... "ok": true` saat ia pindah ke alamat baru.

## Notifikasi Telegram (opsional)

Tambahkan ini di bawah `environment:` supaya dapat pesan saat ada yang rusak
terlalu lama, dan pesan lagi saat sudah pulih:

```yaml
      TELEGRAM_BOT_TOKEN: "123456:ABC..."   # dari @BotFather
      TELEGRAM_CHAT_ID: "-1001234567890"
      TELEGRAM_THREAD_ID: "42"              # hanya untuk grup yang pakai topic
```

Semua pilihan lain: [docs/CONFIGURATION.id.md](docs/CONFIGURATION.id.md).

## Masalah umum

| Masalah | Solusi |
|---|---|
| Start butuh beberapa menit; log menyebut `permission denied` pada `docker.sock` | Angka di `group_add` salah. Ulangi langkah 1 |
| OpenCode Free membalas error 502 | Tunggu semenit setelah start. Kalau tetap, cek `ROUTER_PASSWORD` |
| Masih "free usage limit" tepat setelah pindah alamat | Kirim ulang pesannya. Kalau chat itu tetap macet, buka chat baru atau pilih model gratis lain |
| Log menyebut `warp=off` | Tambahkan `MASQUE_HTTP2: "1"` di bawah `environment:` |

Bantuan lain: [docs/TROUBLESHOOTING.id.md](docs/TROUBLESHOOTING.id.md) dan [docs/FAQ.id.md](docs/FAQ.id.md).

## Update

```bash
docker compose pull && docker compose up -d
```

Di Portainer: buka stack-nya, klik **Update the stack**, dan nyalakan
**Re-pull image**.

## Perlu diketahui

- Kalau WARP mati, OpenCode Free berhenti, bukan pindah ke alamat asli
  servermu. Alamat asli server tidak pernah dipakai untuk OpenCode Free.
- Alamat baru tidak membantu kalau semua alamat yang dibagikan Cloudflare
  sudah kena limit, atau kalau OpenCode membatasi pemakaian gratis untuk semua
  orang sekaligus. Kuota sebuah alamat biasanya kembali sekitar satu jam
  setelah kena limit; ocproxyhop lalu berhenti sejenak, tidak pindah-pindah
  sia-sia (`free_limit_global`).
- Yang diganti hanya alamat. Setelah pindah, kirim ulang pesanmu.

## Dokumentasi

| Dokumen | Isinya |
|---|---|
| [Pengaturan](docs/CONFIGURATION.id.md) | semua pengaturan, dengan bahasa sederhana |
| [Operasi](docs/OPERATIONS.id.md) | status, membaca log, update, rollback, backup |
| [Mengatasi masalah](docs/TROUBLESHOOTING.id.md) | baris log dan cara menanganinya |
| [Tanya jawab](docs/FAQ.id.md) | pertanyaan umum, termasuk "kenapa malam tetap kena limit?" |
| [Arsitektur](docs/ARCHITECTURE.id.md) | cara kerja di dalamnya, dengan diagram |

Semua dokumen juga tersedia dalam bahasa Inggris (tanpa `.id`).

## Untuk developer

```bash
go vet ./... && go test ./...
```

## Lisensi

MIT, lihat [LICENSE](LICENSE). Ide dari [openhop](https://openhop.cfd).
Dibangun di atas [9Router](https://github.com/decolua/9router) dan
[usque](https://github.com/Diniboy1123/usque). Tidak berafiliasi dengan
OpenCode, Cloudflare, atau 9Router.
