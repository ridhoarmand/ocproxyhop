# ocproxyhop

[English](README.md)

ocproxyhop menjaga **OpenCode Free** di **9Router** tetap bisa dipakai. Saat
OpenCode menjawab "free usage limit", trafik OpenCode Free dipindahkan ke
alamat Cloudflare WARP yang baru, biasanya dalam hitungan detik. Provider
9Router lainnya tidak ikut diubah.

> Mengganti-ganti alamat untuk mengakali kuota gratis bisa melanggar Ketentuan
> Layanan OpenCode dan membuat aksesmu dibatasi. Pakai dengan risiko sendiri,
> dan jangan untuk pekerjaan yang harus selalu tersedia.

## Cara kerja

```
OpenCode / aplikasimu
  -> 9Router                        hanya provider OpenCode Free
  -> ocproxyhop (container ini)     lewat proxy pool "ocproxyhop"
  -> Cloudflare WARP                 alamat baru setiap kali hop
  -> opencode.ai
```

- **Menyiapkan diri sendiri.** Mencari 9Router, membuat proxy pool
  `ocproxyhop`, lalu memasangnya ke OpenCode Free. Tidak ada yang diubah di
  dalam 9Router.
- **Memantau limit.** Membaca log request 9Router untuk melihat `429` dari
  user, dan sesekali mengecek sendiri.
- **Pindah alamat dengan mulus.** Alamat baru dinyalakan dan dites *sebelum*
  trafik dipindahkan. Request yang sedang berjalan dibiarkan selesai di alamat
  lama. Identitas WARP cadangan disiapkan supaya hop tidak perlu menunggu
  pendaftaran.
- **Gagal dengan aman.** Kalau WARP mati, request OpenCode Free gagal (502).
  Request tidak pernah keluar lewat IP asli servermu.
- **Memberi kabar (opsional).** Alert Telegram kalau ada yang rusak terlalu
  lama, dan pesan lagi saat sudah pulih.

## Instalasi

Butuh 9Router yang jalan di Docker (container `9router`, port `20128`) dan
password dashboard-nya sudah diganti dari bawaan.

**Docker Compose**

```bash
git clone https://github.com/ridhoarmand/ocproxyhop && cd ocproxyhop
cp .env.example .env
# edit .env: isi ROUTER_PASSWORD
# dan DOCKER_GID dengan hasil: stat -c '%g' /var/run/docker.sock
docker compose up -d
docker compose logs -f
```

**Portainer**

1. **Stacks -> Add stack**, tempel isi `docker-compose.yml`.
2. Di **Environment variables** tambahkan `ROUTER_PASSWORD` dan `DOCKER_GID`.
   Variabel lain cukup ditambahkan kalau memang mau diubah.
3. Deploy. Kalau 9Router ada di network eksternal tertentu, tambahkan network
   itu ke service.

Lalu buka dashboard 9Router dan sambungkan provider **OpenCode Free** sekali.
Selesai kalau di log sudah muncul `autosetup ready` dan `guard_start`.

Image: `ghcr.io/ridhoarmand/ocproxyhop-proxy:latest` untuk `linux/amd64` dan
`linux/arm64`. Setiap build juga diberi tag SHA commit untuk rollback.

## Pengaturan

Semua punya nilai bawaan yang masuk akal; daftar lengkapnya ada di
[`.env.example`](.env.example). Yang biasanya diubah:

| Variabel | Bawaan | Fungsi |
|---|---|---|
| `ROUTER_PASSWORD` | — | Password dashboard 9Router (wajib) |
| `DOCKER_GID` | `999` | Grup `/var/run/docker.sock`; salah isi = start lambat |
| `HOP_DRAIN_S` | `60` | Berapa lama respons yang sedang jalan boleh selesai di alamat lama |
| `MASQUE_HTTP2` | kosong | `1` kalau jaringanmu memblokir UDP |
| `PROBE_INTERVAL_S` / `PROBE_DAILY_BUDGET` | `600` / `40` | Cek mandiri: seberapa sering, berapa kali sehari |
| `TELEGRAM_BOT_TOKEN` / `TELEGRAM_CHAT_ID` / `TELEGRAM_THREAD_ID` | kosong | Alert; mati kalau token kosong. Thread = topic forum |
| `OC_IMAGE_TAG` | `latest` | Kunci atau rollback versi image |

## Perintah sehari-hari

```bash
# status: alamat, slot aktif, cadangan, jeda pendaftaran
docker exec ocproxyhop sh -c 'curl -s -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/status'

# minta alamat baru sekarang
docker exec ocproxyhop sh -c 'curl -s -X POST -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/hop'

# diagnosa lengkap
./scripts/diagnose-egress.sh docker

# update
docker compose pull && docker compose up -d
```

## Masalah umum

| Yang terlihat | Yang perlu dilakukan |
|---|---|
| Start butuh beberapa menit, banyak percobaan `172.x.0.1` | Isi `DOCKER_GID` (lihat Instalasi) |
| 502 dari OpenCode Free | WARP belum siap atau `ROUTER_PASSWORD` salah; cek log |
| `warp=off` atau tunnel tidak naik | Isi `MASQUE_HTTP2=1` |
| Masih 429 tepat setelah hop | Coba lagi; kalau chat yang sama tetap kena limit, buka chat baru atau ganti model gratis |
| `error_kind=rate_limited` | Cloudflare membatasi pendaftaran WARP; otomatis jeda dan pakai cadangan, tidak perlu apa-apa |

Lebih lengkap di [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) (bahasa
Inggris). Cara kerja di dalamnya: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Batasan

- Alamat baru tidak membantu kalau semua alamat yang didapat sudah habis
  kuotanya, atau kalau OpenCode mengikat limit ke chat. Kuota biasanya reset
  sekitar 01:05 UTC (08:05 WIB).
- Yang diganti hanya alamat. ocproxyhop tidak bisa menekan "continue" di
  OpenCode; ulangi request setelah hop.
- Container memasang socket Docker (read-only) untuk menemukan 9Router. Isi
  `DOCKER_DISCOVERY=false` dan hapus mount-nya kalau tidak mau.

## Pengembangan

```bash
go vet ./... && go test ./...
python3 -m unittest discover -s tests
```

`usque` (client WARP) dikunci per versi dan SHA-256. Workflow harian membuka
pull request saat ada rilis baru; tidak ada yang di-merge otomatis.

## Lisensi dan kredit

MIT, lihat [LICENSE](LICENSE). Ide rotasinya dari
[openhop](https://openhop.cfd). Dibangun di atas
[9Router](https://github.com/decolua/9router) dan
[usque](https://github.com/Diniboy1123/usque). Tidak berafiliasi dengan
OpenCode, Cloudflare, atau 9Router.
