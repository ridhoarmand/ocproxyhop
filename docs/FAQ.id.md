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
sampai alamat paling awal pulih, bukan menghabiskan identitas WARP. Tidak ada
yang rusak; ia mencoba lagi sendiri.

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
Ia mendaftarkan identitas WARP baru (perangkat gratis tanpa akun) untuk setiap
pindah alamat dan menyiapkan dua cadangan. Cloudflare membatasi seberapa cepat
satu server boleh mendaftar; kalau itu terjadi, ocproxyhop menjeda pendaftaran
dan memakai cadangan.

**Bagaimana update client WARP datang?**
Sebagai pull request dari bot yang dicek dan di-merge oleh seseorang. Lihat
[OPERATIONS.id.md](OPERATIONS.id.md#pr-update-usque).

**Apakah ini diizinkan oleh OpenCode?**
Mengganti alamat untuk mengakali limit gratis bisa melanggar Ketentuan Layanan
OpenCode. Gunakan dengan risiko sendiri, dan jangan untuk pekerjaan yang harus
selalu tersedia.
