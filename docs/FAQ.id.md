# Tanya jawab

[English](FAQ.md)

**Apakah OpenCode Free pernah memakai IP asli server saya?**
Tidak. OpenCode Free lewat proxy pool `ocproxyhop` dengan Strict Proxy
menyala. Kalau WARP mati, request gagal dengan 502; tidak pernah dikirim
langsung. Watchdog pool juga mengecek bahwa pool tetap aktif dan terpasang.

**Apakah provider AI lain di 9Router ikut terpengaruh?**
Tidak. Hanya provider OpenCode Free yang dipasang ke pool. Provider lain tetap
memakai koneksi normal 9Router.

**Kenapa sore atau malam saya tetap kena "free usage limit" padahal sudah
berkali-kali pindah alamat?**
Ada dua penyebab, dan pindah alamat tidak menolong keduanya:

1. **Semua alamat WARP sudah terpakai.** OpenCode menghitung pemakaian gratis
   per blok alamat (IPv6 `/64`). Cloudflare WARP membagikan alamat dari sedikit
   blok yang dipakai banyak orang, jadi di jam sibuk setiap alamat baru sudah
   kena limit.
2. **OpenCode membatasi pemakaian gratis untuk semua orang.** Pada waktu
   tertentu semua alamat kena limit, bahkan alamat yang belum pernah memakai
   OpenCode (diuji 17 Des 2026: IPv6 WARP, IPv4 WARP, exit Tor di beberapa
   negara, dan IP server yang masih baru semuanya ditolak, untuk semua model
   gratis).

Kuota setiap alamat yang kena limit kembali sekitar satu jam kemudian (waktu
`back_at` di log). Kalau beberapa alamat baru berturut-turut kena limit dengan
waktu tunggu yang lama, ocproxyhop mencatat `free_limit_global` dan berhenti
berburu alamat sampai alamat paling awal pulih. Ia tetap mencoba satu alamat
baru setiap 10 menit, dan saat kamu mengirim pesan (paling sering sekali per 5
menit), jadi ia langsung tahu begitu limit dibuka. Tidak ada yang rusak; ia
mencoba lagi sendiri.

**Kapan limitnya lepas?**
Untuk satu alamat: pada waktu `back_at` di log, biasanya sekitar satu jam
kemudian. Saat limit global tidak ada yang tahu pasti, karena OpenCode tidak
mengumumkannya. `back_at` yang diberikan hanya janji: pada 17 Des 2026, alamat
yang dijanjikan pulih pukul 21:55 WIB masih ditolak pukul 23:11 WIB, dan setiap
tes baru mendapat janji baru sekitar 70 menit ke depan. ocproxyhop mengetes
lagi saat jeda selesai (`resume_at`), dan langsung saat kamu mengirim pesan,
jadi pemakaian gratis kembali sendiri begitu OpenCode mengizinkan.
`ocproxyhop report` menunjukkan keadaan sekarang di bagian *Right now*.

**Jadi WARP ada gunanya? Apa bedanya dengan openhop?**
Ada, selama limitnya per alamat: pindah ke alamat WARP yang kuotanya masih ada
membuat layanan jalan lagi dalam hitungan detik (kondisi normal). Saat limit
global, tidak ada alamat yang menolong: bukan WARP, bukan Tor, bukan IP asli
server. openhop bekerja dengan cara yang sama (alamat WARP dan Tor), jadi
menabrak tembok yang sama; daftar bersama "Turbo"-nya hanya membantu menemukan
alamat segar lebih cepat di kondisi normal. ocproxyhop tidak pernah mengirim
trafik OpenCode dari IP asli server.

**Kenapa setelah pindah alamat saya harus kirim ulang pesan?**
ocproxyhop hanya mengganti alamat. Request yang kena limit sudah telanjur
gagal; aplikasimu tidak mengirimnya ulang sendiri.

**Satu chat tetap kena limit, tapi chat baru jalan. Kenapa?**
OpenCode bisa mengikat limit ke satu chat. Buka chat baru atau pilih model
gratis lain.

**Berapa memori yang dipakai?**
Sekitar 35 MB untuk seluruh container, termasuk tunnel hot standby (sekitar
20 MB dengan `HOT_STANDBY=false`). File compose membatasinya di 512 MB.

**Apakah bisa jalan di ARM, misalnya server Ampere di Oracle Cloud?**
Bisa. Image diterbitkan untuk `linux/amd64` dan `linux/arm64`.

**Apakah butuh socket Docker?**
Hanya untuk menemukan 9Router dan bergabung ke network-nya secara otomatis.
Bisa juga tanpa socket; lihat
[CONFIGURATION.id.md](CONFIGURATION.id.md#tanpa-socket-docker).

**Apakah ia mendaftarkan banyak akun WARP?**
Tidak. Masing-masing dari dua tunnel-nya menyimpan satu identitas WARP
(perangkat gratis tanpa akun), dan pindah alamat cukup dengan menyambungnya
ulang: WARP memberi blok alamat yang berbeda hampir di setiap sambungan.
Identitas baru hanya didaftarkan kalau ada yang rusak, dan dua cadangan
disiapkan untuk itu. Cloudflare membatasi seberapa cepat satu server boleh
mendaftar; kalau itu terjadi, ocproxyhop menjeda pendaftaran dan memakai
cadangan.

**Bagaimana update client WARP datang?**
Sebagai pull request dari bot yang dicek dan di-merge oleh seseorang. Lihat
[OPERATIONS.id.md](OPERATIONS.id.md#pr-update-usque).

**Apakah ini diizinkan oleh OpenCode?**
Mengganti alamat untuk mengakali limit gratis bisa melanggar Ketentuan Layanan
OpenCode. Gunakan dengan risiko sendiri, dan jangan untuk pekerjaan yang harus
selalu tersedia.
