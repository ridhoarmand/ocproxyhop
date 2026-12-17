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
OpenCode menghitung pemakaian gratis per blok alamat (IPv6 `/64`). Cloudflare
WARP membagikan alamat dari sedikit blok yang dipakai banyak orang. Menjelang
sore UTC blok-blok itu sering sudah habis semua, jadi setiap alamat baru juga
sudah terpakai. Log lalu menampilkan banyak baris `hop_result` diikuti
`spent_pause`. Tidak ada yang rusak: kuota reset sekitar 01:05 UTC (08:05 WIB).
Pagi hari (UTC) biasanya beres setelah satu atau dua kali pindah.

**Kenapa setelah pindah alamat saya harus kirim ulang pesan?**
ocproxyhop hanya mengganti alamat. Request yang kena limit sudah telanjur
gagal; aplikasimu tidak mengirimnya ulang sendiri.

**Satu chat tetap kena limit, tapi chat baru jalan. Kenapa?**
OpenCode bisa mengikat limit ke satu chat. Buka chat baru atau pilih model
gratis lain.

**Berapa memori yang dipakai?**
Sekitar 25 MB untuk seluruh container, ditambah sekitar 15 MB per tunnel WARP
saat dua tunnel jalan sebentar ketika pindah alamat. File compose membatasinya
di 512 MB.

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
