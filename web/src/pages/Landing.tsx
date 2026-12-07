import { Link } from "react-router";
import { Logo } from "../components/ui";
import { PoweredBy } from "../components/Splash";
import { useSession } from "../session/session";

const features = [
  {
    title: "Catat dalam hitungan detik",
    body: "Pemasukan dan pengeluaran langsung masuk ke akun dan kategorinya. Saldo selalu terhitung otomatis.",
    icon: "⚡",
  },
  {
    title: "Scan struk dengan AI",
    body: "Foto struk belanja di aplikasi Android. AI mengisi nominal, tanggal, dan kategorinya; Anda tinggal cek dan simpan.",
    icon: "🧾",
  },
  {
    title: "Cukup kirim WhatsApp",
    body: "Ketik “kopi 25rb” ke WhatsApp Catetin, transaksinya tercatat. Tanpa buka aplikasi.",
    icon: "💬",
  },
  {
    title: "Kelola bersama",
    body: "Undang pasangan atau rekan usaha ke workspace yang sama. Semua melihat angka yang sama.",
    icon: "👥",
  },
  {
    title: "Laporan yang jelas",
    body: "Ringkasan bulanan, pengeluaran per kategori, dan tren beberapa bulan terakhir.",
    icon: "📊",
  },
  {
    title: "Masuk tanpa kata sandi",
    body: "Aktifkan passkey, lalu masuk cukup dengan sidik jari atau kunci layar perangkat Anda.",
    icon: "🔐",
  },
];

export default function Landing() {
  const { status } = useSession();
  const signedIn = status === "signedIn";
  return (
    <div className="min-h-screen bg-white">
      <header className="mx-auto flex max-w-6xl items-center justify-between px-5 py-5">
        <Logo />
        <nav className="flex items-center gap-2">
          {signedIn ? (
            <Link to="/app" className="rounded-xl bg-brand px-4 py-2 text-sm font-semibold text-white hover:bg-brand-dark">
              Buka aplikasi
            </Link>
          ) : (
            <>
              <Link to="/masuk" className="rounded-xl px-4 py-2 text-sm font-semibold text-brand hover:bg-brand/5">
                Masuk
              </Link>
              <Link to="/daftar" className="rounded-xl bg-brand px-4 py-2 text-sm font-semibold text-white hover:bg-brand-dark">
                Daftar gratis
              </Link>
            </>
          )}
        </nav>
      </header>

      <main>
        <section className="mx-auto grid max-w-6xl items-center gap-10 px-5 pb-16 pt-8 md:grid-cols-2 md:pt-16">
          <div>
            <p className="mb-4 inline-block rounded-full bg-accent/20 px-3 py-1 text-xs font-semibold text-navy">
              Pencatat keuangan pribadi &amp; usaha kecil
            </p>
            <h1 className="text-4xl font-extrabold leading-tight tracking-tight text-navy md:text-5xl">
              Biar uang nggak cuma <span className="text-brand">lewat.</span>
            </h1>
            <p className="mt-5 max-w-lg text-lg text-slate-600">
              Catetin membantu Anda tahu ke mana uang pergi: catat dari web, aplikasi Android, atau WhatsApp, lalu lihat
              ringkasannya kapan saja.
            </p>
            <div className="mt-8 flex flex-wrap gap-3">
              <Link
                to={signedIn ? "/app" : "/daftar"}
                className="rounded-xl bg-brand px-6 py-3 font-semibold text-white shadow-lg shadow-brand/25 hover:bg-brand-dark"
              >
                {signedIn ? "Buka aplikasi" : "Mulai sekarang"}
              </Link>
              {!signedIn && (
                <Link to="/masuk" className="rounded-xl px-6 py-3 font-semibold text-brand ring-1 ring-inset ring-brand/30 hover:bg-brand/5">
                  Saya sudah punya akun
                </Link>
              )}
            </div>
          </div>

          <div aria-hidden="true" className="relative">
            <div className="absolute -inset-6 -z-10 rounded-[2.5rem] bg-gradient-to-br from-brand-light/20 to-accent/20 blur-2xl" />
            <div className="rounded-3xl bg-gradient-to-br from-brand-light to-brand-dark p-6 text-white shadow-2xl">
              <p className="text-sm opacity-80">Saldo bulan ini</p>
              <p className="mt-1 text-3xl font-extrabold">Rp4.250.000</p>
              <div className="mt-6 grid grid-cols-2 gap-3 text-sm">
                <div className="rounded-2xl bg-white/15 p-3">
                  <p className="opacity-80">Pemasukan</p>
                  <p className="text-lg font-bold">Rp7.500.000</p>
                </div>
                <div className="rounded-2xl bg-white/15 p-3">
                  <p className="opacity-80">Pengeluaran</p>
                  <p className="text-lg font-bold">Rp3.250.000</p>
                </div>
              </div>
              <ul className="mt-6 space-y-2 rounded-2xl bg-white p-4 text-sm text-slate-700">
                {[
                  ["Makan siang", "-Rp35.000"],
                  ["Bensin", "-Rp50.000"],
                  ["Gaji", "+Rp7.500.000"],
                ].map(([label, amount]) => (
                  <li key={label} className="flex justify-between">
                    <span>{label}</span>
                    <span className={amount!.startsWith("+") ? "font-semibold text-income" : "font-semibold text-expense"}>{amount}</span>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        </section>

        <section className="bg-slate-50 py-16">
          <div className="mx-auto max-w-6xl px-5">
            <h2 className="text-center text-3xl font-bold tracking-tight text-navy">Semua yang Anda butuhkan, tanpa ribet</h2>
            <div className="mt-10 grid gap-5 sm:grid-cols-2 lg:grid-cols-3">
              {features.map((f) => (
                <div key={f.title} className="rounded-2xl bg-white p-6 shadow-sm ring-1 ring-slate-200/70">
                  <div className="text-3xl" aria-hidden="true">
                    {f.icon}
                  </div>
                  <h3 className="mt-3 text-lg font-semibold text-navy">{f.title}</h3>
                  <p className="mt-2 text-sm text-slate-600">{f.body}</p>
                </div>
              ))}
            </div>
          </div>
        </section>

        <section className="mx-auto max-w-6xl px-5 py-16 text-center">
          <h2 className="text-3xl font-bold tracking-tight text-navy">Daftar cukup dengan nomor WhatsApp</h2>
          <p className="mx-auto mt-3 max-w-xl text-slate-600">
            Isi nama dan nomor HP, kirim satu pesan WhatsApp untuk verifikasi, dan akun Anda siap. Gratis.
          </p>
          {!signedIn && (
            <Link to="/daftar" className="mt-8 inline-block rounded-xl bg-brand px-6 py-3 font-semibold text-white hover:bg-brand-dark">
              Daftar sekarang
            </Link>
          )}
        </section>
      </main>

      <footer className="flex flex-col items-center gap-3 border-t border-slate-200 py-8 text-center text-sm text-slate-500">
        <PoweredBy />
        <span>© {new Date().getFullYear()} Catetin · catetin.online</span>
      </footer>
    </div>
  );
}
